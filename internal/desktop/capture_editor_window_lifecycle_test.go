//go:build windows

package desktop

import (
	"context"
	"testing"

	"github.com/yangk/kshell/internal/capture"
)

// fakeCaptureOpener 是 captureOpener 的测试替身：记录 Show/Resize/Close 次数与几何，
// 并持有 Rect。打开/显示均成功（失败回退另有专门用例）。
type fakeCaptureOpener struct {
	opened     int
	showed     int
	resized    []editorRect
	closed     int
	rect       editorRect
	openOK     bool
	showOK     bool
	dispatched []string
}

func (f *fakeCaptureOpener) Open(_ *App, spec captureStageSpec) bool {
	f.opened++
	f.rect = spec.Rect
	return f.openOK
}
func (f *fakeCaptureOpener) Show() bool { f.showed++; return f.showOK }
func (f *fakeCaptureOpener) Resize(w, h int, _ float64) bool {
	f.resized = append(f.resized, editorRect{W: w, H: h})
	return true
}
func (f *fakeCaptureOpener) Rect() (editorRect, bool) { return f.rect, true }
func (f *fakeCaptureOpener) Close()                   { f.closed++ }
func (f *fakeCaptureOpener) Dispatch(name string, _ any) bool {
	f.dispatched = append(f.dispatched, name)
	return true
}

// stubEditorSeams 备份/还原浮窗相关的平台接缝与主窗可见性接缝，避免用例间串扰。
// 默认把 captureNative 换成成功打开的假实现；按需的用例可再覆盖。
func stubEditorSeams(t *testing.T) *fakeCaptureOpener {
	t.Helper()
	origLoad := editorPlacementsLoad
	origSave := editorPlacementsSave
	origMonitors := captureSystem
	origHide, origShow := windowHide, windowShow
	origUnmin := windowUnminimise
	origMin := windowIsMinimised
	fake := &fakeCaptureOpener{openOK: true, showOK: true}
	origOpener := captureNative
	captureNative = fake
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	// 显示路径按「是否最小化」分流（SC_RESTORE 会解除最大化），默认非最小化；
	// 用例若要验证最小化分支自行覆盖本桩。真实 runtime.WindowIsMinimised 在测试
	// ctx（context.Background）下会 panic，必须打桩。
	windowIsMinimised = func(context.Context) bool { return false }
	t.Cleanup(func() {
		captureNative = origOpener
		editorPlacementsLoad = origLoad
		editorPlacementsSave = origSave
		captureSystem = origMonitors
		windowHide, windowShow = origHide, origShow
		windowUnminimise = origUnmin
		windowIsMinimised = origMin
	})
	return fake
}

func singleMonitor() capture.Capturer {
	return fakeCapturer{monitors: []capture.Monitor{{
		ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
		WorkArea: capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}, Primary: true, Scale: 1,
	}}}
}

// 原生窗激活时打开型事件只发原生窗（避免主窗重复挂载浮层），其余事件仍走主窗
// （hub 附件 chip 依赖主窗收 capture:done）。
func TestEmitRoutesOpenEventsToNativeOnly(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var mainEvents []string
	a.opts.Emit = func(name string, _ ...any) { mainEvents = append(mainEvents, name) }

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	a.Emit("capture:overlay", map[string]any{"Seq": 1})
	a.Emit("capture:done", CaptureResult{Path: "x.png"})
	a.Emit("capture:status", nil)

	// 打开型事件只到原生窗，不到主窗。
	if len(mainEvents) != 2 || mainEvents[0] != "capture:done" || mainEvents[1] != "capture:status" {
		t.Fatalf("主窗应只收 done/status，实际 %v", mainEvents)
	}
	found := false
	for _, n := range fake.dispatched {
		if n == "capture:overlay" {
			found = true
		}
	}
	if !found {
		t.Fatalf("capture:overlay 应派发到原生窗，实际 %v", fake.dispatched)
	}
}

// 进入原生浮窗：不触碰主窗、不显示、记录快照，窗口几何按 computeEditorWindowRect 计算。
func TestEnterOpensNativeWindowHidden(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var shown int
	windowShow = func(context.Context) { shown++ }
	a.setWindowHidden(true)

	ok := a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	if !ok {
		t.Fatal("原生窗口应打开成功")
	}
	if fake.opened != 1 {
		t.Fatalf("应打开一次原生窗口: %d", fake.opened)
	}
	// 小图开最小窗 760×480。
	if fake.rect.W != captureEditorMinLogicalW || fake.rect.H != captureEditorMinLogicalH {
		t.Fatalf("小图应开最小窗口: %+v", fake.rect)
	}
	if shown != 0 {
		t.Fatalf("进入时不得显示主窗: show=%d", shown)
	}
	a.mu.Lock()
	pending := a.editorWindow != nil && !a.editorOverlay && !a.editorShown
	a.mu.Unlock()
	if !pending {
		t.Fatal("enter 后应处于待显示状态（原生窗隐藏）")
	}
}

// 前端就绪后显示原生窗；重复 ready 幂等。
func TestCaptureReadyShowsNativeWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	if fake.showed != 0 {
		t.Fatalf("enter 后未 ready 不得显示: %d", fake.showed)
	}
	a.CaptureEditorReady()
	if fake.showed != 1 {
		t.Fatalf("ready 应显示一次: %d", fake.showed)
	}
	a.CaptureEditorReady()
	if fake.showed != 1 {
		t.Fatalf("重复 ready 不得重复显示: %d", fake.showed)
	}
}

// 退出：关闭原生窗；copy（非 attach）不触碰主窗；attach 才显示主窗。
func TestExitClosesNativeWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var shown int
	windowShow = func(context.Context) { shown++ }
	a.setWindowHidden(true)

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	a.exitCaptureEditorWindow()
	if fake.closed != 1 {
		t.Fatalf("exit 应关闭原生窗: %d", fake.closed)
	}
	if shown != 0 {
		t.Fatalf("copy/取消不得把主窗拉出: show=%d", shown)
	}
	a.mu.Lock()
	snap := a.editorWindow
	a.mu.Unlock()
	if snap != nil {
		t.Fatal("exit 后应清空快照")
	}
}

func TestExitAttachShowsMainWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	a.ctx = context.Background()
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var shown int
	windowShow = func(context.Context) { shown++ }
	windowUnminimise = func(context.Context) {}
	origMin := windowIsMinimised
	windowIsMinimised = func(context.Context) bool { return false }
	t.Cleanup(func() { windowIsMinimised = origMin })
	a.setWindowHidden(true)

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	a.exitCaptureEditorWindowAfterDeliver(DeliverAttach)
	if fake.closed != 1 {
		t.Fatalf("attach 也应关闭原生窗: %d", fake.closed)
	}
	if shown != 1 {
		t.Fatalf("attach 应把主窗带回前台: show=%d", shown)
	}
	if a.windowHidden {
		t.Fatal("attach 显示后 windowHidden 应为 false")
	}
}

// attach 收尾必须保持主窗原尺寸/最大化状态：windowUnminimise 走 SC_RESTORE，
// 对最大化窗口会解除最大化（对齐 toggleMainWindow / activateFromBubble 的分流）。
// 未最小化时只 windowShow 前置，不得连调 unminimise。
func TestExitAttachDoesNotUnminimiseMaximisedWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	a.ctx = context.Background()
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var shown, unmin int
	windowShow = func(context.Context) { shown++ }
	windowUnminimise = func(context.Context) { unmin++ }
	origMin := windowIsMinimised
	windowIsMinimised = func(context.Context) bool { return false } // 最大化：非最小化
	t.Cleanup(func() { windowIsMinimised = origMin })

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	a.exitCaptureEditorWindowAfterDeliver(DeliverAttach)
	if unmin != 0 {
		t.Fatalf("主窗未最小化时不得 SC_RESTORE（会解除最大化）: unminimise=%d", unmin)
	}
	if shown != 1 {
		t.Fatalf("attach 应前置主窗: show=%d", shown)
	}
	if fake.closed != 1 {
		t.Fatalf("attach 应关闭原生窗: %d", fake.closed)
	}
}

// 主窗确实最小化时 attach 需要 SC_RESTORE 还原（等价任务栏点击，保留最大化状态）。
func TestExitAttachRestoresMinimisedWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	a.ctx = context.Background()
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	var shown, unmin int
	windowShow = func(context.Context) { shown++ }
	windowUnminimise = func(context.Context) { unmin++ }
	origMin := windowIsMinimised
	windowIsMinimised = func(context.Context) bool { return true }
	t.Cleanup(func() { windowIsMinimised = origMin })

	a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	a.exitCaptureEditorWindowAfterDeliver(DeliverAttach)
	if unmin != 1 {
		t.Fatalf("主窗最小化时应 SC_RESTORE 还原: unminimise=%d", unmin)
	}
	if shown != 0 {
		t.Fatalf("最小化路径不应再连调 windowShow: show=%d", shown)
	}
	if fake.closed != 1 {
		t.Fatalf("attach 应关闭原生窗: %d", fake.closed)
	}
}

// 未进入浮窗时 exit 幂等：不触碰窗口。
func TestExitIdempotent(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	a.exitCaptureEditorWindow()
	if fake.closed != 0 {
		t.Fatalf("未 enter 时 exit 不应关闭窗口: %d", fake.closed)
	}
}

// 退出时记录当前窗口位置（按显示器分桶，相对工作区原点）。
func TestExitPersistsPlacement(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			WorkArea: capture.Rect{X: 100, Y: 0, W: 1820, H: 1080}, Primary: true, Scale: 1,
		}}}
	}
	fake.rect = editorRect{X: 300, Y: 200, W: 300, H: 200}
	var saved map[string]imgPoint
	editorPlacementsSave = func(m map[string]imgPoint) error { saved = m; return nil }
	editorPlacementsLoad = func() map[string]imgPoint { return map[string]imgPoint{} }

	a.editorWindow = &captureWindowSnapshot{}
	// 真实流程里只有 ready 后窗口才会显示；位置记忆只对显示过的窗口生效。
	a.editorShown = true
	a.exitCaptureEditorWindow()

	got := saved[monitorSignature(capture.Rect{X: 0, Y: 0, W: 1920, H: 1080})]
	if got.X != 200 || got.Y != 200 {
		t.Fatalf("偏移应相对工作区原点(100,0)：want {200,200}, got %+v", got)
	}
}

// 原生窗口打开失败（非 Windows / WebView2 创建失败）：回退 overlay，主窗立刻恢复可见。
func TestEnterFallsBackToOverlay(t *testing.T) {
	a, _, _ := editTestApp(t)
	a.ctx = context.Background()
	fake := stubEditorSeams(t)
	fake.openOK = false
	captureSystem = singleMonitor
	var shown int
	windowShow = func(context.Context) { shown++ }
	windowUnminimise = func(context.Context) {}
	origMin := windowIsMinimised
	windowIsMinimised = func(context.Context) bool { return false }
	t.Cleanup(func() { windowIsMinimised = origMin })
	a.setWindowHidden(true)

	ok := a.enterCaptureEditorWindow(captureWindowSnapshot{}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	if ok {
		t.Fatal("原生窗口打开失败应回退 overlay")
	}
	if shown != 1 || a.windowHidden {
		t.Fatalf("overlay 回退应立刻显示主窗: show=%d hidden=%v", shown, a.windowHidden)
	}
	a.mu.Lock()
	overlay := a.editorOverlay
	a.mu.Unlock()
	if !overlay {
		t.Fatal("应记录 overlay 回退标记")
	}
}
