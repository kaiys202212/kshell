package desktop

import (
	"context"
	"math"
	"testing"

	"github.com/yangk/kshell/internal/capture"
)

// 工作区（排除任务栏）与显示器几何：物理像素，可负坐标。
func work1920x1040() capture.Rect { return capture.Rect{X: 0, Y: 0, W: 1920, H: 1040} }

// 小图不再开「图片大小」的窄窗；窗口放到最小 760×480 并在工作区居中（决议 B）。
func TestComputeEditorWindowRectFitsSmallImage(t *testing.T) {
	r := computeEditorWindowRect(300, 200, work1920x1040(), nil, 0, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.W != captureEditorMinLogicalW || r.H != captureEditorMinLogicalH {
		t.Fatalf("小图应开最小窗口: got %dx%d", r.W, r.H)
	}
	// 无记忆 → 居中。
	wantX := (1920 - r.W) / 2
	wantY := (1040 - r.H) / 2
	if r.X != wantX || r.Y != wantY {
		t.Fatalf("居中失败: got (%d,%d) want (%d,%d)", r.X, r.Y, wantX, wantY)
	}
}

func TestComputeEditorWindowRectScalesLargeImage(t *testing.T) {
	const chromeH = 96
	work := work1920x1040()
	r := computeEditorWindowRect(3840, 2160, work, nil, chromeH, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.W > work.W || r.H > work.H {
		t.Fatalf("浮窗不得超出工作区: got %dx%d work %dx%d", r.W, r.H, work.W, work.H)
	}
	// 等比：宽高比接近原图（窗口高含 chrome，减去后再比）。
	contentH := r.H - chromeH
	if contentH <= 0 {
		t.Fatalf("内容高应 > 0: %d", r.H)
	}
	gotRatio := float64(r.W) / float64(contentH)
	wantRatio := 3840.0 / 2160.0
	if math.Abs(gotRatio-wantRatio) > 0.02 {
		t.Fatalf("宽高比偏差过大: got %.3f want %.3f", gotRatio, wantRatio)
	}
}

func TestComputeEditorWindowRectUsesRememberedOffset(t *testing.T) {
	work := work1920x1040()
	r := computeEditorWindowRect(300, 200, work, &imgPoint{X: 120, Y: 80}, 0, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.X != work.X+120 || r.Y != work.Y+80 {
		t.Fatalf("应使用记忆偏移: got (%d,%d) want (%d,%d)", r.X, r.Y, work.X+120, work.Y+80)
	}
}

func TestComputeEditorWindowRectClampsOverflow(t *testing.T) {
	work := work1920x1040()
	r := computeEditorWindowRect(300, 200, work, &imgPoint{X: 99999, Y: 99999}, 0, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.X+r.W > work.Right() || r.Y+r.H > work.Bottom() {
		t.Fatalf("记忆越界应夹紧: got rect=%+v work=%+v", r, work)
	}
	if r.X < work.X || r.Y < work.Y {
		t.Fatalf("不得跑到工作区左侧/上方: %+v", r)
	}
}

func TestMonitorSignatureStable(t *testing.T) {
	a := capture.Rect{X: 0, Y: 0, W: 1920, H: 1080}
	b := capture.Rect{X: 0, Y: 0, W: 1920, H: 1080}
	c := capture.Rect{X: -2560, Y: 0, W: 2560, H: 1440}
	if monitorSignature(a) != monitorSignature(b) {
		t.Fatal("同几何签名应一致")
	}
	if monitorSignature(a) == monitorSignature(c) {
		t.Fatal("不同几何签名应不同")
	}
}

// 小图不再开「图片大小」的窄窗，而是放宽到最小窗口 760×480（逻辑像素），
// 图片在 stage 内 1:1 居中；窗口居中于工作区。
func TestComputeEditorWindowRectHonoursMinSize(t *testing.T) {
	const chromeH = 84
	work := work1920x1040()
	r := computeEditorWindowRect(300, 200, work, nil, chromeH, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.W != captureEditorMinLogicalW || r.H != captureEditorMinLogicalH {
		t.Fatalf("小图应开最小窗口 %dx%d，got %dx%d",
			captureEditorMinLogicalW, captureEditorMinLogicalH, r.W, r.H)
	}
	wantX := work.X + (work.W-r.W)/2
	wantY := work.Y + (work.H-r.H)/2
	if r.X != wantX || r.Y != wantY {
		t.Fatalf("应居中: got (%d,%d) want (%d,%d)", r.X, r.Y, wantX, wantY)
	}
}

// 大图超过工作区时仍等比缩小并保留 chrome；此时宽高不再受最小窗口约束。
func TestComputeEditorWindowRectShrinksLargeImage(t *testing.T) {
	const chromeH = 84
	work := work1920x1040()
	r := computeEditorWindowRect(3840, 2160, work, nil, chromeH, captureEditorMinLogicalW, captureEditorMinLogicalH)
	if r.W > work.W || r.H > work.H {
		t.Fatalf("不得超出工作区: %dx%d work %dx%d", r.W, r.H, work.W, work.H)
	}
	if r.W == captureEditorMinLogicalW && r.H == captureEditorMinLogicalH {
		t.Fatal("大图不应退化为最小窗口，应等比缩小适配")
	}
	contentH := r.H - chromeH
	if contentH <= 0 {
		t.Fatalf("内容高应 > 0: %d", r.H)
	}
	gotRatio := float64(r.W) / float64(contentH)
	wantRatio := 3840.0 / 2160.0
	if math.Abs(gotRatio-wantRatio) > 0.02 {
		t.Fatalf("宽高比偏差过大: got %.3f want %.3f", gotRatio, wantRatio)
	}
}

// 小图开窗的最小尺寸必须按显示器 Scale 换算为物理像素（否则高 DPI 下窗口过窄、工具条被裁）。
func TestComputeEditorWindowRectScalesMinByDPI(t *testing.T) {
	const scale = 1.5
	work := capture.Rect{X: 0, Y: 0, W: 3840, H: 2160}
	chromeH := int(float64(captureEditorChromeLogical) * scale)
	minW := int(float64(captureEditorMinLogicalW) * scale)
	minH := int(float64(captureEditorMinLogicalH) * scale)
	r := computeEditorWindowRect(300, 200, work, nil, chromeH, minW, minH)
	if r.W != minW || r.H != minH {
		t.Fatalf("150%% 缩放下小图应开到 %dx%d 物理像素，got %dx%d", minW, minH, r.W, r.H)
	}
}

// clampEditorResize：保持左上角、不低于最小、不超出工作区。
func TestClampEditorResize(t *testing.T) {
	cur := editorRect{X: 100, Y: 80, W: 760, H: 480}
	work := capture.Rect{X: 0, Y: 0, W: 1920, H: 1040}
	const minW, minH = 760, 480

	// 低于最小值 → 抬到最小。
	if got := clampEditorResize(cur, 200, 100, work, minW, minH); got.W != minW || got.H != minH {
		t.Fatalf("应抬到最小尺寸: %+v", got)
	}
	// 左上角不变。
	got := clampEditorResize(cur, 1000, 700, work, minW, minH)
	if got.X != 100 || got.Y != 80 {
		t.Fatalf("应保持左上角: %+v", got)
	}
	if got.W != 1000 || got.H != 700 {
		t.Fatalf("正常区间应采纳目标尺寸: %+v", got)
	}
	// 超过工作区右下边界 → 只收缩，不移动。
	got = clampEditorResize(cur, 5000, 5000, work, minW, minH)
	if got.X != 100 || got.Y != 80 {
		t.Fatalf("夹紧不得改位置: %+v", got)
	}
	if got.X+got.W > work.Right() || got.Y+got.H > work.Bottom() {
		t.Fatalf("夹紧后不得越界: %+v work=%+v", got, work)
	}
}

// ResizeCaptureEditorWindow：逻辑像素 × scale → 物理，再夹紧并应用。
func TestResizeCaptureEditorWindowScalesLogical(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	const hwnd = uintptr(0x7777)
	captureWindowHwnd = func() uintptr { return hwnd }
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: []capture.Monitor{{
			ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 2560, H: 1440},
			WorkArea: capture.Rect{X: 0, Y: 0, W: 2560, H: 1400}, Primary: true, Scale: 2,
		}}}
	}
	var applied []editorRect
	captureWindowSetPos = func(h uintptr, r editorRect, topmost, show bool) bool {
		applied = append(applied, r)
		return true
	}
	captureWindowRectFn = func(uintptr) (capture.Rect, bool) {
		return capture.Rect{X: 40, Y: 60, W: 1520, H: 960}, true
	}
	var maximised int
	windowMaximise = func(context.Context) { maximised++ }
	windowUnminimise = func(context.Context) {}
	windowMinimise = func(context.Context) {}
	windowSetMinSize = func(context.Context, int, int) {}
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	windowShow = func(context.Context) {}
	windowHide = func(context.Context) {}
	_ = maximised

	a.ctx = context.Background()
	a.enterCaptureEditorWindow(captureWindowSnapshot{rect: capture.Rect{X: 0, Y: 0, W: 1280, H: 800}, minW: 960, minH: 640}, 300, 200, capture.Rect{X: 0, Y: 0, W: 100, H: 100})
	applied = nil // 只看 resize 那次

	// 目标 900×600 逻辑 ×scale2 = 1800×1200 物理。
	if err := a.ResizeCaptureEditorWindow(900, 600); err != nil {
		t.Fatalf("ResizeCaptureEditorWindow: %v", err)
	}
	if len(applied) != 1 {
		t.Fatalf("应应用一次几何: %v", applied)
	}
	if applied[0].W != 1800 || applied[0].H != 1200 {
		t.Fatalf("逻辑应 ×scale=2: got %dx%d", applied[0].W, applied[0].H)
	}
	if applied[0].X != 40 || applied[0].Y != 60 {
		t.Fatalf("应保持左上角: %+v", applied[0])
	}
}

// 未进入浮窗时 resize 返回 edit_expired。
func TestResizeCaptureEditorWindowWithoutWindow(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	a.editorWindow = nil
	if err := a.ResizeCaptureEditorWindow(900, 600); err == nil {
		t.Fatal("未进入浮窗应返回错误")
	}
}
