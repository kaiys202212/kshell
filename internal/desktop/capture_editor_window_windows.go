//go:build windows

package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// 截图编辑器浮窗的 Win32 实现：
//   - 定位/尺寸一律用虚拟屏绝对物理像素（进程 PerMonitorV2，坐标与抓帧同一套）。
//   - 不复用 runtime.WindowSetPosition：它按当前显示器工作区做偏移，无法跨显示器/负坐标。
//   - 主窗纯无框（Frameless + DisableFramelessWindowDecorations），GetWindowRect == 内容区。

var (
	procGetWindowRect = user32.NewProc("GetWindowRect")
	procIsZoomed      = user32.NewProc("IsZoomed")
	procGetWindowLong = user32.NewProc("GetWindowLongW")
	procSetWindowLong = user32.NewProc("SetWindowLongW")

	editorPlacementsMu sync.Mutex
)

const (
	hwndNotTopmost  = ^uintptr(1) // HWND_NOTOPMOST = -2
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040
	editorStateFile = "capture_editor_window.json"

	gwlStyle   = ^uintptr(15) // GWL_STYLE = -16（补码，低 32 位 0xFFFFFFF0）
	wsMaximize = 0x01000000   // WS_MAXIMIZE
)

func init() {
	captureWindowHwnd = func() uintptr { return findWindowAnyVisibility("Capybara") }
	captureWindowRectFn = getWindowRectPhysical
	captureWindowZoomed = func(hwnd uintptr) bool {
		if hwnd == 0 {
			return false
		}
		r, _, _ := procIsZoomed.Call(hwnd)
		return r != 0
	}
	captureWindowIconic = func(hwnd uintptr) bool {
		if hwnd == 0 {
			return false
		}
		r, _, _ := procIsIconic.Call(hwnd)
		return r != 0
	}
	captureWindowSetPos = func(hwnd uintptr, r editorRect, topmost, show bool) bool {
		if hwnd == 0 {
			return false
		}
		insertAfter := hwndNotTopmost
		if topmost {
			insertAfter = hwndTopmost
		}
		// 不带 SWP_SHOWWINDOW：show=false 时窗口保持隐藏（进入预览先定位，
		// 等前端渲染完成再统一显示）；SWP_NOACTIVATE 避免抢焦点。
		flags := uintptr(swpNoactivate)
		if show {
			flags |= swpShowWindow
		}
		ret, _, _ := procSetWindowPos.Call(hwnd, insertAfter,
			uintptr(int32(r.X)), uintptr(int32(r.Y)),
			uintptr(int32(r.W)), uintptr(int32(r.H)),
			flags)
		return ret != 0
	}
	// captureWindowClearMaximised 在窗口保持隐藏的前提下取消最大化。
	// SW_RESTORE / SC_RESTORE 都会把窗口显示出来（Wails Unmaximise 内部即是），
	// 这里直接清 WS_MAXIMIZE + SWP_FRAMECHANGED；实测 isZoomed=0 且 visible=0。
	captureWindowClearMaximised = func(hwnd uintptr) bool {
		if hwnd == 0 {
			return false
		}
		style, _, _ := procGetWindowLong.Call(hwnd, gwlStyle)
		if style == 0 {
			return false
		}
		if style&wsMaximize == 0 {
			return true // 本就不是最大化
		}
		if old, _, _ := procSetWindowLong.Call(hwnd, gwlStyle, style&^wsMaximize); old == 0 {
			return false
		}
		ret, _, _ := procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0,
			swpFrameChanged|swpNoMove|swpNosize|swpNoZOrder|swpNoactivate)
		return ret != 0
	}
	captureWindowTopmost = func(hwnd uintptr, on bool) {
		if hwnd == 0 {
			return
		}
		insertAfter := hwndNotTopmost
		if on {
			insertAfter = hwndTopmost
		}
		procSetWindowPos.Call(hwnd, insertAfter, 0, 0, 0, 0, swpNosize|swpNoMove)
	}
	editorPlacementsLoad = loadEditorPlacements
	editorPlacementsSave = saveEditorPlacements
}

type winRect struct{ Left, Top, Right, Bottom int32 }

// getWindowRectPhysical 读取窗口矩形（物理像素，虚拟屏坐标）。
func getWindowRectPhysical(hwnd uintptr) (capture.Rect, bool) {
	if hwnd == 0 {
		return capture.Rect{}, false
	}
	var r winRect
	ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ret == 0 {
		return capture.Rect{}, false
	}
	return capture.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}, true
}

// findWindowAnyVisibility 按标题精确查找窗口，忽略可见性（截图开始时主窗可能已隐藏）。
// 与 findWindowByTitle 复用包级 enumWndProc 回调，但用独立上下文（另起查找，避免干扰）。
func findWindowAnyVisibility(title string) uintptr {
	enumMu.Lock()
	enumNextID++
	id := enumNextID
	ctx := &enumCtx{title: title}
	enumCtxs[id] = ctx
	enumMu.Unlock()

	procEnumWindows.Call(enumAnyVisProc, id)
	enumMu.Lock()
	delete(enumCtxs, id)
	enumMu.Unlock()
	return ctx.found
}

// enumAnyVisProcImpl 与 enumWndProcImpl 相同但**不判可见性**。
func enumAnyVisProcImpl(hwnd, lparam uintptr) uintptr {
	enumMu.Lock()
	ctx := enumCtxs[lparam]
	enumMu.Unlock()
	if ctx == nil {
		return 1
	}
	if getWindowText(hwnd) == ctx.title {
		ctx.found = hwnd
		return 0
	}
	return 1
}

var enumAnyVisProc = windows.NewCallback(enumAnyVisProcImpl)

// editorPlacementsPath 返回位置记忆落盘路径（~/.kshell/state/capture_editor_window.json）。
// 与其它运行态标记同目录；解析失败返回空串（不落盘）。
func editorPlacementsPath() string {
	layout, err := config.Paths()
	if err != nil || layout.State == "" {
		return ""
	}
	return filepath.Join(layout.State, editorStateFile)
}

type editorPlacementFile struct {
	Placements map[string]imgPoint `json:"placements"`
}

func loadEditorPlacements() map[string]imgPoint {
	path := editorPlacementsPath()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f editorPlacementFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil
	}
	return f.Placements
}

func saveEditorPlacements(m map[string]imgPoint) error {
	path := editorPlacementsPath()
	if path == "" {
		return errors.New("err.capture.editor_no_state_dir")
	}
	editorPlacementsMu.Lock()
	defer editorPlacementsMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(editorPlacementFile{Placements: m}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
