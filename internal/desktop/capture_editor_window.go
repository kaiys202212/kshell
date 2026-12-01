package desktop

import (
	"fmt"
	"image"
	"log"
	"time"

	"github.com/yangk/kshell/internal/capture"
)

// imgPoint 是相对显示器工作区左上角的偏移（物理像素）。
type imgPoint struct{ X, Y int }

// editorRect 是浮窗目标矩形（虚拟屏绝对物理像素）。
type editorRect struct{ X, Y, W, H int }

// captureWindowSnapshot 是进入截图前记录的主窗状态，离开编辑器时据此恢复原状。
type captureWindowSnapshot struct {
	// hidden 是「收尾后是否保持隐藏」：截图前已在托盘，或为抓取隐藏过（hide_window）。
	hidden     bool
	maximised  bool         // 截图前是否最大化
	minimised  bool         // 截图前是否最小化
	rect       capture.Rect // 截图前窗口矩形（物理像素）
	minW, minH int          // 恢复时还原的最小尺寸（main.go 的 960×640）
}

// 主窗最小尺寸（对齐 main.go 的 MinWidth/MinHeight）；浮窗可能更小，进入前需放宽。
const (
	captureEditorMinW = 960
	captureEditorMinH = 640
	// captureEditorChromeLogical 是顶栏(44)+底栏(40) 的高度合计（逻辑像素）；按显示器 Scale 换算。
	captureEditorChromeLogical = 84
	// 浮窗最小尺寸（逻辑像素）：顶栏三段式单行不折行的最小可用宽度，及 stage 可视高度下限。
	captureEditorMinLogicalW = 760
	captureEditorMinLogicalH = 480
)

// 平台注入接缝：windows 实现注入真实 Win32 操作；其它平台注入 no-op。
// 全部是函数变量，便于单测替换，避免真操作窗口。
var (
	// captureWindowHwnd 返回主窗句柄（0 表示取不到）。
	captureWindowHwnd func() uintptr
	// captureWindowRectFn 读取指定窗口的物理像素矩形。
	captureWindowRectFn func(hwnd uintptr) (capture.Rect, bool)
	// captureWindowZoomed 报告窗口是否最大化（IsZoomed）。
	captureWindowZoomed func(hwnd uintptr) bool
	// captureWindowIconic 报告窗口是否最小化（IsIconic）。
	captureWindowIconic func(hwnd uintptr) bool
	// captureWindowSetPos 把窗口移到 r（topmost 控制置顶）；show=false 时只定位、
	// 保持隐藏（进入预览先定位，等前端渲染完成再统一显示），成功返回 true。
	captureWindowSetPos func(hwnd uintptr, r editorRect, topmost, show bool) bool
	// captureWindowClearMaximised 在窗口保持隐藏的前提下取消最大化（Win32 直接清
	// WS_MAXIMIZE）。Wails 的 runtime.WindowUnmaximise 内部会 ShowWindow(SW_SHOW)，
	// 会把隐藏的主窗在旧几何上闪出来；成功返回 true，失败回落 runtime 版本。
	captureWindowClearMaximised func(hwnd uintptr) bool
	// captureWindowTopmost 开/关置顶而不改几何。
	captureWindowTopmost func(hwnd uintptr, on bool)
	// editorPlacementsLoad/Save 读写位置记忆（按显示器签名分桶）。
	editorPlacementsLoad func() map[string]imgPoint
	editorPlacementsSave func(map[string]imgPoint) error
)

// captureEditorShowFallback 是前端未回调 CaptureEditorReady 时的兜底显示延迟：
// 前端异常时窗口不能永远不出现，最坏退化为「稍晚出现」（旧行为）。
// 留足大图（4K PNG base64 传输 + 解码）的时间，避免抢在渲染完成前显示旧界面。
var captureEditorShowFallback = 3 * time.Second

// monitorSignature 返回显示器的稳定签名："WxH+X+Y"。
// 按几何而非枚举序号，显示器布局变化时旧键自然失配，位置记忆自动回退居中。
func monitorSignature(m capture.Rect) string {
	return fmt.Sprintf("%dx%d+%d+%d", m.W, m.H, m.X, m.Y)
}

// computeEditorWindowRect 计算截图编辑器浮窗的目标矩形（虚拟屏绝对物理像素）。
//
// 规则（见设计文档 §4.4）：
//   - 图片 1:1 展示；窗口宽高至少为最小窗口（minW × minH，均为物理像素）。
//   - 窗口高 = 显示图片高 + chromeH（顶栏+底栏，物理像素）。
//   - 仅当超出工作区时才等比缩小图片适配（保留大图缩放，此时最小值不生效）。
//   - 位置：有记忆偏移则用 work 左上角 + 偏移；否则工作区居中。
//   - 最终夹紧进工作区，保证不溢出（含窗口比工作区还大时贴左上）。
//
// minW/minH 由调用方按显示器 Scale 换算后传入（逻辑像素 × scale）：小图开窗与
// 后续 grip 缩放的夹紧下限必须一致，否则首次拖动会跳一下。
func computeEditorWindowRect(imgW, imgH int, work capture.Rect, remembered *imgPoint, chromeH, minW, minH int) editorRect {
	if imgW <= 0 || imgH <= 0 {
		return editorRect{X: work.X, Y: work.Y, W: 1, H: 1}
	}
	if chromeH < 0 {
		chromeH = 0
	}
	availW := work.W
	availH := work.H - chromeH
	if availH < 1 {
		availH = 1
	}
	scale := 1.0
	if s := float64(availW) / float64(imgW); s < scale {
		scale = s
	}
	if s := float64(availH) / float64(imgH); s < scale {
		scale = s
	}
	dispW := int(float64(imgW)*scale + 0.5)
	dispH := int(float64(imgH)*scale + 0.5)
	if dispW < 1 {
		dispW = 1
	}
	if dispH < 1 {
		dispH = 1
	}
	winW := dispW
	winH := dispH + chromeH
	// 不小于最小窗口：小图也开一个 minW×minH（物理像素）的窗，图片在 stage 内 1:1 居中。
	if winW < minW {
		winW = minW
	}
	if winH < minH {
		winH = minH
	}

	var x, y int
	if remembered != nil {
		x = work.X + remembered.X
		y = work.Y + remembered.Y
	} else {
		x = work.X + (work.W-winW)/2
		y = work.Y + (work.H-winH)/2
	}
	// 夹紧进工作区：窗口比工作区还大时贴左上（max 0）。
	if maxX := work.Right() - winW; x > maxX {
		x = maxX
	}
	if x < work.X {
		x = work.X
	}
	if maxY := work.Bottom() - winH; y > maxY {
		y = maxY
	}
	if y < work.Y {
		y = work.Y
	}
	return editorRect{X: x, Y: y, W: winW, H: winH}
}

// clampEditorResize 把目标尺寸夹进工作区：保持左上角不变，宽高不低于最小值，
// 超出工作区右下边界时只收缩不改位置。纯函数，便于单测。
func clampEditorResize(cur editorRect, wantW, wantH int, work capture.Rect, minW, minH int) editorRect {
	w, h := wantW, wantH
	if w < minW {
		w = minW
	}
	if h < minH {
		h = minH
	}
	if maxW := work.Right() - cur.X; w > maxW {
		w = maxW
	}
	if maxH := work.Bottom() - cur.Y; h > maxH {
		h = maxH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return editorRect{X: cur.X, Y: cur.Y, W: w, H: h}
}

// monitorFor 返回包含 p 的显示器（p 为物理像素屏坐标）；p 不在任何屏时回落首个。
func monitorFor(ms []capture.Monitor, p imgPoint) capture.Monitor {
	if m, ok := capture.MonitorAt(ms, image.Pt(p.X, p.Y)); ok {
		return m
	}
	if len(ms) > 0 {
		return ms[0]
	}
	return capture.Monitor{}
}

// captureWindowState 记录进入截图前的主窗状态，供 exit 恢复。
// 返回的 hidden 只是「当前是否在托盘」的初值；调用方必须按收尾语义改写它
// （见 screenshotSelectFlow / enterGifPreview）：它为 true 表示收尾后保持隐藏。
// ctx/hwnd 缺失时返回零值快照（enter/exit 仍安全，只是不改窗口）。
func (a *App) captureWindowState() captureWindowSnapshot {
	snap := captureWindowSnapshot{minW: captureEditorMinW, minH: captureEditorMinH}
	a.mu.Lock()
	snap.hidden = a.windowHidden
	a.mu.Unlock()
	if captureWindowHwnd == nil {
		return snap
	}
	hwnd := captureWindowHwnd()
	if hwnd == 0 {
		return snap
	}
	if captureWindowZoomed != nil {
		snap.maximised = captureWindowZoomed(hwnd)
	}
	if captureWindowIconic != nil {
		snap.minimised = captureWindowIconic(hwnd)
	}
	if captureWindowRectFn != nil {
		if r, ok := captureWindowRectFn(hwnd); ok {
			snap.rect = r
		}
	}
	return snap
}

// enterCaptureEditorWindow 把主窗改造为贴合图片的浮窗（frameless 自绘，工具条即拖动区）。
// 全程保持主窗隐藏，等前端预览挂载完成（CaptureEditorReady / 兜底定时器）才显示：
// 否则用户会先看到主界面在旧几何（最大化）上闪一下再被压成小窗。
// 复用现有编辑器 overlay：小窗铺满后看不到 kshell 界面。失败时回退到旧的全屏 overlay。
func (a *App) enterCaptureEditorWindow(snap captureWindowSnapshot, imgW, imgH int, region capture.Rect) bool {
	// 与 show/exit 串行：避免进入过程中被 ready 回调抢先显示。
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()

	// fallbackFullscreen 回退到旧的全屏 overlay：取消「待就绪」并立刻显示主窗，
	// 保证编辑器/预览至少可见。既然最终渲染在可见的主窗里，快照就不能再要求
	// 「收尾后保持隐藏」——否则 copy/取消时会把用户正在看的主窗藏进托盘。
	fallbackFullscreen := func() bool {
		a.cancelCaptureEditorShow()
		snap.hidden = false
		a.ensureMainWindowVisible()
		return false
	}

	hwnd := uintptr(0)
	if captureWindowHwnd != nil {
		hwnd = captureWindowHwnd()
	}
	if ctx == nil || hwnd == 0 {
		// 取不到窗口（测试/异常）：回退旧行为，保证编辑器至少可见。
		return fallbackFullscreen()
	}

	// 记录快照：无论后续几何是否成功，exit 都按它恢复。
	a.mu.Lock()
	a.editorWindow = &snap
	a.editorShowPending = true
	a.editorShowSince = time.Now()
	a.mu.Unlock()

	// 解除最小化/最大化：最大化窗口 SetWindowPos 不会缩小，必须先还原。
	// 优先用 Win32 在隐藏状态下清 WS_MAXIMIZE；Wails 的 Unmaximise 内部会
	// ShowWindow(SW_SHOW)，把主窗在还原后的几何上闪出来，只作失败回退。
	if snap.minimised {
		windowUnminimise(ctx)
	}
	if snap.maximised {
		if captureWindowClearMaximised == nil || !captureWindowClearMaximised(hwnd) {
			log.Printf("隐藏态清 WS_MAXIMIZE 失败，回落 Wails Unmaximise（可能闪一下）")
			windowUnmaximise(ctx)
		}
	}
	// 上面两步都可能让窗口重新可见（Wails Restore 内部 ShowWindow），统一再收起：
	// 几何改动与前端渲染完成前主窗必须不可见。
	windowHide(ctx)
	a.setWindowHidden(true)
	if windowSetMinSize != nil {
		windowSetMinSize(ctx, 1, 1)
	}

	// 框选所在显示器（相对 region 中心判定），用其 WorkArea 定位并夹紧。
	ms, _ := captureSystem().Monitors()
	mon := monitorFor(ms, imgPoint{X: region.X + region.W/2, Y: region.Y + region.H/2})
	work := mon.WorkArea
	if work.Empty() {
		work = mon.Bounds
	}
	if work.Empty() {
		// 拿不到显示器几何：回退全屏 overlay。
		return fallbackFullscreen()
	}
	var remembered *imgPoint
	if editorPlacementsLoad != nil {
		if p, ok := editorPlacementsLoad()[monitorSignature(mon.Bounds)]; ok {
			remembered = &p
		}
	}
	scale := mon.Scale
	if scale <= 0 {
		scale = 1
	}
	chromeH := int(float64(captureEditorChromeLogical)*scale + 0.5)
	minW := int(float64(captureEditorMinLogicalW)*scale + 0.5)
	minH := int(float64(captureEditorMinLogicalH)*scale + 0.5)
	r := computeEditorWindowRect(imgW, imgH, work, remembered, chromeH, minW, minH)

	// show=false：只定位，保持隐藏；等前端就绪再显示。
	if captureWindowSetPos != nil && !captureWindowSetPos(hwnd, r, true, false) {
		log.Printf("截图浮窗几何应用失败，回退全屏 overlay")
		return fallbackFullscreen()
	}
	a.scheduleCaptureEditorShow()
	log.Printf("截图浮窗已进入（隐藏待就绪）：显示器=%s 目标=%+v 图片=%dx%d", monitorSignature(mon.Bounds), r, imgW, imgH)
	return true
}

// scheduleCaptureEditorShow 在浮窗定位后安排兜底显示：前端异常时不至于窗口永不出现。
func (a *App) scheduleCaptureEditorShow() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.editorShowPending {
		return
	}
	if a.editorShowTimer != nil {
		a.editorShowTimer.Stop()
	}
	a.editorShowTimer = time.AfterFunc(captureEditorShowFallback, func() {
		a.showCaptureEditorWindow()
	})
}

// cancelCaptureEditorShow 取消待显示状态（幂等）：exit 与回退路径调用，避免前端
// 晚到的 ready 或兜底定时器在主窗恢复后再显示一次。
func (a *App) cancelCaptureEditorShow() {
	a.mu.Lock()
	a.editorShowPending = false
	t := a.editorShowTimer
	a.editorShowTimer = nil
	a.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

// showCaptureEditorWindow 显示浮窗（幂等）：CaptureEditorReady 与兜底定时器共用，
// 只有仍处于待显示状态时才真正 windowShow。
func (a *App) showCaptureEditorWindow() {
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	a.mu.Lock()
	if !a.editorShowPending {
		a.mu.Unlock()
		return
	}
	a.editorShowPending = false
	t := a.editorShowTimer
	a.editorShowTimer = nil
	since := a.editorShowSince
	ctx := a.ctx
	a.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if ctx == nil {
		return
	}
	windowShow(ctx)
	a.setWindowHidden(false)
	if since.IsZero() {
		log.Printf("截图浮窗已显示")
	} else {
		log.Printf("截图浮窗已显示（进入→显示 %s）", time.Since(since).Round(time.Millisecond))
	}
}

// CaptureEditorReady 由前端在编辑器/录制预览挂载完成后调用：窗口到这时才显示，
// 避免用户在最终几何确定前看到主界面被压缩的中间态。重复调用无害。
func (a *App) CaptureEditorReady() {
	a.showCaptureEditorWindow()
}

// ResizeCaptureEditorWindow 按逻辑像素调整编辑浮窗大小（前端 grip 调用）。
// 仅在已进入浮窗时生效；越界自动夹紧到当前显示器工作区，保持左上角不变。
func (a *App) ResizeCaptureEditorWindow(width, height int) error {
	a.mu.Lock()
	snap := a.editorWindow
	a.mu.Unlock()
	if snap == nil {
		return fmt.Errorf("err.capture.edit_expired|未处于编辑浮窗")
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("err.capture.edit_size_invalid|尺寸非法")
	}
	hwnd := uintptr(0)
	if captureWindowHwnd != nil {
		hwnd = captureWindowHwnd()
	}
	if hwnd == 0 || captureWindowSetPos == nil {
		return fmt.Errorf("err.capture.edit_expired|取不到窗口")
	}

	scale := 1.0
	work := capture.Rect{}
	ms, _ := captureSystem().Monitors()
	cur := editorRect{}
	if captureWindowRectFn != nil {
		if r, ok := captureWindowRectFn(hwnd); ok {
			cur = editorRect{X: r.X, Y: r.Y, W: r.W, H: r.H}
		}
	}
	cx := cur.X + cur.W/2
	cy := cur.Y + cur.H/2
	mon := monitorFor(ms, imgPoint{X: cx, Y: cy})
	if mon.Scale > 0 {
		scale = mon.Scale
	}
	work = mon.WorkArea
	if work.Empty() {
		work = mon.Bounds
	}
	if work.Empty() {
		return fmt.Errorf("err.capture.edit_expired|取不到工作区")
	}

	wantW := int(float64(width)*scale + 0.5)
	wantH := int(float64(height)*scale + 0.5)
	minW := int(float64(captureEditorMinLogicalW)*scale + 0.5)
	minH := int(float64(captureEditorMinLogicalH)*scale + 0.5)
	target := clampEditorResize(cur, wantW, wantH, work, minW, minH)
	if !captureWindowSetPos(hwnd, target, true, true) {
		return fmt.Errorf("err.capture.edit_resize_failed|调整大小失败")
	}
	return nil
}

// exitCaptureEditorWindow 从浮窗恢复主窗原状（幂等）：按快照语义决定可见性，
// 为截图/录制隐藏过的主窗保持隐藏（copy/取消/关闭等去向不主动弹主窗）。
// 仅供非结果去向（取消/关闭/丢弃/退出）使用；attach/copy 提交出口必须走
// exitCaptureEditorWindowAfterDeliver，由它按去向决定是否强制显示主窗。
func (a *App) exitCaptureEditorWindow() {
	a.exitCaptureEditorWindowWithVisibility(false)
}

// exitCaptureEditorWindowAfterDeliver 按结果去向恢复主窗：仅 attach（添加到 Agent Hub
// 输入框）时主动显示主窗，让用户看到刚加上的附件；copy/关闭等其它去向保持快照语义。
func (a *App) exitCaptureEditorWindowAfterDeliver(deliver string) {
	a.exitCaptureEditorWindowWithVisibility(deliver == DeliverAttach)
}

// exitCaptureEditorWindowWithVisibility 从浮窗恢复主窗原状（幂等）：记录当前位置、
// 关置顶、还原最小尺寸/最大化/矩形，再按 forceShow/快照恢复可见性。
// forceShow 为 true 时无视快照直接显示主窗；否则 snap.hidden 决定收尾后是否保持隐藏。
// 未进入浮窗时直接返回，不做任何窗口操作。
func (a *App) exitCaptureEditorWindowWithVisibility(forceShow bool) {
	// 与 show 串行：先取消待显示，再恢复几何，晚到的 ready 不得在恢复后显示。
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	a.cancelCaptureEditorShow()
	a.mu.Lock()
	snap := a.editorWindow
	ctx := a.ctx
	a.mu.Unlock()
	if snap == nil {
		return
	}
	// 先摘标记再操作，避免重入时重复恢复。
	a.mu.Lock()
	a.editorWindow = nil
	a.mu.Unlock()

	hwnd := uintptr(0)
	if captureWindowHwnd != nil {
		hwnd = captureWindowHwnd()
	}

	// 记录当前位置（按窗口所在显示器分桶），供下次该显示器复用。
	if hwnd != 0 && captureWindowRectFn != nil {
		if r, ok := captureWindowRectFn(hwnd); ok {
			a.recordEditorPlacement(r)
		}
	}

	if hwnd != 0 && captureWindowTopmost != nil {
		captureWindowTopmost(hwnd, false)
	}
	if ctx != nil && windowSetMinSize != nil {
		windowSetMinSize(ctx, snap.minW, snap.minH)
	}
	// 恢复窗口几何/最大化。
	if ctx != nil {
		if snap.maximised {
			windowMaximise(ctx)
		} else if hwnd != 0 && captureWindowSetPos != nil {
			captureWindowSetPos(hwnd, editorRect{
				X: snap.rect.X, Y: snap.rect.Y, W: snap.rect.W, H: snap.rect.H,
			}, false, false)
		}
	}
	// 恢复可见性：attach 强制显示；其余按快照——原本隐藏/为抓取隐藏过的重新隐藏。
	if ctx != nil {
		if forceShow || !snap.hidden {
			windowShow(ctx)
			a.setWindowHidden(false)
		} else {
			windowHide(ctx)
			a.setWindowHidden(true)
		}
	}
	log.Printf("截图浮窗已退出：恢复最大化=%v 隐藏=%v 强制显示=%v 矩形=%+v", snap.maximised, snap.hidden, forceShow, snap.rect)
}

// recordEditorPlacement 把当前窗口位置按所在显示器记入位置表并落盘。
func (a *App) recordEditorPlacement(rect capture.Rect) {
	if editorPlacementsSave == nil {
		return
	}
	ms, err := captureSystem().Monitors()
	if err != nil || len(ms) == 0 {
		return
	}
	cx := rect.X + rect.W/2
	cy := rect.Y + rect.H/2
	mon := monitorFor(ms, imgPoint{X: cx, Y: cy})
	if mon.Bounds.W == 0 {
		return
	}
	// 偏移以工作区左上角为原点到：与 enter 的 work.X+remembered.X 一致；
	// 任务栏在左/上时 WorkArea 与 Bounds 原点不同，用错原点会导致每次循环漂移。
	work := mon.WorkArea
	if work.Empty() {
		work = mon.Bounds
	}
	var table map[string]imgPoint
	if editorPlacementsLoad != nil {
		table = editorPlacementsLoad()
	}
	if table == nil {
		table = map[string]imgPoint{}
	}
	table[monitorSignature(mon.Bounds)] = imgPoint{X: rect.X - work.X, Y: rect.Y - work.Y}
	if err := editorPlacementsSave(table); err != nil {
		log.Printf("截图浮窗位置记忆落盘失败: %v", err)
	}
}
