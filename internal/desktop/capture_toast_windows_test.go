//go:build windows

package desktop

import (
	"encoding/base64"
	"image"
	"testing"
)

// toast 是交付完成后的旁路：它 panic 不能把已经落盘/复制成功的提交变成失败，
// 更不能把进程带走（历史上三次无日志退出都停在「截图完成」之后）。
func TestCommitScreenshotOverlaySurvivesToastPanic(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	silenceLog(t)
	orig := captureToast
	captureToast = func(string, string) error { panic("toast boom") }
	t.Cleanup(func() { captureToast = orig })

	a, _, _ := captureTestApp(t, t.TempDir())
	snapshot := mustPNG(t, 100, 80)
	seq := a.beginScreenshotOverlay(snapshot, 100, 80)
	cropped := mustPNG(t, 40, 30)
	res, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(cropped), DeliverCopy)
	if err != nil {
		t.Fatalf("toast panic 不应让提交失败: %v", err)
	}
	if res.Path == "" || !res.Copied {
		t.Fatalf("res=%+v", res)
	}
}

func TestShowCaptureSavedToastCallsToastOnce(t *testing.T) {
	orig := captureToast
	t.Cleanup(func() { captureToast = orig })
	calls := 0
	captureToast = func(string, string) error { calls++; return nil }

	showCaptureSavedToast(CaptureResult{Copied: true})

	if calls != 1 {
		t.Fatalf("calls=%d want 1", calls)
	}
}
