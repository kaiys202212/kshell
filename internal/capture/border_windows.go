//go:build windows

package capture

import (
	"fmt"
	"log"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 录制期间常驻边框：单窗口 + 颜色键透明，只画选区外沿的四条环带。
// 双重保证不入镜：①环带全部位于选区之外（抓取矩形不含边框）；
// ②SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE) 优先把窗口整个排除。

const (
	lwaColorKey     = 0x1
	borderClass     = "KShellCaptureBorder"
	borderColor     = 0x002020E0 // COLORREF(0x00BBGGRR)：红色描边
	borderKeyColor  = 0x00010101 // 颜色键（近黑罕见色，画到即透明）
	wsExTransparent = 0x00000020 // 鼠标穿透：边框只做视觉提示，不吞选区外侧点击
)

var procUpdateWindow = modUser32.NewProc("UpdateWindow")

type regionBorder struct {
	mu        sync.Mutex
	outer     Rect
	thickness int
	hwnd      uintptr
	closeOnce sync.Once
	closed    chan struct{}
}

// NewRegionBorder 创建录制边框并启动其消息循环（后台 goroutine）。
func NewRegionBorder(opts RegionBorderOptions) (RegionBorder, error) {
	if opts.Region.Empty() {
		return nil, fmt.Errorf("%w|边框选区为空", ErrInvalidRegion)
	}
	thickness := opts.Thickness
	if thickness < 1 {
		thickness = 1
	}
	b := &regionBorder{
		outer:     borderRect(opts.Region, thickness),
		thickness: thickness,
		closed:    make(chan struct{}),
	}
	ready := make(chan error, 1)
	go b.loop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return b, nil
}

func (b *regionBorder) Close() {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.hwnd != 0 {
			postWindowClose(b.hwnd)
		}
	})
	<-b.closed
}

// clearHWND 在 WM_DESTROY/消息泵退出时同时摘除有效映射与实例句柄。
func (b *regionBorder) clearHWND(hwnd uintptr) {
	borderMu.Lock()
	if borders[hwnd] == b {
		delete(borders, hwnd)
	}
	borderMu.Unlock()
	b.mu.Lock()
	if b.hwnd == hwnd {
		b.hwnd = 0
	}
	b.mu.Unlock()
}

// 边框窗口类只注册一次，消息按 hwnd 分发到实例（同停止条范式，
// 避免重复 NewCallback 与跨实例误派发）。
var (
	borderClassOnce sync.Once
	borderMu        sync.Mutex
	borders         = map[uintptr]*regionBorder{}
	borderWndProc   = windows.NewCallback(borderWndProcImpl)
)

func (b *regionBorder) loop(ready chan<- error) {
	runtime.LockOSThread()
	defer close(b.closed)

	className, _ := windows.UTF16PtrFromString(borderClass)
	cursor, _, _ := procLoadCursorW2.Call(0, idcArrow)
	borderClassOnce.Do(func() {
		wc := wndClassEx2{
			size:      uint32(unsafe.Sizeof(wndClassEx2{})),
			wndProc:   borderWndProc,
			cursor:    cursor,
			className: className,
		}
		if r, _, err := procRegisterClassExW2.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			log.Printf("录制边框窗口类注册失败: %v", err)
		}
	})

	hwnd, _, err := procCreateWindowExW2.Call(
		wsExTopmost|wsExToolwindow|wsExNoactivate|wsExLayered|wsExTransparent,
		uintptr(unsafe.Pointer(className)), 0, wsPopup|wsVisible,
		uintptr(b.outer.X), uintptr(b.outer.Y), uintptr(b.outer.W), uintptr(b.outer.H),
		0, 0, 0, 0)
	if hwnd == 0 {
		ready <- fmt.Errorf("%w|创建录制边框失败: %v", ErrCaptureFailed, err)
		return
	}
	b.mu.Lock()
	b.hwnd = hwnd
	b.mu.Unlock()
	borderMu.Lock()
	borders[hwnd] = b
	borderMu.Unlock()
	// 颜色键透明是「窗口内部不遮挡录制画面」的唯一保证：设置失败时窗口会
	// 把中间整块盖住，必须放弃创建（调用方只丢视觉提示，录制照常）。
	if r, _, err := procSetLayeredWindowAttrs.Call(hwnd, borderKeyColor, 0, lwaColorKey); r == 0 {
		// 先摘映射再销毁：否则 WM_DESTROY 会往本线程 PostQuitMessage，
		// 线程被复用后可能污染下一个消息泵。
		b.clearHWND(hwnd)
		procDestroyWindow2.Call(hwnd)
		ready <- fmt.Errorf("%w|设置边框透明失败: %v", ErrCaptureFailed, err)
		return
	}
	// 优先从抓屏中排除（Win10 2004+）；失败时红环仍在选区外，不会入镜。
	if r, _, err := procSetWindowDisplayAffinity.Call(hwnd, wdaExcludeCapture); r == 0 {
		log.Printf("录制边框无法从抓屏中排除（回落到环带在选区外）: %v", err)
	}
	// 就绪前先同步画完首帧：分层窗口未绘制时可能以黑色合成，
	// 若直接进入录制会闪一帧黑框。
	procInvalidateRect2.Call(hwnd, 0, 0)
	procUpdateWindow.Call(hwnd)
	ready <- nil
	runLoop2()
	b.clearHWND(hwnd)
}

func borderWndProcImpl(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	borderMu.Lock()
	b := borders[hwnd]
	borderMu.Unlock()
	if b == nil {
		r, _, _ := procDefWindowProcW2.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	return b.handle(hwnd, msg, wParam, lParam)
}

func (b *regionBorder) handle(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		b.paint(hwnd)
		return 0
	case wmClose:
		procDestroyWindow2.Call(hwnd)
		return 0
	case wmDestroy:
		b.clearHWND(hwnd)
		procPostQuitMessage2.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW2.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (b *regionBorder) paint(hwnd uintptr) {
	var ps paintStruct2
	hdc, _, _ := procBeginPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	// 先整窗铺颜色键（透明），再只画环带：窗口中间完全透明，露出录制画面。
	full := rect32{Left: 0, Top: 0, Right: int32(b.outer.W), Bottom: int32(b.outer.H)}
	keyBrush, _, _ := procCreateSolidBrush2.Call(borderKeyColor)
	procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&full)), keyBrush)
	procDeleteObject2.Call(keyBrush)

	brush, _, _ := procCreateSolidBrush2.Call(borderColor)
	for _, s := range borderStrips(b.outer, b.thickness) {
		r := rect32{
			Left:   int32(s.X - b.outer.X),
			Top:    int32(s.Y - b.outer.Y),
			Right:  int32(s.X - b.outer.X + s.W),
			Bottom: int32(s.Y - b.outer.Y + s.H),
		}
		procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
	}
	procDeleteObject2.Call(brush)
}
