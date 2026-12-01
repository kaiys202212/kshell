//go:build windows

package desktop

import (
	"context"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
)

// restoreSeams 重置并返回清理函数，避免用例间串扰。
func stubEditorSeams(t *testing.T) {
	t.Helper()
	origHwnd := captureWindowHwnd
	origRect := captureWindowRectFn
	origZoom := captureWindowZoomed
	origIconic := captureWindowIconic
	origPos := captureWindowSetPos
	origClearMax := captureWindowClearMaximised
	origTop := captureWindowTopmost
	origLoad := editorPlacementsLoad
	origSave := editorPlacementsSave
	origMonitors := captureSystem
	origMax := windowMaximise
	origMin := windowMinimise
	origUnmin := windowUnminimise
	origUnmax := windowUnmaximise
	origSetMin := windowSetMinSize
	origHide, origShow := windowHide, windowShow
	origMinimised := windowIsMinimised
	origFallback := captureEditorShowFallback
	// 兜底显示定时器默认拉长到 1 小时：用例间会还原窗口接缝，若某个用例 enter 后
	// 未 exit，短定时器会在后续用例里用真实 runtime.WindowShow(无效 ctx) 直接 Fatalf。
	// 需要验证兜底的用例自行改短（见 TestEnterShowsAfterFallbackDelay）。
	captureEditorShowFallback = time.Hour
	// 默认认为窗口未最小化，避免真实 runtime 调 ctx 报错。
	windowIsMinimised = func(context.Context) bool { return false }
	windowUnmaximise = func(context.Context) {}
	t.Cleanup(func() {
		windowIsMinimised = origMinimised
		windowUnmaximise = origUnmax
		captureEditorShowFallback = origFallback
		captureWindowHwnd = origHwnd
		captureWindowRectFn = origRect
		captureWindowZoomed = origZoom
		captureWindowIconic = origIconic
		captureWindowSetPos = origPos
		captureWindowClearMaximised = origClearMax
		captureWindowTopmost = origTop
		editorPlacementsLoad = origLoad
		editorPlacementsSave = origSave
		captureSystem = origMonitors
		windowMaximise = origMax
		windowMinimise = origMin
		windowUnminimise = origUnmin
		windowSetMinSize = origSetMin
		windowHide, windowShow = origHide, origShow
	})
}

func TestCaptureWindowStateReads(t *testing.T) {
	// 必须先构造 App：captureTestApp 会把 captureWindowHwnd 覆盖为返回 0 的桩，
	// 之后再 stubEditorSeams 覆盖为自己的桩才算数。
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x1234)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureWindowZoomed = func(h uintptr) bool { return h == hwnd }
	captureWindowRectFn = func(h uintptr) (capture.Rect, bool) {
		return capture.Rect{X: 10, Y: 20, W: 1280, H: 800}, true
	}
	a.setWindowHidden(true)

	snap := a.captureWindowState()
	if !snap.hidden || !snap.maximised {
		t.Fatalf("snapshot hidden/max 不符: %+v", snap)
	}
	if snap.rect.X != 10 || snap.rect.W != 1280 {
		t.Fatalf("snapshot rect 不符: %+v", snap.rect)
	}
	if snap.minW != 960 || snap.minH != 640 {
		t.Fatalf("snapshot min 不符: %+v", snap)
	}
}

func TestEnterExitRestoresSnapshot(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x2222)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			WorkArea: capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}, Primary: true, Scale: 1,
		}}}
	}
	var applied []editorRect
	var appliedShow []bool
	captureWindowSetPos = func(h uintptr, r editorRect, topmost, show bool) bool {
		applied = append(applied, r)
		appliedShow = append(appliedShow, show)
		return true
	}
	captureWindowClearMaximised = func(uintptr) bool { return true }
	var topmostCalls []bool
	captureWindowTopmost = func(h uintptr, on bool) { topmostCalls = append(topmostCalls, on) }
	var maximised int
	windowMaximise = func(context.Context) { maximised++ }
	windowUnminimise = func(context.Context) {}
	windowMinimise = func(context.Context) {}
	windowSetMinSize = func(context.Context, int, int) {}
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowShow = func(context.Context) {}
	windowHide = func(context.Context) {}

	a.ctx = context.Background()
	snap := captureWindowSnapshot{
		hidden: false, maximised: true,
		rect: capture.Rect{X: 5, Y: 5, W: 1280, H: 800}, minW: 960, minH: 640,
	}
	a.enterCaptureEditorWindow(snap, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	if len(applied) != 1 {
		t.Fatalf("enter 应应用一次几何: %v", applied)
	}
	if applied[0].W != captureEditorMinLogicalW {
		t.Fatalf("小图浮窗应放到最小窗口宽 %d: %+v", captureEditorMinLogicalW, applied[0])
	}
	if a.editorWindow == nil {
		t.Fatal("enter 后应记录快照")
	}

	a.exitCaptureEditorWindow()
	if a.editorWindow != nil {
		t.Fatal("exit 后应清空快照")
	}
	if maximised != 1 {
		t.Fatalf("原最大化应被恢复: maximise 调用 %d 次", maximised)
	}
	if len(topmostCalls) == 0 || topmostCalls[len(topmostCalls)-1] != false {
		t.Fatalf("exit 应关闭置顶: %v", topmostCalls)
	}
}

func TestExitIdempotent(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	called := 0
	captureWindowHwnd = func() uintptr { called++; return 0 }
	// 未进入浮窗：exit 不应触发任何窗口操作。
	a.exitCaptureEditorWindow()
	if called != 0 {
		t.Fatalf("未 enter 时 exit 不应访问窗口: hwnd 调用 %d 次", called)
	}
}

func TestExitPersistsPlacement(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x3333)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			WorkArea: capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}, Primary: true, Scale: 1,
		}}}
	}
	// 当前窗口停在 (200,150)。
	captureWindowRectFn = func(h uintptr) (capture.Rect, bool) {
		return capture.Rect{X: 200, Y: 150, W: 300, H: 200}, true
	}
	var saved map[string]imgPoint
	editorPlacementsSave = func(m map[string]imgPoint) error { saved = m; return nil }
	editorPlacementsLoad = func() map[string]imgPoint { return map[string]imgPoint{} }
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return true }
	captureWindowTopmost = func(uintptr, bool) {}
	windowMaximise = func(context.Context) {}
	windowSetMinSize = func(context.Context, int, int) {}
	windowShow = func(context.Context) {}
	windowHide = func(context.Context) {}

	a.ctx = context.Background()
	a.editorWindow = &captureWindowSnapshot{rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640}
	a.exitCaptureEditorWindow()

	sig := monitorSignature(capture.Rect{X: 0, Y: 0, W: 1920, H: 1080})
	got, ok := saved[sig]
	if !ok {
		t.Fatalf("应记录当前显示器位置, saved=%v", saved)
	}
	if got.X != 200 || got.Y != 150 {
		t.Fatalf("位置偏移不符: %+v", got)
	}
}

func TestExitHidesWhenWasHidden(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x4444)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureWindowRectFn = func(uintptr) (capture.Rect, bool) { return capture.Rect{}, false }
	captureWindowTopmost = func(uintptr, bool) {}
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return true }
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowSetMinSize = func(context.Context, int, int) {}
	windowMaximise = func(context.Context) {}
	var hided, showed int
	windowHide = func(context.Context) { hided++ }
	windowShow = func(context.Context) { showed++ }
	captureSystem = func() capture.Capturer { return fakeCapturer{} }

	a.ctx = context.Background()
	a.editorWindow = &captureWindowSnapshot{hidden: true, rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640}
	a.exitCaptureEditorWindow()
	if hided != 1 || showed != 0 {
		t.Fatalf("原隐藏应在退出后重新隐藏: hide=%d show=%d", hided, showed)
	}
	if !a.windowHidden {
		t.Fatal("windowHidden 标志应被置位")
	}
}

// 任务栏在左/上时 WorkArea 与 Bounds 原点不同：位置记忆必须相对工作区原点存，
// 与 enter 的 work.X+remembered.X 一致，否则每轮循环都会漂移。
func TestExitPersistsPlacementRelativeToWorkArea(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x5555)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			// 左侧任务栏：工作区原点右移 100。
			WorkArea: capture.Rect{X: 100, Y: 0, W: 1820, H: 1080}, Primary: true, Scale: 1,
		}}}
	}
	captureWindowRectFn = func(h uintptr) (capture.Rect, bool) {
		return capture.Rect{X: 300, Y: 200, W: 300, H: 200}, true
	}
	var saved map[string]imgPoint
	editorPlacementsSave = func(m map[string]imgPoint) error { saved = m; return nil }
	editorPlacementsLoad = func() map[string]imgPoint { return map[string]imgPoint{} }
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return true }
	captureWindowTopmost = func(uintptr, bool) {}
	windowMaximise = func(context.Context) {}
	windowSetMinSize = func(context.Context, int, int) {}
	windowShow = func(context.Context) {}
	windowHide = func(context.Context) {}

	a.ctx = context.Background()
	a.editorWindow = &captureWindowSnapshot{rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640}
	a.exitCaptureEditorWindow()

	got := saved[monitorSignature(capture.Rect{X: 0, Y: 0, W: 1920, H: 1080})]
	if got.X != 200 || got.Y != 200 {
		t.Fatalf("偏移应相对工作区原点(100,0)：want {200,200}, got %+v", got)
	}
}

// setupExitVisibilityTest 装配 exit 可见性用例：快照 hidden 表示收尾后是否保持隐藏，
// 统计 windowShow/windowHide 调用次数。
func setupExitVisibilityTest(t *testing.T, hidden bool) (*App, *int, *int) {
	t.Helper()
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x9999)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureWindowRectFn = func(uintptr) (capture.Rect, bool) { return capture.Rect{}, false }
	captureWindowTopmost = func(uintptr, bool) {}
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return true }
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowSetMinSize = func(context.Context, int, int) {}
	windowMaximise = func(context.Context) {}
	var hided, showed int
	windowHide = func(context.Context) { hided++ }
	windowShow = func(context.Context) { showed++ }
	a.ctx = context.Background()
	a.editorWindow = &captureWindowSnapshot{hidden: hidden, rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640}
	return a, &hided, &showed
}

// attach 是唯一会主动把主窗带到前台的去向：即使快照要求保持隐藏也要显示。
func TestExitWithAttachShowsHiddenWindow(t *testing.T) {
	a, hided, showed := setupExitVisibilityTest(t, true)
	a.exitCaptureEditorWindowWithVisibility(true)
	if *showed != 1 || *hided != 0 {
		t.Fatalf("attach 应显示主窗: show=%d hide=%d", *showed, *hided)
	}
	if a.windowHidden {
		t.Fatal("attach 显示后 windowHidden 应为 false")
	}
}

// copy/关闭等去向按快照恢复：为抓取隐藏过的主窗不得被弹回前台。
func TestExitWithCopyKeepsHiddenWindow(t *testing.T) {
	a, hided, showed := setupExitVisibilityTest(t, true)
	a.exitCaptureEditorWindowWithVisibility(false)
	if *hided != 1 || *showed != 0 {
		t.Fatalf("copy 应保持隐藏: hide=%d show=%d", *hided, *showed)
	}
	if !a.windowHidden {
		t.Fatal("copy 收尾后 windowHidden 应为 true")
	}
}

// 浮窗几何应用失败会回退全屏 overlay：编辑器最终渲染在可见的主窗里。即使配置了
// hide_window（快照 hidden=true），收尾也不得再把用户正在看的主窗藏进托盘。
func TestEnterFallbackKeepsWindowVisibleOnExit(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x7777)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			WorkArea: capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}, Primary: true, Scale: 1,
		}}}
	}
	// 几何应用失败：触发 fallbackFullscreen。
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return false }
	captureWindowClearMaximised = func(uintptr) bool { return true }
	captureWindowTopmost = func(uintptr, bool) {}
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowSetMinSize = func(context.Context, int, int) {}
	windowMaximise = func(context.Context) {}
	windowUnminimise = func(context.Context) {}
	var hided, showed int
	windowHide = func(context.Context) { hided++ }
	windowShow = func(context.Context) { showed++ }
	a.ctx = context.Background()
	a.setWindowHidden(true)

	ok := a.enterCaptureEditorWindow(captureWindowSnapshot{
		hidden: true, rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640,
	}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	if ok {
		t.Fatal("几何应用失败应回退全屏 overlay")
	}
	if showed != 1 || a.windowHidden {
		t.Fatalf("overlay 回退应立刻显示主窗: show=%d hidden=%v", showed, a.windowHidden)
	}

	hided, showed = 0, 0
	a.exitCaptureEditorWindow()
	if showed != 1 || hided != 0 {
		t.Fatalf("overlay 回退收尾不得再隐藏主窗: show=%d hide=%d", showed, hided)
	}
	if a.windowHidden {
		t.Fatal("overlay 回退收尾后 windowHidden 应为 false")
	}
}

// setupEditorShowTest 是「进入浮窗仍保持隐藏，等前端就绪再显示」用例的公共夹具。
func setupEditorShowTest(t *testing.T) (*App, *int, *int, *[]bool) {
	t.Helper()
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x8888)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			WorkArea: capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}, Primary: true, Scale: 1,
		}}}
	}
	shows := new([]bool) // 每次 setpos 的 show 参数
	captureWindowSetPos = func(h uintptr, r editorRect, topmost, show bool) bool {
		*shows = append(*shows, show)
		return true
	}
	captureWindowClearMaximised = func(uintptr) bool { return true }
	captureWindowTopmost = func(uintptr, bool) {}
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowSetMinSize = func(context.Context, int, int) {}
	windowMaximise = func(context.Context) {}
	windowUnminimise = func(context.Context) {}
	var hided, showed int
	windowHide = func(context.Context) { hided++ }
	windowShow = func(context.Context) { showed++ }
	a.ctx = context.Background()
	return a, &hided, &showed, shows
}

// 进入浮窗后必须保持隐藏：前端把编辑器/预览挂载完成（CaptureEditorReady）后才显示，
// 否则用户会先看到主界面在最大化几何上闪一下再被压成小窗。重复 ready 幂等。
func TestEnterKeepsHiddenUntilReady(t *testing.T) {
	a, _, showed, shows := setupEditorShowTest(t)
	a.setWindowHidden(true)
	snap := captureWindowSnapshot{
		hidden: true, maximised: true,
		rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640,
	}

	a.enterCaptureEditorWindow(snap, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})

	if *showed != 0 {
		t.Fatalf("enter 后前端未就绪不得显示主窗: show=%d", *showed)
	}
	if len(*shows) != 1 || (*shows)[0] {
		t.Fatalf("enter 定位必须 show=false: %v", *shows)
	}
	if !a.windowHidden {
		t.Fatal("enter 后 windowHidden 应保持 true")
	}
	a.mu.Lock()
	pending := a.editorShowPending
	a.mu.Unlock()
	if !pending {
		t.Fatal("enter 后应处于待显示状态")
	}

	a.CaptureEditorReady()
	if *showed != 1 {
		t.Fatalf("ready 后应显示一次: show=%d", *showed)
	}
	if a.windowHidden {
		t.Fatal("显示后 windowHidden 应为 false")
	}
	a.CaptureEditorReady()
	if *showed != 1 {
		t.Fatalf("重复 ready 不得重复显示: show=%d", *showed)
	}
}

// 兜底：前端卡死/异常时，到点自动显示，窗口不会永远不出现。
func TestEnterShowsAfterFallbackDelay(t *testing.T) {
	a, _, showed, _ := setupEditorShowTest(t)
	captureEditorShowFallback = 20 * time.Millisecond
	a.setWindowHidden(true)
	a.enterCaptureEditorWindow(captureWindowSnapshot{
		hidden: true, rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640,
	}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})

	deadline := time.Now().Add(2 * time.Second)
	for *showed == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if *showed != 1 {
		t.Fatalf("兜底定时器应显示主窗: show=%d", *showed)
	}
	a.exitCaptureEditorWindow()
}

// 取消/提交离开浮窗时必须取消待显示：否则前端晚到的 ready 或兜底定时器
// 会在主窗已恢复后再次 windowShow（打断后续流程）。
func TestExitCancelsPendingShow(t *testing.T) {
	a, _, showed, _ := setupEditorShowTest(t)
	a.setWindowHidden(true)
	a.enterCaptureEditorWindow(captureWindowSnapshot{
		hidden: true, rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640,
	}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})

	a.exitCaptureEditorWindow()
	a.CaptureEditorReady()
	if *showed != 0 {
		t.Fatalf("exit 后 ready 不得再显示: show=%d", *showed)
	}
	a.mu.Lock()
	pending := a.editorShowPending
	a.mu.Unlock()
	if pending {
		t.Fatal("exit 后不应残留待显示状态")
	}
}
