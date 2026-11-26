//go:build windows

package desktop

import (
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// fakeCapturer 返回固定帧，避免测试触碰真实屏幕。
type fakeCapturer struct {
	monitors       []capture.Monitor
	pos            image.Point
	err            error // Monitors/CursorPosition 失败
	captureErr     error // 仅抓帧失败（录制丢帧路径用）
	captureEntered chan struct{}
	captureRelease chan struct{}
}

func (f fakeCapturer) Monitors() ([]capture.Monitor, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.monitors, nil
}

func (f fakeCapturer) CursorPosition() (image.Point, error) { return f.pos, f.err }

func (f fakeCapturer) Capture(r capture.Rect, _ bool) (*capture.Frame, error) {
	if f.captureEntered != nil {
		close(f.captureEntered)
	}
	if f.captureRelease != nil {
		<-f.captureRelease
	}
	if f.captureErr != nil {
		return nil, f.captureErr
	}
	if f.err != nil {
		return nil, f.err
	}
	img := image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	return &capture.Frame{Image: img, Bounds: r}, nil
}

// stubCapture 必须无条件替换 clipboardWrite 与 captureToast：
// 测试进程真调系统剪贴板/Windows toast 会在原生层偶发崩溃（曾表现为
// 与其他测试交错时 SIGSEGV，且日志无 Go 栈）。bundle/toasts 仅用于记录。
func stubCapture(t *testing.T, fake fakeCapturer, bundle *ClipboardBundle, toasts *[]string) {
	t.Helper()
	origSys, origClip, origToast := captureSystem, clipboardWrite, captureToast
	captureSystem = func() capture.Capturer { return fake }
	clipboardWrite = func(b ClipboardBundle) error {
		if bundle != nil {
			*bundle = b
		}
		return nil
	}
	captureToast = func(title, body string) error {
		if toasts != nil {
			*toasts = append(*toasts, title+"|"+body)
		}
		return nil
	}
	t.Cleanup(func() { captureSystem, clipboardWrite, captureToast = origSys, origClip, origToast })
}

func captureTestApp(t *testing.T, dir string) (*App, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var events []string
	a := NewAppWith(Options{
		Config: config.Config{Capture: config.CaptureConfig{
			Enabled:         true,
			IncludeCursor:   true,
			HideWindow:      false,
			SaveScreenshots: true,
		}.MarkAllSet().Resolved()},
		Layout: config.Layout{
			Config:   filepath.Join(dir, "config.yaml"),
			Root:     dir,
			Cache:    filepath.Join(dir, "cache"),
			Captures: dir,
		},
		Emit: func(name string, _ ...any) {
			mu.Lock()
			events = append(events, name)
			mu.Unlock()
		},
	})
	return a, &events, &mu
}

func monPrimary() []capture.Monitor {
	return []capture.Monitor{{ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 40, H: 30}, Primary: true}}
}

func TestCaptureScreenshotWritesFileAndClipboard(t *testing.T) {
	dir := t.TempDir()
	var bundle ClipboardBundle
	var toasts []string
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, &toasts)
	a, events, mu := captureTestApp(t, dir)

	res, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatalf("CaptureScreenshot: %v", err)
	}
	if res.Width != 40 || res.Height != 30 {
		t.Fatalf("尺寸 = %dx%d", res.Width, res.Height)
	}
	if !res.Copied {
		t.Fatal("应标记已复制")
	}
	if !strings.Contains(filepath.Base(res.Path), "shot-") || !strings.HasSuffix(res.Path, ".png") {
		t.Fatalf("文件名不符合约定: %s", res.Path)
	}
	if fi, err := os.Stat(res.Path); err != nil || fi.Size() == 0 {
		t.Fatalf("截图文件未写入: %v", err)
	}
	// 临时文件不得残留
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
	if len(bundle.PNG) == 0 || len(bundle.DIB) == 0 {
		t.Fatalf("剪贴板 bundle 不完整: png=%d dib=%d", len(bundle.PNG), len(bundle.DIB))
	}
	if len(toasts) != 1 || !strings.Contains(toasts[0], "|") {
		t.Fatalf("toast = %v", toasts)
	}
	mu.Lock()
	defer mu.Unlock()
	foundDone := false
	for _, e := range *events {
		if e == "capture:done" {
			foundDone = true
		}
	}
	if !foundDone {
		t.Fatalf("未推送 capture:done: %v", *events)
	}
}

func TestCaptureScreenshotEmitsCapturingBeforeFrame(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	stubCapture(t, fakeCapturer{
		monitors:       monPrimary(),
		pos:            image.Pt(5, 5),
		captureEntered: entered,
		captureRelease: release,
	}, nil, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	status := make(chan CaptureSettingsView, 1)
	a.opts.Emit = func(name string, data ...any) {
		if name != "capture:status" || len(data) == 0 {
			return
		}
		if view, ok := data[0].(CaptureSettingsView); ok && view.State == CaptureStateCapturing {
			select {
			case status <- view:
			default:
			}
		}
	}

	type outcome struct {
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		_, err := a.CaptureScreenshot()
		done <- outcome{err: err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("截图未进入阻塞抓帧")
	}
	select {
	case <-status:
	case <-time.After(500 * time.Millisecond):
		close(release)
		<-done
		t.Fatal("抓帧已阻塞，但未先收到 capturing 状态事件")
	}
	close(release)
	if got := <-done; got.err != nil {
		t.Fatalf("CaptureScreenshot: %v", got.err)
	}
}

func TestCaptureScreenshotBusyWhenRecording(t *testing.T) {
	a, _, _ := captureTestApp(t, t.TempDir())
	a.captureState = CaptureStateRecording
	_, err := a.CaptureScreenshot()
	if !errors.Is(err, errCaptureBusy) {
		t.Fatalf("err = %v, want errCaptureBusy", err)
	}
}

func TestCaptureScreenshotDisabled(t *testing.T) {
	a, _, _ := captureTestApp(t, t.TempDir())
	if err := a.saveConfig(func(c *config.Config) { c.Capture.Enabled = false }); err != nil {
		t.Fatal(err)
	}
	_, err := a.CaptureScreenshot()
	if !errors.Is(err, errCaptureDisabled) {
		t.Fatalf("err = %v, want errCaptureDisabled", err)
	}
}

func TestCaptureScreenshotFallsBackToPrimaryWithoutCursor(t *testing.T) {
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(9999, 9999)}, nil, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	res, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 40 || res.Height != 30 {
		t.Fatalf("应按主屏尺寸抓取，got %dx%d", res.Width, res.Height)
	}
}

func TestHideForCaptureRestoresVisibleWindow(t *testing.T) {
	a, _, _ := captureTestApp(t, t.TempDir())
	a.ctx = context.Background()
	a.setWindowHidden(false)
	var hid, shown int
	origHide, origShow := windowHide, windowShow
	windowHide = func(context.Context) { hid++ }
	windowShow = func(context.Context) { shown++ }
	t.Cleanup(func() { windowHide, windowShow = origHide, origShow })

	restore := a.hideForCapture(config.CaptureConfig{HideWindow: true, HideDelayMs: 0})
	if hid != 1 {
		t.Fatalf("应隐藏窗口一次, got %d", hid)
	}
	restore()
	if shown != 1 {
		t.Fatalf("应恢复窗口一次, got %d", shown)
	}
	if a.windowHidden {
		t.Fatal("恢复后 windowHidden 应为 false")
	}
}

func TestHideForCaptureKeepsHiddenWindowHidden(t *testing.T) {
	a, _, _ := captureTestApp(t, t.TempDir())
	a.ctx = context.Background()
	a.setWindowHidden(true)
	var hid, shown int
	origHide, origShow := windowHide, windowShow
	windowHide = func(context.Context) { hid++ }
	windowShow = func(context.Context) { shown++ }
	t.Cleanup(func() { windowHide, windowShow = origHide, origShow })

	a.hideForCapture(config.CaptureConfig{HideWindow: true, HideDelayMs: 0})()
	if hid != 0 || shown != 0 {
		t.Fatalf("原本隐藏时不应改动窗口: hide=%d show=%d", hid, shown)
	}
}

func TestSetCaptureSettingsRejectsDuplicateHotkeys(t *testing.T) {
	a, _, _ := captureTestApp(t, t.TempDir())
	in := CaptureSettingsInput{
		Enabled:            true,
		ScreenshotHotkey:   "Alt+A",
		GIFHotkey:          "Alt+A",
		ToggleWindowHotkey: "Alt+Shift+K",
	}
	if err := a.SetCaptureSettings(in); !errors.Is(err, config.ErrCaptureHotkeyDuplicated) {
		t.Fatalf("err = %v, want ErrCaptureHotkeyDuplicated", err)
	}
}

func TestSetCaptureSettingsPersistsAndAppliesHotkeys(t *testing.T) {
	dir := t.TempDir()
	a, _, _ := captureTestApp(t, dir)
	a.opts.Layout = config.Layout{
		Config:   filepath.Join(dir, "config.yaml"),
		Root:     dir,
		Cache:    filepath.Join(dir, "cache"),
		Captures: filepath.Join(dir, "captures"),
	}
	origSpecs := hotkeyState.specs
	t.Cleanup(func() {
		hotkeyState.mu.Lock()
		hotkeyState.specs = origSpecs
		hotkeyState.mu.Unlock()
	})

	in := CaptureSettingsInput{
		Enabled:            true,
		ScreenshotHotkey:   "Ctrl+Alt+A",
		GIFHotkey:          "Alt+V",
		ToggleWindowHotkey: "Alt+Shift+K",
		IncludeCursor:      false,
		HideWindow:         true,
		SaveScreenshots:    true,
		OutputDir:          filepath.Join(dir, "out"),
		GIF:                GifSettingsView{FPS: 10, MaxSeconds: 20, MaxWidth: 1600, Colors: 64, Loop: false},
	}
	if err := a.SetCaptureSettings(in); err != nil {
		t.Fatalf("SetCaptureSettings: %v", err)
	}
	got := a.snapshot().Config.Capture
	if got.ScreenshotHotkey != "Ctrl+Alt+A" || got.GIF.FPS != 10 || got.GIF.MaxSeconds != 20 || got.GIF.Loop {
		t.Fatalf("配置未按提交值生效: %+v", got)
	}
	hotkeyState.mu.Lock()
	specs := append([]HotkeySpec(nil), hotkeyState.specs...)
	hotkeyState.mu.Unlock()
	foundShot := false
	for _, s := range specs {
		if s.Action == HotkeyActionScreenshot && s.Combo == "Ctrl+Alt+A" {
			foundShot = true
		}
	}
	if !foundShot {
		t.Fatalf("截图热键未重新注册: %+v", specs)
	}
}

func TestCaptureDirPrefersConfiguredOutput(t *testing.T) {
	a, _, _ := captureTestApp(t, "C:/layout/captures")
	if got := a.captureDir(config.CaptureConfig{OutputDir: "D:/shots"}); got != "D:/shots" {
		t.Fatalf("配置目录应优先: %s", got)
	}
	if got := a.captureDir(config.CaptureConfig{}); got != "C:/layout/captures" {
		t.Fatalf("应回落 Layout.Captures: %s", got)
	}
}
