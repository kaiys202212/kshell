//go:build windows

package desktop

import (
	"fmt"
	"log"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/yangk/kshell/internal/hotkey"
	"golang.org/x/sys/windows"
)

// 系统级热键：message-only window + RegisterHotKey，逐个动作固定 ID 注册，
// 支持运行时整体重注册（设置变更无需重启）。键位被占用时把状态写进
// HotkeyStatus（设置页可见 + 日志），不阻塞应用启动与其它热键。
const (
	// hwndMessage 即 Win32 HWND_MESSAGE ((HWND)-3)。切勿写成字面量 3：
	// 父句柄错误时 CreateWindowExW 必然失败，热键全程不可用。
	hwndMessage = ^uintptr(2)
	wmHotkey    = 0x0312
	wmQuit      = 0x0012
	// wmAppApplyHotkeys 是自定义消息：投递给热键线程触发「注销全部 → 重新注册」。
	wmAppApplyHotkeys = 0x8000 + 1

	// hotkeyClassName 用系统预注册类 "Static"：Win32 要求 lpClassName 非 NULL，
	// message-only window 对类要求宽松，无需自注册窗口类。
	hotkeyClassName = "Static"

	modAlt      = 0x1
	modCtrl     = 0x2
	modShift    = 0x4
	modWin      = 0x8
	modNoRepeat = 0x4000
)

var (
	procRegisterHotKey   = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey = user32.NewProc("UnregisterHotKey")
)

// hotkeyIDs 给每个动作固定 ID：重注册时先按 ID 全部注销，避免旧组合残留。
var hotkeyIDs = map[HotkeyAction]int{
	HotkeyActionToggleWindow: 1,
	HotkeyActionScreenshot:   2,
	HotkeyActionGIF:          3,
}

// hotkeyState 保存热键线程信息与最近一次注册意图/结果。
// threadID 只有热键 goroutine 自己知道（LockOSThread 后取）；runner 返回后清零：
// Windows 线程 id 可复用，残留旧值会让 stopHotkey 误伤无关线程。
var hotkeyState struct {
	mu       sync.Mutex
	threadID uintptr
	specs    []HotkeySpec // nil = 尚未设置，热键线程用默认（仅显隐主窗）
	status   []HotkeyStatus
}

// hotkeyRunner 把「注册热键 + 消息循环」抽成包级变量：单测注入 fake 直接
// 验证 WM_HOTKEY 回调行为，不真跑 Win32 消息循环。
var hotkeyRunner = func(a *App) {
	runHotkeyLoop(a)
}

// 注册/注销注入点：单测用它们模拟「组合被占用」而不真抢系统热键。
var (
	hotkeyRegister = func(hwnd uintptr, id int, mods, vk uintptr) error {
		r, _, err := procRegisterHotKey.Call(hwnd, uintptr(id), mods, vk)
		if r == 0 {
			return callErr(err)
		}
		return nil
	}
	hotkeyUnregister = func(hwnd uintptr, id int) {
		procUnregisterHotKey.Call(hwnd, uintptr(id))
	}
)

// ApplyHotkeys 覆盖当前热键意图；线程已就绪时立即触发重注册，未就绪则等启动时生效。
func ApplyHotkeys(specs []HotkeySpec) {
	hotkeyState.mu.Lock()
	hotkeyState.specs = append([]HotkeySpec(nil), specs...)
	tid := hotkeyState.threadID
	hotkeyState.mu.Unlock()
	if tid != 0 {
		procPostThreadMessageW.Call(tid, wmAppApplyHotkeys, 0, 0)
	}
}

// HotkeyStatuses 返回最近一次注册结果副本（设置页/状态事件使用）。
func HotkeyStatuses() []HotkeyStatus {
	hotkeyState.mu.Lock()
	defer hotkeyState.mu.Unlock()
	return append([]HotkeyStatus(nil), hotkeyState.status...)
}

// startHotkey 注册热键并跑消息循环，阻塞至 WM_QUIT/出错（调用方需放 goroutine：
// app.go Startup 里 `go startHotkey(a)`）。
// 必须 LockOSThread：消息循环与建窗线程绑定（同 tray.go / bubble_windows.go），
// goroutine 被调度迁移后 GetMessage 泵的是新线程队列，WM_HOTKEY 永远收不到。
func startHotkey(a *App) {
	runtime.LockOSThread()
	hotkeyState.mu.Lock()
	hotkeyState.threadID = uintptr(windows.GetCurrentThreadId()) // 钉死后取
	hotkeyState.mu.Unlock()
	hotkeyRunner(a)
	hotkeyState.mu.Lock()
	hotkeyState.threadID = 0
	hotkeyState.mu.Unlock()
}

// stopHotkey 向热键线程 post WM_QUIT 结束消息循环（Shutdown 开头调用）。
func stopHotkey() {
	hotkeyState.mu.Lock()
	tid := hotkeyState.threadID
	hotkeyState.mu.Unlock()
	if tid == 0 {
		return
	}
	procPostThreadMessageW.Call(tid, wmQuit, 0, 0)
}

// runHotkeyLoop 真实实现：建 message-only window、注册热键、跑消息循环。
// 建窗失败仅记日志，不影响其它功能。
func runHotkeyLoop(a *App) {
	className, _ := windows.UTF16PtrFromString(hotkeyClassName)
	hwnd, _, createErr := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		log.Printf("热键窗口创建失败（errno=%v），系统热键不可用", createErr)
		return
	}
	defer procDestroyWindow.Call(hwnd)

	// 初始化意图：未显式设置时把默认集合落进 specs，否则 dispatchHotkey
	// 查不到回调（默认的显隐主窗键会「注册成功但按下没反应」）。
	initial := currentHotkeySpecs(a)
	hotkeyState.mu.Lock()
	if hotkeyState.specs == nil {
		hotkeyState.specs = initial
	}
	hotkeyState.mu.Unlock()
	applyHotkeySpecs(hwnd, initial)
	defer func() {
		for _, id := range hotkeyIDs {
			hotkeyUnregister(hwnd, id)
		}
	}()

	// MSG 结构体必须用完整定义（bubble_windows.go 的 msgStruct）：
	// x64 上 GetMessageW 写满 48 字节，手写 [3]uintptr 只有 24 字节会溢出栈。
	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(ret) {
		case -1, 0: // 错误 / WM_QUIT
			return
		}
		switch uint32(m.message) {
		case wmHotkey:
			dispatchHotkey(uintptr(m.wParam))
		case wmAppApplyHotkeys:
			applyHotkeySpecs(hwnd, currentHotkeySpecs(a))
		}
	}
}

// currentHotkeySpecs 返回待注册集合：显式设置过就用它，否则回落默认（仅显隐主窗）。
func currentHotkeySpecs(a *App) []HotkeySpec {
	hotkeyState.mu.Lock()
	specs := hotkeyState.specs
	hotkeyState.mu.Unlock()
	if specs != nil {
		return specs
	}
	return defaultHotkeySpecs(a)
}

// defaultHotkeySpecs 是未显式设置时的回落：沿用原 Alt+Shift+K 显隐主窗。
func defaultHotkeySpecs(a *App) []HotkeySpec {
	return []HotkeySpec{{
		Action: HotkeyActionToggleWindow,
		Combo:  "Alt+Shift+K",
		Fn:     a.toggleMainWindow,
	}}
}

// applyHotkeySpecs 注销全部动作 ID 后按 specs 重新注册，并把结果写进状态。
// 单条失败（组合非法/被占用）只影响该条，其余照常注册。
func applyHotkeySpecs(hwnd uintptr, specs []HotkeySpec) {
	for _, id := range hotkeyIDs {
		hotkeyUnregister(hwnd, id)
	}
	statuses := make([]HotkeyStatus, 0, len(specs))
	for _, spec := range specs {
		statuses = append(statuses, registerOne(hwnd, spec))
	}
	hotkeyState.mu.Lock()
	hotkeyState.status = statuses
	hotkeyState.mu.Unlock()
	// 注册结果是排查「改了热键却按不出来」的第一手证据：成功也记一行。
	log.Printf("热键注册结果：%s", hotkeyStatusSummary(statuses))
	if hotkeyStatusChanged != nil {
		hotkeyStatusChanged()
	}
}

// hotkeyStatusSummary 把注册结果压成一行日志：动作[组合]=已注册 / 失败原因（细节）。
func hotkeyStatusSummary(statuses []HotkeyStatus) string {
	if len(statuses) == 0 {
		return "（无待注册动作）"
	}
	parts := make([]string, 0, len(statuses))
	for _, st := range statuses {
		state := "已注册"
		if !st.Registered {
			state = st.ErrorKey
			if st.Detail != "" {
				state += "(" + st.Detail + ")"
			}
		}
		parts = append(parts, fmt.Sprintf("%s[%s]=%s", st.Action, st.Combo, state))
	}
	return strings.Join(parts, " ")
}

func registerOne(hwnd uintptr, spec HotkeySpec) HotkeyStatus {
	st := HotkeyStatus{Action: string(spec.Action), Combo: spec.Combo}
	id, ok := hotkeyIDs[spec.Action]
	if !ok {
		st.ErrorKey = "err.capture.hotkey_unknown_action"
		return st
	}
	combo, err := hotkey.Parse(spec.Combo)
	if err != nil {
		st.ErrorKey = "err.capture.hotkey_invalid"
		st.Detail = err.Error()
		return st
	}
	vk, ok := virtualKey(combo.Key)
	if !ok {
		st.ErrorKey = "err.capture.hotkey_invalid"
		st.Detail = combo.Key
		return st
	}
	if err := hotkeyRegister(hwnd, id, modifiers(combo)|modNoRepeat, vk); err != nil {
		// 组合被其它程序占用（ERROR_HOTKEY_ALREADY_REGISTERED=1409）走这里。
		st.ErrorKey = "err.capture.hotkey_in_use"
		st.Detail = err.Error()
		return st
	}
	st.Combo = combo.String()
	st.Registered = true
	return st
}

// dispatchHotkey 按动作 ID 找回调并丢到新 goroutine：捕获/录制耗时不阻塞
// 消息循环，否则其它热键与 WM_HOTKEY 处理都会被拖住。
func dispatchHotkey(id uintptr) {
	var action HotkeyAction
	for a, i := range hotkeyIDs {
		if uintptr(i) == id {
			action = a
			break
		}
	}
	if action == "" {
		return
	}
	hotkeyState.mu.Lock()
	specs := hotkeyState.specs
	hotkeyState.mu.Unlock()
	var fn func()
	for _, spec := range specs {
		if spec.Action == action {
			fn = spec.Fn
			break
		}
	}
	if fn == nil {
		return
	}
	goSafe("hotkey-action", fn)
}

// modifiers 把 Combo 映射成 Win32 MOD_* 位（不含 MOD_NOREPEAT）。
func modifiers(c hotkey.Combo) uintptr {
	var m uintptr
	if c.Ctrl {
		m |= modCtrl
	}
	if c.Alt {
		m |= modAlt
	}
	if c.Shift {
		m |= modShift
	}
	if c.Win {
		m |= modWin
	}
	return m
}

// virtualKey 把规范化主键映射成 VK 码：A-Z / 0-9 / F1-F24。
func virtualKey(key string) (uintptr, bool) {
	if len(key) == 1 {
		ch := key[0]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
			return uintptr(ch), true
		}
		return 0, false
	}
	if len(key) >= 2 && key[0] == 'F' {
		n, err := strconv.Atoi(key[1:])
		if err == nil && n >= 1 && n <= 24 {
			return uintptr(0x70 + n - 1), true // VK_F1 = 0x70
		}
	}
	return 0, false
}
