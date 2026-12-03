//go:build windows

package capture

import (
	"context"
	"fmt"
	"image"
	"log"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 原生框选覆盖层与悬浮停止条：独立窗口 + 独立消息循环线程。
// 不依赖 Wails 窗口，避免跨屏负坐标/焦点/DirectComposition 的坑；
// 线程各自 LockOSThread，与热键/托盘线程互不阻塞。

const (
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsExTopmost    = 0x00000008
	wsExToolwindow = 0x00000080
	wsExLayered    = 0x00080000
	wsExNoactivate = 0x08000000

	lwaAlpha       = 0x2
	swShow         = 5
	hwndTopmost    = ^uintptr(0) // (HWND)-1：置顶序位
	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpNoActivate  = 0x0010
	swpShowWindow  = 0x0040
	idcArrow       = 32512
	idcHand        = 32649
	blackBrushIdx  = 4
	nullPenIdx     = 8
	transparentBk  = 1
	dtCenter       = 0x1
	dtVCenter      = 0x4
	dtSingleLine   = 0x20
	dtCalcRect     = 0x400
	psSolid        = 0
	charsetDefault = 1
	// 深色背景下用灰度抗锯齿：ClearType 的亚像素彩边在深底/截图里很明显。
	antialiasedQuality = 4
	fwMedium           = 500
	fwSemibold         = 600

	// 停止条配色（COLORREF = B<<16|G<<8|R），与截图浮层同一套深色语言。
	stopBarBgColor    = 0x00221B17 // #171b22
	stopBarEdgeColor  = 0x0050413A // #3a4150
	stopBarSepColor   = 0x0039302B // #2b3039
	stopBarTextColor  = 0x00F9F5F1 // #f1f5f9
	stopBarMutedColor = 0x00A1938B // #8b93a1
	stopBarDotColor   = 0x004444EF // #ef4444

	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmPaint         = 0x000F
	wmEraseBkgnd    = 0x0014
	wmTimer         = 0x0113
	wmKeyDown       = 0x0100
	wmMouseMove     = 0x0200
	wmLButtonDown   = 0x0201
	wmLButtonUp     = 0x0202
	wmRButtonUp     = 0x0205
	wmDisplayChange = 0x007E
	vkEscape        = 0x1B
	stopBarTimerID  = 1
	overlayHintPad  = 6
)

var postWindowClose = func(hwnd uintptr) {
	procPostMessageW2.Call(hwnd, wmClose, 0, 0)
}

// 覆盖层原生边界抽象：生产仍走同一组 Win32 调用，测试可替换消息泵，
// 精确覆盖「窗口已创建但消息泵尚未运行」的取消竞态。
var (
	overlayEnumMonitors = enumMonitors
	overlayCreateWindow = createOverlayWindow
	overlayShowWindow   = func(hwnd uintptr) {
		procShowWindow2.Call(hwnd, swShow)
		procSetForegroundWindow2.Call(hwnd)
		procSetFocus2.Call(hwnd)
	}
	overlayDestroyWindow = func(hwnd uintptr) { procDestroyWindow2.Call(hwnd) }
	overlayPostQuit      = func() { procPostQuitMessage2.Call(0) }
	overlayRunLoop       = runLoop2
	overlayAfterFunc     = context.AfterFunc
	overlayBeforeShow    = func() {}
	overlayBeforeCancel  = func() {}
)

var (
	procCreateWindowExW2      = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW2       = modUser32.NewProc("DefWindowProcW")
	procRegisterClassExW2     = modUser32.NewProc("RegisterClassExW")
	procDestroyWindow2        = modUser32.NewProc("DestroyWindow")
	procShowWindow2           = modUser32.NewProc("ShowWindow")
	procSetWindowPos2         = modUser32.NewProc("SetWindowPos")
	procSetForegroundWindow2  = modUser32.NewProc("SetForegroundWindow")
	procSetFocus2             = modUser32.NewProc("SetFocus")
	procTranslateMessage2     = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW2     = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage2      = modUser32.NewProc("PostQuitMessage")
	procPostMessageW2         = modUser32.NewProc("PostMessageW")
	procLoadCursorW2          = modUser32.NewProc("LoadCursorW")
	procSetCapture2           = modUser32.NewProc("SetCapture")
	procReleaseCapture2       = modUser32.NewProc("ReleaseCapture")
	procInvalidateRect2       = modUser32.NewProc("InvalidateRect")
	procSetTimer2             = modUser32.NewProc("SetTimer")
	procKillTimer2            = modUser32.NewProc("KillTimer")
	procSetLayeredWindowAttrs = modUser32.NewProc("SetLayeredWindowAttributes")
	procBeginPaint2           = modUser32.NewProc("BeginPaint")
	procEndPaint2             = modUser32.NewProc("EndPaint")
	procDrawTextW2            = modUser32.NewProc("DrawTextW")
	// FillRect/FrameRect 由 user32 导出（gdi32 无此符号，取错 DLL 会在首次绘制时 panic）。
	procFillRect2         = modUser32.NewProc("FillRect")
	procFrameRect2        = modUser32.NewProc("FrameRect")
	procCreateSolidBrush2 = modGdi32.NewProc("CreateSolidBrush")
	procGetStockObject2   = modGdi32.NewProc("GetStockObject")
	procSetBkMode2        = modGdi32.NewProc("SetBkMode")
	procSetTextColor2     = modGdi32.NewProc("SetTextColor")
	procDeleteObject2     = modGdi32.NewProc("DeleteObject")
	procSelectObject2     = modGdi32.NewProc("SelectObject")
	procCreateFontW       = modGdi32.NewProc("CreateFontW")
	procCreatePen2        = modGdi32.NewProc("CreatePen")
	procEllipse2          = modGdi32.NewProc("Ellipse")
	procRoundRect2        = modGdi32.NewProc("RoundRect")
)

type paintStruct2 struct {
	hdc       uintptr
	erase     int32
	rcPaint   rect32
	restore   int32
	incUpdate int32
	reserved  [32]byte
}

type wndClassEx2 struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

// overlayState 是覆盖层的单例状态（同一时刻只允许一个框选会话）。
var overlayState struct {
	mu          sync.Mutex
	hwnd        uintptr
	generation  uint64
	closePosted bool
	originX     int32
	originY     int32
	start       point32
	cur         point32
	dragging    bool
	initial     Rect
	monitors    []Monitor
	hint        string
	vdW         int32
	vdH         int32
	region      Rect
	ok          bool
	finished    bool
}

var overlayClassOnce sync.Once

// SelectRegion 弹出覆盖虚拟桌面的框选层，阻塞至确认/取消/Esc。
func SelectRegion(ctx context.Context, initial Rect, hint string) (Rect, bool, error) {
	if initial.Empty() {
		return Rect{}, false, fmt.Errorf("%w|初始选区为空", ErrInvalidRegion)
	}
	// 已取消的调用不得触碰原生窗口；否则入口后的立即取消会丢在 hwnd 创建前。
	if err := ctx.Err(); err != nil {
		return Rect{}, false, err
	}
	ms, err := overlayEnumMonitors()
	if err != nil || len(ms) == 0 {
		return Rect{}, false, fmt.Errorf("%w|无法枚举显示器", ErrNoMonitor)
	}
	virtual := UnionMonitors(ms)
	if virtual.Empty() {
		virtual = initial
	}
	if err := ctx.Err(); err != nil {
		return Rect{}, false, err
	}

	overlayState.mu.Lock()
	overlayState.generation++
	generation := overlayState.generation
	overlayState.hwnd = 0
	overlayState.closePosted = false
	overlayState.originX, overlayState.originY = int32(virtual.X), int32(virtual.Y)
	overlayState.start, overlayState.cur = point32{}, point32{}
	overlayState.dragging = false
	overlayState.initial = initial
	overlayState.monitors = append([]Monitor(nil), ms...)
	overlayState.hint = hint
	overlayState.vdW, overlayState.vdH = int32(virtual.W), int32(virtual.H)
	overlayState.region = Rect{}
	overlayState.ok = false
	overlayState.finished = false
	overlayState.mu.Unlock()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	stopCancel := overlayAfterFunc(ctx, func() {
		cancelSelectRegionGeneration(generation)
	})
	var hwnd uintptr
	defer func() {
		// 先停取消回调再清句柄；取消回调绑定本轮 generation，已启动的旧回调
		// 即使在本轮返回后才执行，也不会操作新会话的 hwnd。
		stopCancel()
		overlayState.mu.Lock()
		if overlayState.generation == generation && overlayState.hwnd == hwnd {
			overlayState.hwnd = 0
		}
		overlayState.mu.Unlock()
	}()

	hwnd, err = overlayCreateWindow(virtual)
	if err != nil {
		return Rect{}, false, err
	}
	// 窗口一旦创建成功就必须进入消息泵：取消只投递 WM_CLOSE，不能在泵外
	// DestroyWindow 留下一轮未消费的 WM_QUIT/WM_CLOSE。
	overlayState.mu.Lock()
	overlayState.hwnd = hwnd
	overlayState.mu.Unlock()
	overlayBeforeShow()
	if ctx.Err() == nil {
		overlayShowWindow(hwnd)
	}
	if ctx.Err() != nil {
		cancelSelectRegionGeneration(generation)
	}
	overlayRunLoop()

	overlayState.mu.Lock()
	region, ok := overlayState.region, overlayState.ok
	overlayState.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Rect{}, false, err
	}
	return region, ok, nil
}

// CancelSelectRegion 请求关闭当前框选层（等价 Esc；无框选进行时为空操作）。
func CancelSelectRegion() {
	overlayState.mu.Lock()
	generation := overlayState.generation
	overlayState.mu.Unlock()
	cancelSelectRegionGeneration(generation)
}

// cancelSelectRegionGeneration 只允许本轮会话关闭自己的 hwnd；旧 AfterFunc
// 回调延迟到新会话后必须空操作。closePosted 保证每轮最多投递一条 WM_CLOSE。
func cancelSelectRegionGeneration(generation uint64) {
	overlayBeforeCancel()
	overlayState.mu.Lock()
	defer overlayState.mu.Unlock()
	if generation == 0 || overlayState.generation != generation ||
		overlayState.hwnd == 0 || overlayState.closePosted {
		return
	}
	overlayState.closePosted = true
	postWindowClose(overlayState.hwnd)
}

func createOverlayWindow(virtual Rect) (uintptr, error) {
	className, _ := windows.UTF16PtrFromString("KShellCaptureOverlay")
	overlayClassOnce.Do(func() {
		cursor, _, _ := procLoadCursorW2.Call(0, idcArrow)
		wc := wndClassEx2{
			size:      uint32(unsafe.Sizeof(wndClassEx2{})),
			wndProc:   windows.NewCallback(overlayWndProc),
			cursor:    cursor,
			className: className,
		}
		if r, _, err := procRegisterClassExW2.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			log.Printf("框选窗口类注册失败: %v", err)
		}
	})
	hwnd, _, err := procCreateWindowExW2.Call(
		wsExTopmost|wsExToolwindow|wsExLayered,
		uintptr(unsafe.Pointer(className)), 0, wsPopup,
		uintptr(virtual.X), uintptr(virtual.Y), uintptr(virtual.W), uintptr(virtual.H),
		0, 0, 0, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("%w|创建框选窗口失败: %v", ErrCaptureFailed, err)
	}
	procSetLayeredWindowAttrs.Call(hwnd, 0, 110, lwaAlpha)
	return hwnd, nil
}

// overlayOrigin 在加锁下读取覆盖层原点（虚拟屏左上角）。
func overlayOrigin() (int32, int32) {
	overlayState.mu.Lock()
	ox, oy := overlayState.originX, overlayState.originY
	overlayState.mu.Unlock()
	return ox, oy
}

// overlayScreenPoint 把鼠标消息的客户区坐标换算成虚拟屏物理坐标。
// 调用方不得持有 overlayState.mu（本函数内部会加锁）；持锁路径请先取
// overlayOrigin 再自行换算，否则 sync.Mutex 不可重入会自锁死。
func overlayScreenPoint(lParam uintptr) point32 {
	ox, oy := overlayOrigin()
	return overlayScreenPointAt(lParam, ox, oy)
}

func overlayScreenPointAt(lParam uintptr, ox, oy int32) point32 {
	x := int32(int16(lParam & 0xFFFF))
	y := int32(int16((lParam >> 16) & 0xFFFF))
	return point32{X: ox + x, Y: oy + y}
}

func overlayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		paintOverlay(hwnd)
		return 0
	case wmLButtonDown:
		ox, oy := overlayOrigin()
		p := overlayScreenPointAt(lParam, ox, oy)
		overlayState.mu.Lock()
		overlayState.start = p
		overlayState.cur = p
		overlayState.dragging = true
		overlayState.mu.Unlock()
		procSetCapture2.Call(hwnd)
		return 0
	case wmMouseMove:
		overlayState.mu.Lock()
		dragging := overlayState.dragging
		overlayState.mu.Unlock()
		if dragging {
			p := overlayScreenPoint(lParam)
			overlayState.mu.Lock()
			overlayState.cur = p
			overlayState.mu.Unlock()
			procInvalidateRect2.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonUp:
		procReleaseCapture2.Call()
		finishOverlay(hwnd, true)
		return 0
	case wmRButtonUp:
		finishOverlay(hwnd, false)
		return 0
	case wmKeyDown:
		if wParam == vkEscape {
			finishOverlay(hwnd, false)
		}
		return 0
	case wmDisplayChange:
		// 显示器拓扑变化：放弃本次框选，由上层按取消处理。
		finishOverlay(hwnd, false)
		return 0
	case wmClose:
		overlayDestroyWindow(hwnd)
		return 0
	case wmDestroy:
		overlayState.mu.Lock()
		if overlayState.hwnd == hwnd {
			overlayState.hwnd = 0
		}
		overlayState.mu.Unlock()
		overlayPostQuit()
		return 0
	}
	r, _, _ := procDefWindowProcW2.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

// finishOverlay 结算选区：拖拽距离不足视为「单击」，回落 initial（光标所在屏）。
func finishOverlay(hwnd uintptr, confirm bool) {
	overlayState.mu.Lock()
	if overlayState.finished {
		overlayState.mu.Unlock()
		return
	}
	overlayState.finished = true
	region := Rect{}
	ok := false
	if confirm {
		s, c := overlayState.start, overlayState.cur
		region, ok = selectionRect(
			overlayState.initial,
			overlayState.monitors,
			image.Pt(int(s.X), int(s.Y)),
			image.Pt(int(c.X), int(c.Y)),
		)
	}
	overlayState.region = region
	overlayState.ok = ok
	overlayState.mu.Unlock()
	overlayDestroyWindow(hwnd)
}

func paintOverlay(hwnd uintptr) {
	var ps paintStruct2
	hdc, _, _ := procBeginPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	overlayState.mu.Lock()
	w, h := overlayState.vdW, overlayState.vdH
	ox, oy := overlayState.originX, overlayState.originY
	dragging := overlayState.dragging
	start, cur := overlayState.start, overlayState.cur
	hint := overlayState.hint
	overlayState.mu.Unlock()
	full := rect32{Left: 0, Top: 0, Right: w, Bottom: h}
	brush, _, _ := procGetStockObject2.Call(blackBrushIdx)
	procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&full)), brush)

	if dragging {
		r := rect32{
			Left: min32(start.X-ox, cur.X-ox), Top: min32(start.Y-oy, cur.Y-oy),
			Right: max32(start.X-ox, cur.X-ox), Bottom: max32(start.Y-oy, cur.Y-oy),
		}
		white, _, _ := procCreateSolidBrush2.Call(0x00FFFFFF)
		procFrameRect2.Call(hdc, uintptr(unsafe.Pointer(&r)), white)
		procDeleteObject2.Call(white)
		procSetBkMode2.Call(hdc, transparentBk)
		procSetTextColor2.Call(hdc, 0x00FFFFFF)
		wpx, hpx := int(r.Right-r.Left), int(r.Bottom-r.Top)
		label := fmt.Sprintf("%d × %d", wpx, hpx)
		txt, _ := windows.UTF16PtrFromString(label)
		box := rect32{Left: r.Left, Top: r.Bottom + overlayHintPad, Right: r.Right, Bottom: r.Bottom + 28}
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(txt)), ^uintptr(0), uintptr(unsafe.Pointer(&box)), dtCenter)
	}

	if hint != "" {
		procSetBkMode2.Call(hdc, transparentBk)
		procSetTextColor2.Call(hdc, 0x00D0D0D0)
		txt, _ := windows.UTF16PtrFromString(hint)
		box := rect32{Left: 0, Top: h/2 - 16, Right: w, Bottom: h/2 + 16}
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(txt)), ^uintptr(0), uintptr(unsafe.Pointer(&box)), dtCenter|dtVCenter|dtSingleLine)
	}
}

// stopBar 是录制期间的悬浮停止条实现：独立置顶窗口，点击任意处停止。
type stopBar struct {
	mu        sync.Mutex
	hwnd      uintptr
	closeOnce sync.Once
	rect      Rect
	started   time.Time
	limit     time.Duration
	scale     float64
	onStop    func()
	closed    chan struct{}
}

// NewStopBar 创建停止条并启动其消息循环（后台 goroutine）。
func NewStopBar(opts StopBarOptions) (StopBar, error) {
	if opts.Rect.Empty() {
		return nil, fmt.Errorf("%w|停止条位置为空", ErrInvalidRegion)
	}
	scale := opts.Scale
	if scale <= 0 {
		scale = float64(opts.Rect.H) / stopBarDesignH
	}
	if scale <= 0 {
		scale = 1
	}
	bar := &stopBar{
		rect:    opts.Rect,
		started: opts.StartedAt,
		limit:   opts.Limit,
		scale:   scale,
		onStop:  opts.OnStop,
		closed:  make(chan struct{}),
	}
	ready := make(chan error, 1)
	go bar.loop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return bar, nil
}

func (b *stopBar) Rect() Rect { return b.rect }

func (b *stopBar) Close() {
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
func (b *stopBar) clearHWND(hwnd uintptr) {
	stopBarMu.Lock()
	if stopBars[hwnd] == b {
		delete(stopBars, hwnd)
	}
	stopBarMu.Unlock()
	b.mu.Lock()
	if b.hwnd == hwnd {
		b.hwnd = 0
	}
	b.mu.Unlock()
}

// 停止条窗口类只注册一次（类名固定，重复注册会被 Win32 拒绝并静默复用旧类），
// 消息按 hwnd 分发到对应 *stopBar 实例——否则第二次录制起会派发给首个实例的
// 方法值（计时起点/尺寸错误），并以 NewCallback 泄漏拖累进程回调上限。
var (
	stopBarClassOnce sync.Once
	stopBarMu        sync.Mutex
	stopBars         = map[uintptr]*stopBar{}
	stopBarWndProc   = windows.NewCallback(stopBarWndProcImpl)
)

func (b *stopBar) loop(ready chan<- error) {
	runtime.LockOSThread()
	defer close(b.closed)

	className, _ := windows.UTF16PtrFromString("KShellCaptureStopBar")
	cursor, _, _ := procLoadCursorW2.Call(0, idcHand)
	stopBarClassOnce.Do(func() {
		wc := wndClassEx2{
			size:      uint32(unsafe.Sizeof(wndClassEx2{})),
			wndProc:   stopBarWndProc,
			cursor:    cursor,
			className: className,
		}
		if r, _, err := procRegisterClassExW2.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			log.Printf("停止条窗口类注册失败: %v", err)
		}
	})

	hwnd, _, err := procCreateWindowExW2.Call(
		wsExTopmost|wsExToolwindow|wsExNoactivate,
		uintptr(unsafe.Pointer(className)), 0, wsPopup|wsVisible,
		uintptr(b.rect.X), uintptr(b.rect.Y), uintptr(b.rect.W), uintptr(b.rect.H),
		0, 0, 0, 0)
	if hwnd == 0 {
		ready <- fmt.Errorf("%w|创建停止条失败: %v", ErrCaptureFailed, err)
		return
	}
	b.mu.Lock()
	b.hwnd = hwnd
	b.mu.Unlock()
	stopBarMu.Lock()
	stopBars[hwnd] = b
	stopBarMu.Unlock()
	// 不设置显示亲和性（保持 WDA_NONE）：停止条必须在远程桌面 / 投屏 / 游戏串流
	// 等抓屏端可见，否则用户录制时看不到停止按钮与计时器。它「不进 GIF」由
	// maskStopBar 在停止条与选区相交时逐帧涂黑兜底，无需把窗口从抓屏中排除。
	// 创建后再显式顶一次：wsExTopmost 在部分多屏/全屏应用组合下不足以稳定置顶。
	procSetWindowPos2.Call(hwnd, hwndTopmost, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
	procSetTimer2.Call(hwnd, stopBarTimerID, 250, 0)
	ready <- nil
	runLoop2()
	// 二次清理：GetMessage 异常返回（-1）时不会走 WM_DESTROY，避免 hwnd 复用后
	// 派发到旧实例。
	b.clearHWND(hwnd)
}

// stopBarWndProcImpl 是包级单例回调：按 hwnd 找到实例再分发，未注册的
// hwnd（销毁窗口的尾部消息）走默认处理。
func stopBarWndProcImpl(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	stopBarMu.Lock()
	b := stopBars[hwnd]
	stopBarMu.Unlock()
	if b == nil {
		r, _, _ := procDefWindowProcW2.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	return b.handle(hwnd, msg, wParam, lParam)
}

func (b *stopBar) handle(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		b.paint(hwnd)
		return 0
	case wmTimer:
		procInvalidateRect2.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		if b.onStop != nil {
			go b.onStop()
		}
		procDestroyWindow2.Call(hwnd)
		return 0
	case wmClose:
		procDestroyWindow2.Call(hwnd)
		return 0
	case wmDestroy:
		procKillTimer2.Call(hwnd, stopBarTimerID)
		b.clearHWND(hwnd)
		procPostQuitMessage2.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW2.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (b *stopBar) paint(hwnd uintptr) {
	var ps paintStruct2
	hdc, _, _ := procBeginPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint2.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	b.draw(hdc)
}

// draw 把停止条绘制到给定 HDC（窗口绘制与离屏视觉验证共用）。
func (b *stopBar) draw(hdc uintptr) {
	lay := layoutStopBar(b.rect.W, b.rect.H)
	if lay.Full.Empty() {
		return
	}
	scale := float64(b.rect.H) / stopBarDesignH
	if b.scale > 0 {
		scale = b.scale
	}
	n := func(v float64) int { return int(v*scale + 0.5) }
	penW := n(1)
	if penW < 1 {
		penW = 1
	}

	// 1) 先整窗铺颜色键：圆角之外的像素保持透明，避免出现深色直角底。
	full := rect32{Left: 0, Top: 0, Right: int32(b.rect.W), Bottom: int32(b.rect.H)}
	keyBrush, _, _ := procCreateSolidBrush2.Call(borderKeyColor)
	procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&full)), keyBrush)
	procDeleteObject2.Call(keyBrush)

	// 2) 圆角胶囊底：深色填充 + 1px 描边（对齐截图工具条的 bg-black/70 + white/15）。
	bgBrush, _, _ := procCreateSolidBrush2.Call(stopBarBgColor)
	edgePen, _, _ := procCreatePen2.Call(psSolid, uintptr(penW), stopBarEdgeColor)
	oldBrush, _, _ := procSelectObject2.Call(hdc, bgBrush)
	oldPen, _, _ := procSelectObject2.Call(hdc, edgePen)
	procRoundRect2.Call(hdc,
		0, 0, uintptr(int32(b.rect.W-1)), uintptr(int32(b.rect.H-1)),
		uintptr(int32(lay.Radius*2)), uintptr(int32(lay.Radius*2)))
	procSelectObject2.Call(hdc, oldPen)
	procSelectObject2.Call(hdc, oldBrush)
	procDeleteObject2.Call(edgePen)
	procDeleteObject2.Call(bgBrush)

	// 3) 红色停止圆点（用绘制代替「■」字符，跨字体/DPI 都稳定）。
	dotBrush, _, _ := procCreateSolidBrush2.Call(stopBarDotColor)
	nullPen, _, _ := procGetStockObject2.Call(nullPenIdx)
	oldBrush, _, _ = procSelectObject2.Call(hdc, dotBrush)
	oldPen, _, _ = procSelectObject2.Call(hdc, nullPen)
	procEllipse2.Call(hdc,
		uintptr(int32(lay.Dot.X)), uintptr(int32(lay.Dot.Y)),
		uintptr(int32(lay.Dot.X+lay.Dot.W)), uintptr(int32(lay.Dot.Y+lay.Dot.H)))
	procSelectObject2.Call(hdc, oldPen)
	procSelectObject2.Call(hdc, oldBrush)
	procDeleteObject2.Call(dotBrush)

	// 4) 竖分隔线：按钮区与计时器区分离。
	sepRect := rect32{
		Left:   int32(lay.Divider.X),
		Top:    int32(lay.Divider.Y),
		Right:  int32(lay.Divider.X + lay.Divider.W),
		Bottom: int32(lay.Divider.Y + lay.Divider.H),
	}
	sepBrush, _, _ := procCreateSolidBrush2.Call(stopBarSepColor)
	procFillRect2.Call(hdc, uintptr(unsafe.Pointer(&sepRect)), sepBrush)
	procDeleteObject2.Call(sepBrush)

	// 5) 文本：雅黑「停止」+ Consolas 计时器；计时器分「当前时间 / 上限」两色。
	procSetBkMode2.Call(hdc, transparentBk)
	elapsed := time.Since(b.started)
	if elapsed < 0 {
		elapsed = 0
	}

	labelFont := createStopBarFont(n(13), fwMedium, "Microsoft YaHei UI")
	if labelFont != 0 {
		oldFont, _, _ := procSelectObject2.Call(hdc, labelFont)
		labelRect := rect32{
			Left: int32(lay.Label.X), Top: int32(lay.Label.Y),
			Right: int32(lay.Label.X + lay.Label.W), Bottom: int32(lay.Label.Y + lay.Label.H),
		}
		label, _ := windows.UTF16PtrFromString("停止")
		procSetTextColor2.Call(hdc, stopBarTextColor)
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(label)), ^uintptr(0),
			uintptr(unsafe.Pointer(&labelRect)), dtCenter|dtVCenter|dtSingleLine)
		procSelectObject2.Call(hdc, oldFont)
		procDeleteObject2.Call(labelFont)
	}

	timerFont := createStopBarFont(n(13), fwSemibold, "Consolas")
	if timerFont != 0 {
		oldFont, _, _ := procSelectObject2.Call(hdc, timerFont)
		timerRect := rect32{
			Left: int32(lay.Timer.X), Top: int32(lay.Timer.Y),
			Right: int32(lay.Timer.X + lay.Timer.W), Bottom: int32(lay.Timer.Y + lay.Timer.H),
		}
		// 先量「当前时间」的宽度（DT_CALCRECT 不绘制），再分段画两种颜色。
		measure := timerRect
		cur := clockText(elapsed)
		curTxt, _ := windows.UTF16PtrFromString(cur)
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(curTxt)), ^uintptr(0),
			uintptr(unsafe.Pointer(&measure)), dtCalcRect|dtSingleLine)
		curW := measure.Right - measure.Left

		procSetTextColor2.Call(hdc, stopBarTextColor)
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(curTxt)), ^uintptr(0),
			uintptr(unsafe.Pointer(&timerRect)), dtVCenter|dtSingleLine)

		suffix := " / " + clockText(b.limit)
		suffixTxt, _ := windows.UTF16PtrFromString(suffix)
		suffixRect := rect32{
			Left:   timerRect.Left + curW,
			Top:    timerRect.Top,
			Right:  timerRect.Right,
			Bottom: timerRect.Bottom,
		}
		procSetTextColor2.Call(hdc, stopBarMutedColor)
		procDrawTextW2.Call(hdc, uintptr(unsafe.Pointer(suffixTxt)), ^uintptr(0),
			uintptr(unsafe.Pointer(&suffixRect)), dtVCenter|dtSingleLine)
		procSelectObject2.Call(hdc, oldFont)
		procDeleteObject2.Call(timerFont)
	}
}

// createStopBarFont 按像素高度创建字体；失败返回 0（调用方跳过该段文字）。
// nHeight 传负值表示字符高度而非单元格高度，避免不同字体行高差异导致文字偏上。
func createStopBarFont(height int, weight uintptr, face string) uintptr {
	if height < 1 {
		height = 1
	}
	facePtr, _ := windows.UTF16PtrFromString(face)
	font, _, _ := procCreateFontW.Call(
		uintptr(int32(-height)), 0, 0, 0,
		weight, 0, 0, 0,
		charsetDefault, 0, 0, antialiasedQuality, 0,
		uintptr(unsafe.Pointer(facePtr)),
	)
	return font
}

// clockText 把时长格式化为 mm:ss。
func clockText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// runLoop2 是标准 Win32 消息泵（与热键/托盘同范式），阻塞至 WM_QUIT。
func runLoop2() {
	var m msgStruct2
	for {
		ret, _, _ := procGetMessageW2.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(ret) {
		case -1, 0:
			return
		}
		procTranslateMessage2.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW2.Call(uintptr(unsafe.Pointer(&m)))
	}
}

type msgStruct2 struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point32
}

var procGetMessageW2 = modUser32.NewProc("GetMessageW")

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
