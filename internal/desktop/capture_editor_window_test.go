package desktop

import (
	"math"
	"testing"

	"github.com/yangk/kshell/internal/capture"
)

// 工作区（排除任务栏）与显示器几何：物理像素，可负坐标。
func work1920x1040() capture.Rect { return capture.Rect{X: 0, Y: 0, W: 1920, H: 1040} }

func TestComputeEditorWindowRectFitsSmallImage(t *testing.T) {
	r := computeEditorWindowRect(300, 200, work1920x1040(), nil, 0)
	if r.W != 300 || r.H != 200 {
		t.Fatalf("小图应 1:1: got %dx%d", r.W, r.H)
	}
	// 无记忆 → 居中。
	wantX := (1920 - 300) / 2
	wantY := (1040 - 200) / 2
	if r.X != wantX || r.Y != wantY {
		t.Fatalf("居中失败: got (%d,%d) want (%d,%d)", r.X, r.Y, wantX, wantY)
	}
}

func TestComputeEditorWindowRectScalesLargeImage(t *testing.T) {
	const chromeH = 96
	work := work1920x1040()
	r := computeEditorWindowRect(3840, 2160, work, nil, chromeH)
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
	r := computeEditorWindowRect(300, 200, work, &imgPoint{X: 120, Y: 80}, 0)
	if r.X != work.X+120 || r.Y != work.Y+80 {
		t.Fatalf("应使用记忆偏移: got (%d,%d) want (%d,%d)", r.X, r.Y, work.X+120, work.Y+80)
	}
}

func TestComputeEditorWindowRectClampsOverflow(t *testing.T) {
	work := work1920x1040()
	r := computeEditorWindowRect(300, 200, work, &imgPoint{X: 99999, Y: 99999}, 0)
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
