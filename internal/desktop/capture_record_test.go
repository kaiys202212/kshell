//go:build windows

package desktop

import (
	"context"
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

// fakeRegionBorder 记录构造参数与关闭次数，避免真实创建置顶窗口。
type fakeRegionBorder struct {
	region    capture.Rect
	thickness int
	closed    int
}

func (f *fakeRegionBorder) Close() { f.closed++ }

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

func stubRecordDeps(t *testing.T, frameErr error, selectOK bool, bar *fakeStopBar, border *fakeRegionBorder) *ClipboardBundle {
	t.Helper()
	var bundle ClipboardBundle
	origSel, origBar, origBorder, origClip, origToast := captureSelectRegion, newStopBar, newRegionBorder, clipboardWrite, captureToast
	origSys := captureSystem

	region := capture.Rect{X: 0, Y: 0, W: 32, H: 24}
	captureSelectRegion = func(initial capture.Rect, hint string) (capture.Rect, bool, error) {
		return region, selectOK, nil
	}
	newStopBar = func(opts capture.StopBarOptions) (capture.StopBar, error) {
		bar.rect = opts.Rect
		return bar, nil
	}
	newRegionBorder = func(opts capture.RegionBorderOptions) (capture.RegionBorder, error) {
		border.region = opts.Region
		border.thickness = opts.Thickness
		return border, nil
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
		captureSelectRegion, newStopBar, newRegionBorder, clipboardWrite, captureToast = origSel, origBar, origBorder, origClip, origToast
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
	border := &fakeRegionBorder{}
	bundle := stubRecordDeps(t, nil, true, bar, border)
	a := recordTestApp(t, dir)

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatalf("CaptureGifRegion: %v", err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)

	// 至少等一帧：不读 rec.frames（采集 goroutine 无锁写，读会构成数据竞争），
	// 按采集间隔留足余量即可。
	time.Sleep(200 * time.Millisecond)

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
	// 录制边框：按选区创建且在收尾时关闭（截图里能看到边界）。
	if border.region != (capture.Rect{X: 0, Y: 0, W: 32, H: 24}) {
		t.Fatalf("边框选区 = %+v", border.region)
	}
	if border.thickness < 2 {
		t.Fatalf("边框厚度应 >=2px，got %d", border.thickness)
	}
	if border.closed != 1 {
		t.Fatalf("录制边框应关闭一次，got %d", border.closed)
	}
}

// 边框只是视觉提示：创建失败（如颜色键透明设置失败）不得阻断录制，
// 收尾照常产出 GIF 并回到 idle。
func TestGifRecordingContinuesWhenBorderFails(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, nil, true, bar, &fakeRegionBorder{})
	prevBorder := newRegionBorder
	newRegionBorder = func(capture.RegionBorderOptions) (capture.RegionBorder, error) {
		return nil, errors.New("border boom")
	}
	t.Cleanup(func() { newRegionBorder = prevBorder })
	a := recordTestApp(t, dir)

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatalf("CaptureGifRegion: %v", err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	time.Sleep(200 * time.Millisecond)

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
		t.Fatalf("边框失败不应阻断录制，未生成 GIF: %v", files)
	}
	if bar.closed == 0 {
		t.Fatal("停止条未关闭")
	}
}

func TestGifRecordingCancelSelection(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	bundle := stubRecordDeps(t, nil, false, bar, border)
	a := recordTestApp(t, dir)

	// 取消需要真实覆盖层消息；这里直接让 SelectRegion 返回 ok=false。
	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 2*time.Second)
	if len(bundle.Files) != 0 {
		t.Fatal("取消不应产生剪贴板内容")
	}
	if border.closed != 0 {
		t.Fatal("取消框选不应创建/关闭录制边框")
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
	border := &fakeRegionBorder{}
	stubRecordDeps(t, errors.New("capture failed"), true, bar, border)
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
	if border.closed != 1 {
		t.Fatalf("失败收尾也应关闭边框一次，got %d", border.closed)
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
	stubRecordDeps(t, nil, true, bar, &fakeRegionBorder{})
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
	border := &fakeRegionBorder{}
	stubRecordDeps(t, nil, true, bar, border)
	a := recordTestApp(t, dir)

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	a.abortCaptureOnShutdown()
	waitState(t, a, CaptureStateIdle, 3*time.Second)
	if border.closed != 1 {
		t.Fatalf("退出中止也应关闭边框一次，got %d", border.closed)
	}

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

// TestGifRecordingKeepsWindowHiddenDuringRecording 覆盖 I5：录制期间主窗保持隐藏，
// 收尾时才恢复（且只恢复一次）。之前主窗在框选结束就被显示，若选区覆盖主窗会被录进 GIF。
func TestGifRecordingKeepsWindowHiddenDuringRecording(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, nil, true, bar, &fakeRegionBorder{})
	a := recordTestApp(t, dir)
	a.ctx = context.Background()
	a.opts.Config.Capture.HideWindow = true
	a.opts.Config.Capture.GIF.MaxSeconds = 1
	a.setWindowHidden(false)

	var hides, shows int
	origHide, origShow := windowHide, windowShow
	windowHide = func(context.Context) { hides++ }
	windowShow = func(context.Context) { shows++ }
	t.Cleanup(func() { windowHide, windowShow = origHide, origShow })

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	if hides != 1 {
		t.Fatalf("录制开始应隐藏一次主窗, got %d", hides)
	}
	if shows != 0 {
		t.Fatalf("录制中不得恢复主窗, got %d", shows)
	}
	waitState(t, a, CaptureStateIdle, 4*time.Second)
	if shows != 1 {
		t.Fatalf("收尾后应恢复主窗一次, got %d", shows)
	}
	if a.windowHidden {
		t.Fatal("收尾后 windowHidden 应为 false")
	}
}
