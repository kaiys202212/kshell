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
// 环带全部位于选区之外（抓取矩形不含边框），因此不会进入抓取帧，无需掩码兜底。
// 视觉与截图选区一致：内圈青色细线（accent）+ 外侧近黑衬底（base），
// 浅色/深色壁纸上都能看清边界。
// 注意：不要设置 WDA_EXCLUDEFROMCAPTURE——那会把边框从抓屏/串流端整体隐藏，
// 用户在远程桌面/投屏/游戏串流下录制时就看不到这圈边界。

const (
	lwaColorKey       = 0x1
	borderClass       = "KShellCaptureBorder"
	borderBaseColor   = 0x00181310 // COLORREF(0x00BBGGRR) #101318：深色衬底
	borderAccentColor = 0x00EED322 // #22d3ee：与截图选区一致的青色细线
	borderKeyColor    = 0x00010101 // 颜色键（近黑罕见色，画到即透明）
	wsExTransparent   = 0x00000020 // 鼠标穿透：边框只做视觉提示，不吞选区外侧点击
)

var procUpdateWindow = modUser32.NewProc("UpdateWindow")

type regionBorder struct {
	mu        sync.Mutex
	region    Rect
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
		region:    opts.Region,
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

	// 两层环带：先画深色衬底覆盖全厚度，再画青色细线覆盖最内圈（紧贴选区）。
	base, accent := borderLayers(b.region, b.thickness)
	b.fillStrips(hdc, base, borderBaseColor)
	b.fillStrips(hdc, accent, borderAccentColor)
}

// fillStrips 把一组屏幕坐标环带平移到窗口坐标后填色。
func (b *regionBorder) fillStrips(hdc uintptr, strips [4]Rect, color uintptr) {
	brush, _, _ := procCreateSolidBrush2.Call(color)
	defer procDeleteObject2.Call(brush)
	for _, s := range strips {
		if s.Empty() {
			continue
		}
		r := rect32{
			Left:   int32(s.X - b.outer.X),
			Top:    int32(s.Y - b.outer.Y),
			Right:  int32(s.X - b.outer.X + s.W),
			Bottom: int32(s.Y - b.outer.Y + s.H),
		}
		procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
	}
}
