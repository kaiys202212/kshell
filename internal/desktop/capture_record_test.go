//go:build windows

package desktop

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// fakeStopBar 记录关闭次数，避免真实创建置顶窗口。
type fakeStopBar struct {
	rect   capture.Rect
	closed int
}

func (f *fakeStopBar) Rect() capture.Rect { return f.rect }
func (f *fakeStopBar) Close()             { f.closed++ }

func waitState(t *testing.T, a *App, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if a.currentCaptureState() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待状态 %s 超时（当前 %s）", want, a.currentCaptureState())
}

func stubRecordDeps(t *testing.T, frameErr error, selectOK bool, bar *fakeStopBar) *ClipboardBundle {
	t.Helper()
	var bundle ClipboardBundle
	origSel, origBar, origClip, origToast := captureSelectRegion, newStopBar, clipboardWrite, captureToast
	origSys := captureSystem

	region := capture.Rect{X: 0, Y: 0, W: 32, H: 24}
	captureSelectRegion = func(initial capture.Rect, hint string) (capture.Rect, bool, error) {
		return region, selectOK, nil
	}
	newStopBar = func(opts capture.StopBarOptions) (capture.StopBar, error) {
		bar.rect = opts.Rect
		return bar, nil
	}
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5), captureErr: frameErr}
	}
	clipboardWrite = func(b ClipboardBundle) error {
		bundle = b
		return nil
	}
	captureToast = func(string, string) error { return nil }
	t.Cleanup(func() {
		captureSelectRegion, newStopBar, clipboardWrite, captureToast = origSel, origBar, origClip, origToast
		captureSystem = origSys
	})
	return &bundle
}

func recordTestApp(t *testing.T, dir string) *App {
	t.Helper()
	a := NewAppWith(Options{
		Config: config.Config{Capture: config.CaptureConfig{
			Enabled:         true,
			IncludeCursor:   true,
			HideWindow:      false,
			SaveScreenshots: true,
			GIF:             config.GifConfig{FPS: 20, MaxSeconds: 5, MaxWidth: 64, Colors: 16, Loop: true},
		}.MarkAllSet().Resolved()},
		Layout: config.Layout{
			Config:   filepath.Join(dir, "config.yaml"),
			Root:     dir,
			Cache:    filepath.Join(dir, "cache"),
			Captures: dir,
		},
		Emit: func(string, ...any) {},
	})
	a.ctx = nil // hide_window 走 no-op
	return a
}

func TestGifRecordingStartStop(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	bundle := stubRecordDeps(t, nil, true, bar)
	a := recordTestApp(t, dir)

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatalf("CaptureGifRegion: %v", err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)

	// 至少等一帧。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.captureMu.Lock()
		rec := a.gif
		frames := 0
		if rec != nil {
			frames = rec.frames
		}
		a.captureMu.Unlock()
		if frames > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := a.StopGifRecording(); err != nil {
		t.Fatalf("StopGifRecording: %v", err)
	}
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	files, _ := os.ReadDir(dir)
	var gifPath string
	for _, f := range files {
		switch {
		case strings.HasSuffix(f.Name(), ".part"):
			t.Fatalf("残留 .part: %s", f.Name())
		case strings.HasSuffix(f.Name(), ".gif"):
			gifPath = filepath.Join(dir, f.Name())
		}
	}
	if gifPath == "" {
		t.Fatalf("未生成 GIF 文件: %v", files)
	}
	if fi, err := os.Stat(gifPath); err != nil || fi.Size() == 0 {
		t.Fatalf("GIF 文件为空: %v", err)
	}
	if len(bundle.Files) != 1 || bundle.Files[0] != gifPath {
		t.Fatalf("剪贴板文件列表 = %v want %s", bundle.Files, gifPath)
	}
	if len(bundle.PNG) == 0 || len(bundle.DIB) == 0 {
		t.Fatal("剪贴板应带头帧 PNG/DIB")
	}
	if bar.closed == 0 {
		t.Fatal("停止条未关闭")
	}
}

func TestGifRecordingCancelSelection(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	bundle := stubRecordDeps(t, nil, false, bar)
	a := recordTestApp(t, dir)

	// 取消需要真实覆盖层消息；这里直接让 SelectRegion 返回 ok=false。
	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 2*time.Second)
	if len(bundle.Files) != 0 {
		t.Fatal("取消不应产生剪贴板内容")
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".gif") || strings.HasSuffix(f.Name(), ".part") {
			t.Fatalf("取消不应生成文件: %s", f.Name())
		}
	}
}

func TestGifRecordingAbortsOnRepeatedCaptureErrors(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, errors.New("capture failed"), true, bar)
	a := recordTestApp(t, dir)

	var gotErr bool
	a.opts.Emit = func(name string, data ...any) {
		if name == "capture:error" {
			gotErr = true
		}
	}
	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 3*time.Second)
	if !gotErr {
		t.Fatal("应推送 capture:error")
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") || strings.HasSuffix(f.Name(), ".gif") {
			t.Fatalf("失败不应留下文件: %s", f.Name())
		}
	}
}

func TestGifRecordingAutoStopsAtLimit(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, nil, true, bar)
	a := recordTestApp(t, dir)
	// 1 秒上限 + 20fps。
	a.opts.Config.Capture.GIF.MaxSeconds = 1

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 4*time.Second)
	files, _ := os.ReadDir(dir)
	found := false
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".gif") {
			found = true
		}
	}
	if !found {
		t.Fatal("超时自动停止后应生成 GIF")
	}
}

func TestAbortCaptureOnShutdownDeletesPart(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, nil, true, bar)
	a := recordTestApp(t, dir)

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	a.abortCaptureOnShutdown()
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") || strings.HasSuffix(f.Name(), ".gif") {
			t.Fatalf("退出中止不应留下文件: %s", f.Name())
		}
	}
}

func TestStopGifRecordingRejectsWhenIdle(t *testing.T) {
	a := recordTestApp(t, t.TempDir())
	if err := a.StopGifRecording(); !errors.Is(err, errCaptureNotRecording) {
		t.Fatalf("err = %v", err)
	}
}
