package desktop

import (
	"fmt"
	"image"
	"io/fs"
	"log"
	"sync"
	"time"

	"github.com/yangk/kshell/internal/capture"
)

// imgPoint 是相对显示器工作区左上角的偏移（物理像素）。
type imgPoint struct{ X, Y int }

// editorRect 是浮窗目标矩形（虚拟屏绝对物理像素）。
type editorRect struct{ X, Y, W, H int }

// captureWindowSnapshot 记录进入浮层前的语义状态。原生独立窗方案下主窗全程不被
// 移动/缩放/显隐，快照只剩「收尾后是否把主窗带到前台」一个用途：attach 强制显示、
// copy/save/关闭保持现状由调用方决定；overlay 回退路径仍按 hidden 恢复主窗可见性。
type captureWindowSnapshot struct {
	// hidden 是 overlay 回退路径的收尾可见性（原生路径不使用）：为 true 表示收尾
	// 后保持隐藏。原生路径完全不碰主窗，故该字段只对 overlay 回退有意义。
	hidden bool
	// overlay 表示本窗口是「全屏快照浮层」（而非 GIF 预览小窗）：收尾不记忆
	// 窗口位置（每次都要覆盖整个虚拟屏）。
	overlay bool
}

// 主窗最小尺寸（对齐 main.go 的 MinWidth/MinHeight）。
const (
	captureEditorMinW = 960
	captureEditorMinH = 640
	// captureEditorChromeLogical 是顶栏(44)+底栏(40) 的高度合计（逻辑像素）；按显示器 Scale 换算。
	captureEditorChromeLogical = 84
	// 浮窗最小尺寸（逻辑像素）：顶栏三段式单行不折行的最小可用宽度，及 stage 可视高度下限。
	captureEditorMinLogicalW = 760
	captureEditorMinLogicalH = 480
)

// offscreenStageRect 返回原生窗「预热期」使用的屏幕外矩形：与目标同尺寸、垂直贴
// 虚拟屏顶部、整窗落在虚拟屏左侧之外。窗口先以可见状态停在这里，让 WebView2 在
// 可见窗口上完成加载与首帧合成；ready 后再移到目标矩形，避免冷启动首次显示只有
// 一张空白合成表面（用户看到整块不透明页面，直到操作才重绘）。
func offscreenStageRect(target, virt editorRect) editorRect {
	if target.W <= 0 || target.H <= 0 {
		return target
	}
	gap := 200
	x := virt.X - target.W - gap
	if virt.W <= 0 || virt.H <= 0 {
		// 拿不到虚拟屏（极少见）：退到固定的远负坐标，保证整窗在屏幕外。
		x = -target.W - 10000
	}
	return editorRect{X: x, Y: virt.Y, W: target.W, H: target.H}
}

// captureOpener 是「原生独立截图窗口」的平台接缝：Windows 注入真实实现，其它平台为 nil
// （截图本身 Windows-only）。所有方法都必须线程安全、不阻塞调用方：
//   - Open 在独立消息循环线程上创建窗口 + 内嵌 WebView2，阻塞到 WebView2 就绪后返回是否成功；
//     窗口在 Open 期间停在虚拟屏外的预热位置（可见但不激活）持续渲染；
//   - Show 把预热窗移入目标矩形并激活（前端渲染完成后调用）；
//   - Resize 按物理像素调整窗口/视口（grip 拖拽）；
//   - Rect 返回当前窗口物理矩形（记录位置记忆用）；
//   - Close 关闭窗口并结束其消息循环。
type captureOpener interface {
	Open(app *App, spec captureStageSpec) bool
	Show() bool
	Resize(w, h int, scale float64) bool
	Rect() (editorRect, bool)
	Close()
	// Dispatch 把一条事件派发到该窗口的前端（window.__captureDispatch）；窗口不可用时返回 false。
	Dispatch(name string, payload any) bool
}

// captureNative 是「原生独立截图窗口」的平台实现（Windows 注入真实实现，其它平台 nil）。
// 平台无关逻辑只经本变量操作窗口，方便测试替换。
var (
	// editorPlacementsLoad/Save 读写位置记忆（按显示器签名分桶）。
	editorPlacementsLoad func() map[string]imgPoint
	editorPlacementsSave func(map[string]imgPoint) error
)

// captureNative 默认 nil（非 Windows）；Windows 由 init 注入真实实现。
var captureNative captureOpener

// captureStageSpec 是打开原生窗口所需的初始几何与资源。
type captureStageSpec struct {
	Rect   editorRect // 初始物理矩形（虚拟屏绝对坐标）
	Scale  float64    // 显示器缩放（WebView2 光栅化比例）
	Assets fs.FS      // 已定位到前端构建根（含 index.html）的只读资源
}

// captureReadyTimeout 是「原生窗已创建但前端迟迟不调 CaptureEditorReady」的兜底时限。
// 正常情况下前端挂载后几百毫秒内就会调 ready 显示窗口；超过该时限说明握手链路异常
// （页面资源没加载、脚本报错等），此时绝不能让窗口永久隐藏并占着 editing/gifpreview
// 状态机——主动收尾回 idle 并保留主窗现状（主窗全程未被动过，不涉及把主窗拉出）。
// 声明为 var 便于测试用短时限验证。
var captureReadyTimeout = 10 * time.Second

// captureEditorShowFallback 已删除：原生窗方案不再有兜底定时器，主窗也不会被抢显。
// 取而代之的是 captureReadyTimeout 的「显示握手兜底」（见 armCaptureReadyWatchdog）：
// 它绝不触碰主窗，只在原生窗从未显示时关窗并复位状态。

// captureWinToken 是原生浮窗的会话令牌：每次 enter 生成新值；握手兜底/退出都校验它，
// 确保迟到的旧定时器不会误伤后来新建的浮窗。
var captureWinToken uint64
var captureWinTokenMu sync.Mutex

// armCaptureReadyWatchdog 在原生窗进入「待就绪」后启动一次性兜底：若在时限内仍未
// 收到 CaptureEditorReady（editorShown 未置位），则判定握手失败，关窗并把
// editing/gifpreview 收口回 idle（不改主窗）。token 与会话绑定，过期即忽略。
func (a *App) armCaptureReadyWatchdog(token uint64) {
	time.AfterFunc(captureReadyTimeout, func() {
		safeCall("capture-ready-watchdog", func() {
			captureWinTokenMu.Lock()
			stale := token != captureWinToken
			captureWinTokenMu.Unlock()
			if stale {
				return
			}
			a.mu.Lock()
			active := a.editorWindow != nil && !a.editorOverlay && !a.editorShown
			a.mu.Unlock()
			if !active {
				return
			}
			log.Printf("原生截图窗口 %.0fs 未收到前端就绪信号，判定握手失败：关窗并复位状态", captureReadyTimeout.Seconds())
			a.failCaptureWindowHandshake()
		})
	})
}

// failCaptureWindowHandshake 兜底收尾：关闭卡死的原生窗，并把仍停在 editing/gifpreview
// 的状态机复位回 idle（否则后续截图/录制入口全部 busy）。主窗不被触碰。
func (a *App) failCaptureWindowHandshake() {
	a.exitCaptureEditorWindow() // 关闭原生窗、清 editorWindow（overlay 分支不会命中）

	a.captureMu.Lock()
	reset := false
	switch a.captureState {
	case CaptureStateOverlay:
		if a.pendingOverlay != nil {
			a.pendingOverlay = nil
			reset = true
		}
	case CaptureStateGifPreview:
		if a.pendingGifPreview != nil {
			a.pendingGifPreview = nil
			reset = true
		}
	}
	if reset {
		a.captureState = CaptureStateIdle
	}
	a.captureMu.Unlock()
	if reset {
		a.reportCaptureError("window", fmt.Errorf("err.capture.window_ready_timeout|截图窗口未能显示（前端未就绪）"))
		a.emitCaptureStatus()
	}
}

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

// captureWindowState 记录进入截图前的语义状态。原生独立窗方案下主窗不被触碰，
// 快照只剩「overlay 回退时收尾是否保持隐藏」一个用途；调用方会按去向改写 hidden。
func (a *App) captureWindowState() captureWindowSnapshot {
	a.mu.Lock()
	hidden := a.windowHidden
	a.mu.Unlock()
	return captureWindowSnapshot{hidden: hidden}
}

// enterCaptureEditorWindow 为 GIF 预览打开一个「原生独立窗口」（截图走
// enterCaptureOverlayWindow，覆盖整个虚拟屏）。主窗全程不移动、不缩放、不改显隐——
// 只有收尾 attach 才经 exitCaptureEditorWindowWithVisibility 把主窗带回前台。
// 返回 false 表示原生窗口不可用（非 Windows / WebView2 创建失败），此时回退旧的全屏
// overlay 路径（同步兜底，不是定时器）。
func (a *App) enterCaptureEditorWindow(snap captureWindowSnapshot, imgW, imgH int, region capture.Rect) bool {
	// 与 show/exit 串行：避免进入过程中被 ready 回调抢先显示/关闭。
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	// 框选所在显示器（相对 region 中心判定），用其 WorkArea 定位并夹紧。
	ms, _ := captureSystem().Monitors()
	mon := monitorFor(ms, imgPoint{X: region.X + region.W/2, Y: region.Y + region.H/2})
	work := mon.WorkArea
	if work.Empty() {
		work = mon.Bounds
	}

	// fallbackOverlay 回退旧的全屏 overlay：主窗当浮窗、前端全屏渲染编辑器。
	// 只有原生窗口不可用（非 Windows / WebView2 创建失败 / 拿不到显示器几何）时才走。
	fallbackOverlay := func() bool {
		a.mu.Lock()
		a.editorWindow = &snap
		a.editorOverlay = true
		a.editorShown = false
		a.mu.Unlock()
		a.ensureMainWindowVisible()
		return false
	}

	if captureNative == nil || work.Empty() {
		return fallbackOverlay()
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

	a.mu.Lock()
	assets := a.opts.Assets
	a.mu.Unlock()

	if !captureNative.Open(a, captureStageSpec{Rect: r, Scale: scale, Assets: assets}) {
		log.Printf("原生截图窗口创建失败，回退全屏 overlay")
		return fallbackOverlay()
	}

	a.mu.Lock()
	a.editorWindow = &snap
	a.editorOverlay = false
	a.editorShown = false
	a.mu.Unlock()
	log.Printf("原生截图窗口已创建（屏外预热待就绪）：显示器=%s 目标=%+v 图片=%dx%d", monitorSignature(mon.Bounds), r, imgW, imgH)
	// 启动显示握手兜底：超时未 ready 则关窗并复位状态，杜绝「永久隐藏+占用状态机」死局。
	captureWinTokenMu.Lock()
	captureWinToken++
	token := captureWinToken
	captureWinTokenMu.Unlock()
	a.armCaptureReadyWatchdog(token)
	return true
}

// enterCaptureOverlayWindow 为截图打开覆盖整个虚拟屏的「快照浮层」原生窗。
// 与 GIF 预览小窗共用 Open / 显示握手 / 兜底，但矩形固定为虚拟屏并集（可为负
// 坐标）且不做位置记忆。返回 false 表示原生窗不可用（非 Windows / WebView2
// 创建失败 / 拿不到虚拟屏几何）：截图浮层没有主窗 overlay 回退（旧编辑器已移除），
// 调用方按失败出口报告。
func (a *App) enterCaptureOverlayWindow(snap captureWindowSnapshot, virt capture.Rect, scale float64) bool {
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	if captureNative == nil || virt.Empty() {
		return false
	}
	if scale <= 0 {
		scale = 1
	}
	a.mu.Lock()
	assets := a.opts.Assets
	a.mu.Unlock()

	r := editorRect{X: virt.X, Y: virt.Y, W: virt.W, H: virt.H}
	if !captureNative.Open(a, captureStageSpec{Rect: r, Scale: scale, Assets: assets}) {
		log.Printf("截图浮层创建失败")
		return false
	}

	snap.overlay = true
	a.mu.Lock()
	a.editorWindow = &snap
	a.editorOverlay = false
	a.editorShown = false
	a.mu.Unlock()
	log.Printf("截图浮层已创建（屏外预热待就绪）：虚拟屏=%s", monitorSignature(virt))
	// 与编辑器小窗共用显示握手兜底：超时未 ready 则关窗并复位状态。
	captureWinTokenMu.Lock()
	captureWinToken++
	token := captureWinToken
	captureWinTokenMu.Unlock()
	a.armCaptureReadyWatchdog(token)
	return true
}

// CaptureEditorReady 由前端在浮层/录制预览挂载完成后调用：原生窗口到这时才显示，
// 避免用户看到空窗/旧内容。重复调用无害（幂等）。
func (a *App) CaptureEditorReady() {
	if captureNative == nil {
		return
	}
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	a.mu.Lock()
	if a.editorWindow == nil || a.editorOverlay || a.editorShown {
		a.mu.Unlock()
		return
	}
	a.editorShown = true
	a.mu.Unlock()

	if captureNative.Show() {
		log.Printf("原生截图窗口已显示")
	} else {
		log.Printf("原生截图窗口显示失败（窗口可能已关闭）")
	}
}

// ResizeCaptureEditorWindow 按逻辑像素调整编辑浮窗大小（前端 grip 调用）。
// 仅在已进入原生浮窗时生效；越界自动夹紧到当前显示器工作区，保持左上角不变。
func (a *App) ResizeCaptureEditorWindow(width, height int) error {
	a.mu.Lock()
	snap := a.editorWindow
	overlay := a.editorOverlay
	a.mu.Unlock()
	if snap == nil || overlay {
		return fmt.Errorf("err.capture.edit_expired|未处于编辑浮窗")
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("err.capture.edit_size_invalid|尺寸非法")
	}
	if captureNative == nil {
		return fmt.Errorf("err.capture.edit_expired|取不到窗口")
	}

	scale := 1.0
	work := capture.Rect{}
	ms, _ := captureSystem().Monitors()
	cur, ok := captureNative.Rect()
	if !ok {
		return fmt.Errorf("err.capture.edit_expired|取不到窗口")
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
	if !captureNative.Resize(target.W, target.H, scale) {
		return fmt.Errorf("err.capture.edit_resize_failed|调整大小失败")
	}
	return nil
}

// exitCaptureEditorWindow 从浮窗收尾（幂等）：仅供非结果去向（取消/关闭/丢弃/退出）使用。
// 原生路径关闭窗口、完全不碰主窗；overlay 回退按快照恢复主窗可见性。
func (a *App) exitCaptureEditorWindow() {
	a.exitCaptureEditorWindowWithVisibility(false)
}

// exitCaptureEditorWindowAfterDeliver 按结果去向收尾：仅 attach（添加到 Agent Hub
// 输入框）把主窗带到前台，让用户看到刚加上的附件；copy/关闭不弹主窗。
func (a *App) exitCaptureEditorWindowAfterDeliver(deliver string) {
	a.exitCaptureEditorWindowWithVisibility(deliver == DeliverAttach)
}

// exitCaptureEditorWindowWithVisibility 从浮窗收尾（幂等）。
//   - 原生路径：记录位置 → 关闭原生窗口；主窗全程未被截图流程改动，只有 forceShow（attach）
//     才把主窗带回前台。copy/关闭保持主窗现状（若为抓取隐藏则继续隐藏）。
//   - overlay 回退：按 forceShow / 快照恢复主窗显隐。
//
// 未进入浮窗时直接返回。
func (a *App) exitCaptureEditorWindowWithVisibility(forceShow bool) {
	a.editorWinMu.Lock()
	defer a.editorWinMu.Unlock()

	a.mu.Lock()
	snap := a.editorWindow
	overlay := a.editorOverlay
	wasShown := a.editorShown
	a.editorShown = false
	ctx := a.ctx
	a.mu.Unlock()
	if snap == nil {
		return
	}
	log.Printf("capture: 关窗收尾开始 forceShow=%v", forceShow)
	// 先摘标记再操作，避免重入时重复恢复。
	a.mu.Lock()
	a.editorWindow = nil
	a.editorOverlay = false
	a.mu.Unlock()

	if overlay {
		// overlay 回退：编辑器渲染在可见主窗里，按快照/forceShow 恢复主窗可见性。
		if ctx != nil {
			if forceShow || !snap.hidden {
				windowShow(ctx)
				a.setWindowHidden(false)
			} else {
				windowHide(ctx)
				a.setWindowHidden(true)
			}
		}
		log.Printf("截图 overlay 已退出：隐藏=%v 强制显示=%v", snap.hidden, forceShow)
		return
	}

	// 原生路径：普通预览窗记录当前位置（按窗口所在显示器分桶）→ 关闭窗口。
	// 全屏截图浮层不记忆位置（每次都覆盖整个虚拟屏）。主窗不受影响。
	// 只有真正显示过的窗口才记录：预热窗在 ready 前还停在屏幕外，把屏外坐标写进
	// 位置记忆会让下一次预览定位到看不见的地方。
	if captureNative != nil {
		if !snap.overlay && wasShown {
			if r, ok := captureNative.Rect(); ok {
				a.recordEditorPlacement(r)
			}
		}
		captureNative.Close()
	}
	if ctx != nil && forceShow {
		// 显示路径按窗口状态分流（对齐 toggleMainWindow / activateFromBubble）：
		// 最小化走 SC_RESTORE 还原（等价任务栏点击，保留最大化状态）；其余只前置。
		// 二者不可连调——SC_RESTORE 对最大化窗口会解除最大化，attach 后窗体尺寸就变小了。
		if windowIsMinimised(ctx) {
			windowUnminimise(ctx)
		} else {
			windowShow(ctx)
		}
		a.setWindowHidden(false)
	}
	log.Printf("原生截图窗口已退出：强制显示主窗=%v", forceShow)
}

// recordEditorPlacement 把当前窗口位置按所在显示器记入位置表并落盘。
func (a *App) recordEditorPlacement(rect editorRect) {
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
