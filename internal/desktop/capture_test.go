//go:build windows

package desktop

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// fakeCapturer 返回固定帧，避免测试触碰真实屏幕。
type fakeCapturer struct {
	monitors        []capture.Monitor
	pos             image.Point
	err             error // Monitors/CursorPosition 失败
	captureErr      error // 仅抓帧失败（录制丢帧路径用）
	monitorsEntered chan struct{}
	monitorsRelease chan struct{}
	captureEntered  chan struct{}
	captureRelease  chan struct{}
	captureRect     chan capture.Rect // 记录抓帧矩形（缓冲 1，非阻塞）
}

func (f fakeCapturer) Monitors() ([]capture.Monitor, error) {
	if f.monitorsEntered != nil {
		// 非阻塞重入保护：测试里同一 fake 可能被多次调用（如取消后重试）。
		select {
		case <-f.monitorsEntered:
		default:
			close(f.monitorsEntered)
		}
	}
	if f.monitorsRelease != nil {
		<-f.monitorsRelease
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.monitors, nil
}

func (f fakeCapturer) CursorPosition() (image.Point, error) { return f.pos, f.err }

func (f fakeCapturer) Capture(r capture.Rect, _ bool) (*capture.Frame, error) {
	if f.captureRect != nil {
		select {
		case f.captureRect <- r:
		default:
		}
	}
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
	return &capture.Frame{Image: img, Bounds: r, CapturedAt: time.Now()}, nil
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
	// 抓取链路会调 windowShow/windowUnminimise/windowIsMinimised；测试进程没有
	// 真实 Wails ctx，必须默认注入 no-op，避免 runtime 报「invalid context」干扰用例。
	origShow, origUnmin, origMin := windowShow, windowUnminimise, windowIsMinimised
	windowShow = func(context.Context) {}
	windowUnminimise = func(context.Context) {}
	windowIsMinimised = func(context.Context) bool { return false }
	t.Cleanup(func() {
		windowShow, windowUnminimise, windowIsMinimised = origShow, origUnmin, origMin
	})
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

func TestCaptureScreenshotRegionEntersOverlayWithoutArtifacts(t *testing.T) {
	dir := t.TempDir()
	rectCh := make(chan capture.Rect, 1)
	var bundle ClipboardBundle
	var toasts []string
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5), captureRect: rectCh}, &bundle, &toasts)
	win := stubEditorSeams(t)
	a, events, mu := captureTestApp(t, dir)

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatalf("CaptureScreenshotRegion: %v", err)
	}
	waitState(t, a, CaptureStateOverlay, 3*time.Second)

	// 浮层方案先抓整虚拟屏快照，截图内容由前端圈选后回传。
	want := capture.UnionMonitors(monPrimary())
	select {
	case got := <-rectCh:
		if got != want {
			t.Fatalf("抓帧矩形 = %+v, want 虚拟屏 %+v", got, want)
		}
	default:
		t.Fatal("未调用 Capture")
	}

	// 浮层确认前：不落盘、不写剪贴板、不弹 toast、不发 capture:done。
	if len(bundle.PNG) != 0 || len(bundle.DIB) != 0 {
		t.Fatal("进入浮层前不得写剪贴板")
	}
	if len(toasts) != 0 {
		t.Fatalf("进入浮层前不得弹 toast: %v", toasts)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".png") {
			t.Fatalf("进入浮层前不得落盘: %s", f.Name())
		}
	}
	a.captureMu.Lock()
	p := a.pendingOverlay
	a.captureMu.Unlock()
	if p == nil {
		t.Fatal("应保留待确认快照")
	}
	if p.width != want.W || p.height != want.H {
		t.Fatalf("pending 尺寸 = %dx%d, want %dx%d", p.width, p.height, want.W, want.H)
	}
	if win.opened != 1 {
		t.Fatalf("应打开原生浮层窗口一次: %d", win.opened)
	}
	if win.showed != 0 {
		t.Fatalf("前端未就绪前浮层不得显示: %d", win.showed)
	}
	var overlayEvents int
	for _, n := range win.dispatched {
		if n == "capture:overlay" {
			overlayEvents++
		}
	}
	if overlayEvents != 1 {
		t.Fatalf("原生窗应收到 capture:overlay 一次, got %d (%v)", overlayEvents, win.dispatched)
	}
	mu.Lock()
	var doneCount int
	for _, e := range *events {
		if e == "capture:done" {
			doneCount++
		}
	}
	mu.Unlock()
	if doneCount != 0 {
		t.Fatalf("浮层确认前不得有 capture:done, got %d", doneCount)
	}
	// 收尾：丢弃 pending 并关闭浮层，避免遗留状态串扰后续用例。
	_ = a.CancelScreenshotOverlay(p.seq)
}

// 框选阶段（尚未提交抓图）取消：不抓帧、不开浮层、不产生任何产物。
func TestCaptureScreenshotRegionCancelNoCapture(t *testing.T) {
	dir := t.TempDir()
	rectCh := make(chan capture.Rect, 1)
	var bundle ClipboardBundle
	var toasts []string
	entered := make(chan struct{})
	release := make(chan struct{})
	stubCapture(t, fakeCapturer{
		monitors:        monPrimary(),
		pos:             image.Pt(5, 5),
		captureRect:     rectCh,
		monitorsEntered: entered,
		monitorsRelease: release,
	}, &bundle, &toasts)
	stubEditorSeams(t)
	a, events, mu := captureTestApp(t, dir)

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatalf("CaptureScreenshotRegion: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("截图未进入显示器枚举")
	}
	// 枚举期间仍处于 selecting，取消后提交必须失败。
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		close(release)
		t.Fatalf("取消前状态 = %s, want selecting", got)
	}
	if err := a.CancelCaptureSelection(); err != nil {
		close(release)
		t.Fatalf("CancelCaptureSelection: %v", err)
	}
	close(release)
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	select {
	case r := <-rectCh:
		t.Fatalf("取消后不应抓帧: %+v", r)
	default:
	}
	if len(bundle.PNG) != 0 || len(bundle.DIB) != 0 {
		t.Fatal("取消不应写剪贴板")
	}
	if len(toasts) != 0 {
		t.Fatalf("取消不应弹 toast: %v", toasts)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".png") {
			t.Fatalf("取消不应落盘: %s", f.Name())
		}
	}
	mu.Lock()
	doneCount, errCount := 0, 0
	for _, e := range *events {
		if e == "capture:done" {
			doneCount++
		}
		if e == "capture:error" {
			errCount++
		}
	}
	mu.Unlock()
	if doneCount != 0 || errCount != 0 {
		t.Fatalf("取消不应有 done/error: done=%d error=%d", doneCount, errCount)
	}
}

func TestCaptureScreenshotRegionEmitsCapturingBeforeFrame(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	stubCapture(t, fakeCapturer{
		monitors:       monPrimary(),
		pos:            image.Pt(5, 5),
		captureEntered: entered,
		captureRelease: release,
	}, nil, nil)
	stubEditorSeams(t)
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

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("区域截图未进入阻塞抓帧")
	}
	select {
	case <-status:
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("抓帧已阻塞，但未先收到 capturing 状态事件")
	}
	close(release)
	waitState(t, a, CaptureStateOverlay, 2*time.Second)

	a.captureMu.Lock()
	p := a.pendingOverlay
	a.captureMu.Unlock()
	if p == nil {
		t.Fatal("抓帧成功后应保留快照进入浮层")
	}
	_ = a.CancelScreenshotOverlay(p.seq)
}

func TestCaptureScreenshotRegionRealErrorReportsAndIdle(t *testing.T) {
	dir := t.TempDir()
	stubCapture(t, fakeCapturer{err: errors.New("monitors boom")}, nil, nil)
	a, _, _ := captureTestApp(t, dir)

	var errCount, doneCount int
	a.opts.Emit = func(name string, data ...any) {
		switch name {
		case "capture:error":
			errCount++
		case "capture:done":
			doneCount++
		}
	}

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 3*time.Second)
	if errCount != 1 {
		t.Fatalf("capture:error 次数 = %d, want 1", errCount)
	}
	if doneCount != 0 {
		t.Fatalf("错误不应有 capture:done, got %d", doneCount)
	}
}

func TestCaptureScreenshotRegionCaptureFailureReportsAndIdle(t *testing.T) {
	dir := t.TempDir()
	rectCh := make(chan capture.Rect, 1)
	stubCapture(t, fakeCapturer{
		monitors:    monPrimary(),
		pos:         image.Pt(5, 5),
		captureErr:  errors.New("capture boom"),
		captureRect: rectCh,
	}, nil, nil)
	a, _, _ := captureTestApp(t, dir)

	var errCount, doneCount int
	a.opts.Emit = func(name string, data ...any) {
		switch name {
		case "capture:error":
			errCount++
		case "capture:done":
			doneCount++
		}
	}

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 3*time.Second)
	if errCount != 1 {
		t.Fatalf("capture:error 次数 = %d, want 1", errCount)
	}
	if doneCount != 0 {
		t.Fatalf("抓帧失败不应有 capture:done, got %d", doneCount)
	}
}

// 关闭应用时正处于框选：abortCaptureOnShutdown 取消会话，不得抓帧/落盘/
// 剪贴板/toast/error/done，状态回到 idle。
func TestCaptureScreenshotRegionContextCanceledNoArtifacts(t *testing.T) {
	dir := t.TempDir()
	rectCh := make(chan capture.Rect, 1)
	var bundle ClipboardBundle
	var toasts []string
	entered := make(chan struct{})
	release := make(chan struct{})
	stubCapture(t, fakeCapturer{
		monitors:        monPrimary(),
		pos:             image.Pt(5, 5),
		captureRect:     rectCh,
		monitorsEntered: entered,
		monitorsRelease: release,
	}, &bundle, &toasts)
	a, events, mu := captureTestApp(t, dir)

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatalf("CaptureScreenshotRegion: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("截图未进入显示器枚举")
	}
	a.abortCaptureOnShutdown()
	close(release)
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	select {
	case r := <-rectCh:
		t.Fatalf("context.Canceled 后不应抓帧: %+v", r)
	default:
	}
	if len(bundle.PNG) != 0 || len(bundle.DIB) != 0 {
		t.Fatal("取消不应写剪贴板")
	}
	if len(toasts) != 0 {
		t.Fatalf("取消不应弹 toast: %v", toasts)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".png") {
			t.Fatalf("取消不应落盘: %s", f.Name())
		}
	}
	mu.Lock()
	doneCount, errCount := 0, 0
	for _, e := range *events {
		if e == "capture:done" {
			doneCount++
		}
		if e == "capture:error" {
			errCount++
		}
	}
	mu.Unlock()
	if doneCount != 0 || errCount != 0 {
		t.Fatalf("取消不应有 done/error: done=%d error=%d", doneCount, errCount)
	}
}

// 确定性复现「selector 已返回有效 Rect、提交前取消」：用最小 seam 停在
// commitScreenshotSelection 前，取消并放行后 commit 必须失败，不产生任何产物。
func TestCaptureScreenshotRegionCancelBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	rectCh := make(chan capture.Rect, 1)
	var bundle ClipboardBundle
	var toasts []string
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5), captureRect: rectCh}, &bundle, &toasts)
	a, events, mu := captureTestApp(t, dir)

	origSel := captureSelectRegion
	captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
		return capture.Rect{X: 10, Y: 20, W: 30, H: 40}, true, nil
	}
	t.Cleanup(func() { captureSelectRegion = origSel })

	seamEntered := make(chan struct{})
	seamRelease := make(chan struct{})
	origHook := screenshotCommitHook
	screenshotCommitHook = func() {
		close(seamEntered)
		<-seamRelease
	}
	t.Cleanup(func() { screenshotCommitHook = origHook })

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatalf("CaptureScreenshotRegion: %v", err)
	}
	select {
	case <-seamEntered:
	case <-time.After(2 * time.Second):
		close(seamRelease)
		t.Fatal("未进入提交前 seam")
	}
	// 此时选区已确认、状态仍 selecting；取消后 commit 必须返回 false。
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		close(seamRelease)
		t.Fatalf("提交前状态 = %s, want selecting", got)
	}
	if err := a.CancelCaptureSelection(); err != nil {
		close(seamRelease)
		t.Fatalf("CancelCaptureSelection: %v", err)
	}
	close(seamRelease)
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	select {
	case r := <-rectCh:
		t.Fatalf("提交前取消后不应抓帧: %+v", r)
	default:
	}
	if len(bundle.PNG) != 0 || len(bundle.DIB) != 0 {
		t.Fatal("取消不应写剪贴板")
	}
	if len(toasts) != 0 {
		t.Fatalf("取消不应弹 toast: %v", toasts)
	}
	if a.captureSelectionCanceled() {
		t.Fatal("取消收口后 selectionCanceled 应复位")
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".png") {
			t.Fatalf("取消不应落盘: %s", f.Name())
		}
	}
	mu.Lock()
	doneCount, errCount := 0, 0
	for _, e := range *events {
		if e == "capture:done" {
			doneCount++
		}
		if e == "capture:error" {
			errCount++
		}
	}
	mu.Unlock()
	if doneCount != 0 || errCount != 0 {
		t.Fatalf("提交前取消不应有 done/error: done=%d error=%d", doneCount, errCount)
	}
}

// 旧框选会话的 finishCaptureSelection 不得改动新会话：会话身份（ctx）不匹配
// 时必须空操作，避免旧收尾把新 selecting 误置 idle 或清掉新 selectionCtx。
func TestScreenshotOldSelectionCannotResetNewSession(t *testing.T) {
	a := recordTestApp(t, t.TempDir())

	oldCtx, err := a.beginCaptureSelection()
	if err != nil {
		t.Fatalf("beginCaptureSelection(old): %v", err)
	}
	a.finishCaptureSelection(oldCtx)

	newCtx, err := a.beginCaptureSelection()
	if err != nil {
		t.Fatalf("beginCaptureSelection(new): %v", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		t.Fatalf("新会话状态 = %s, want selecting", got)
	}

	// 旧会话的收尾落到新会话上时必须被身份校验拦下。
	a.finishCaptureSelection(oldCtx)
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		t.Fatalf("旧会话收尾改动了新会话：状态 = %s, want selecting", got)
	}
	if !a.captureSelectionCurrent(newCtx) {
		t.Fatal("旧会话收尾清掉了新会话的 selectionCtx")
	}

	a.finishCaptureSelection(newCtx)
	if got := a.currentCaptureState(); got != CaptureStateIdle {
		t.Fatalf("新会话收尾后状态 = %s, want idle", got)
	}
}

// runHotkeyCancelSelecting 在框选中途调用截图热键，断言只触发取消、无错误/通知/
// 新会话。gif=true 走 GIF 框选入口（selector 阻塞），否则走截图入口（显示器枚举
// 阻塞，此时仍在 selecting）——两者同为 selecting 态。
func runHotkeyCancelSelecting(t *testing.T, gif bool) {
	t.Helper()
	dir := t.TempDir()

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }

	var a *App
	var selectCalls int32
	if gif {
		stubRecordDeps(t, nil, false, &fakeStopBar{}, &fakeRegionBorder{})
		origSel := captureSelectRegion
		captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
			if atomic.AddInt32(&selectCalls, 1) == 1 {
				close(entered)
			}
			<-ctx.Done()
			return capture.Rect{}, false, ctx.Err()
		}
		t.Cleanup(func() { captureSelectRegion = origSel })
		a = recordTestApp(t, dir)
	} else {
		stubCapture(t, fakeCapturer{
			monitors:        monPrimary(),
			pos:             image.Pt(5, 5),
			monitorsEntered: entered,
			monitorsRelease: release,
		}, nil, nil)
		a = recordTestApp(t, dir)
	}

	var errCount, toastCount int
	a.opts.Emit = func(name string, data ...any) {
		if name == "capture:error" {
			errCount++
		}
	}
	origToast := captureToast
	captureToast = func(string, string) error {
		toastCount++
		return nil
	}
	t.Cleanup(func() { captureToast = origToast })

	if gif {
		if err := a.CaptureGifRegion(); err != nil {
			t.Fatalf("CaptureGifRegion: %v", err)
		}
	} else {
		if err := a.CaptureScreenshotRegion(); err != nil {
			t.Fatalf("CaptureScreenshotRegion: %v", err)
		}
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		releaseAll()
		t.Fatal("未进入框选")
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		releaseAll()
		t.Fatalf("框选状态 = %s, want selecting", got)
	}

	a.onScreenshotHotkey()
	releaseAll()
	waitState(t, a, CaptureStateIdle, 2*time.Second)

	if gif {
		if got := atomic.LoadInt32(&selectCalls); got != 1 {
			t.Fatalf("热键不应启动新框选：selector 调用 = %d, want 1", got)
		}
	}
	if errCount != 0 {
		t.Fatalf("selecting 时热键应静默取消，不应 capture:error（got %d）", errCount)
	}
	if toastCount != 0 {
		t.Fatalf("selecting 时热键应静默取消，不应弹 toast（got %d）", toastCount)
	}
}

func TestScreenshotHotkeyCancelsSelecting(t *testing.T) {
	t.Run("screenshot", func(t *testing.T) { runHotkeyCancelSelecting(t, false) })
	t.Run("gif", func(t *testing.T) { runHotkeyCancelSelecting(t, true) })
}

// 快照的 hidden 表示「收尾后是否保持隐藏」：为截图隐藏过（hide_window=true）的
// 主窗在 copy/取消后不得弹回；未配置隐藏则保留截图前的可见状态。
func TestScreenshotSnapshotHiddenReflectsHideWindowConfig(t *testing.T) {
	cases := []struct {
		name       string
		hideWindow bool
		wantHidden bool
	}{
		{"configured", true, true},
		{"not_configured", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, nil, nil)
			a, _, _ := captureTestApp(t, dir)
			a.ctx = context.Background()
			a.opts.Config.Capture.HideWindow = tc.hideWindow
			a.setWindowHidden(false)
			stubEditorSeams(t)
			windowShow = func(context.Context) {}
			windowHide = func(context.Context) {}
			windowMaximise = func(context.Context) {}

			if err := a.CaptureScreenshotRegion(); err != nil {
				t.Fatalf("CaptureScreenshotRegion: %v", err)
			}
			waitState(t, a, CaptureStateOverlay, 3*time.Second)

			a.mu.Lock()
			snap := a.editorWindow
			a.mu.Unlock()
			if snap == nil {
				t.Fatal("成功进入浮层后应记录窗口快照")
			}
			if snap.hidden != tc.wantHidden {
				t.Fatalf("快照 hidden=%v want %v（hide_window=%v）", snap.hidden, tc.wantHidden, tc.hideWindow)
			}
			if !snap.overlay {
				t.Fatal("截图浮层快照应标记 overlay（退出时不记忆位置）")
			}

			a.captureMu.Lock()
			var seq uint64
			if a.pendingOverlay != nil {
				seq = a.pendingOverlay.seq
			}
			a.captureMu.Unlock()
			if seq != 0 {
				_ = a.CancelScreenshotOverlay(seq)
			}
		})
	}
}

// 取消/异常路径都必须先恢复主窗（windowShow）再推送最终 idle；
// 之前成功路径在 defer 前 setIdle，窄竞态下新会话可抢 idle 后被旧 restore 显示窗口。
// 成功路径进入浮层后由前端就绪握手显示原生窗（见 TestScreenshotFlowWaitsForEditorReadyBeforeShow），
// 不再在此恢复主窗。
func TestCaptureScreenshotRegionRestoresWindowBeforeIdle(t *testing.T) {
	cases := []struct {
		name       string
		captureErr error
		cancel     bool
	}{
		{"cancel_before_commit", nil, true},
		{"capture_error", errors.New("capture boom"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5), captureErr: tc.captureErr}, nil, nil)
			a, _, _ := captureTestApp(t, dir)
			a.ctx = context.Background()
			a.opts.Config.Capture.HideWindow = true
			a.setWindowHidden(false)

			var orderMu sync.Mutex
			var order []string
			showCh := make(chan struct{})
			idleCh := make(chan struct{})
			var onceShow, onceIdle sync.Once
			origHide, origShow := windowHide, windowShow
			windowHide = func(context.Context) {
				orderMu.Lock()
				order = append(order, "hide")
				orderMu.Unlock()
			}
			windowShow = func(context.Context) {
				orderMu.Lock()
				order = append(order, "show")
				orderMu.Unlock()
				onceShow.Do(func() { close(showCh) })
			}
			t.Cleanup(func() { windowHide, windowShow = origHide, origShow })

			a.opts.Emit = func(name string, data ...any) {
				if name != "capture:status" || len(data) == 0 {
					return
				}
				view, ok := data[0].(CaptureSettingsView)
				if !ok || view.State != CaptureStateIdle {
					return
				}
				orderMu.Lock()
				order = append(order, "idle")
				orderMu.Unlock()
				onceIdle.Do(func() { close(idleCh) })
			}

			if tc.cancel {
				seamEntered := make(chan struct{})
				seamRelease := make(chan struct{})
				origHook := screenshotCommitHook
				screenshotCommitHook = func() {
					close(seamEntered)
					<-seamRelease
				}
				t.Cleanup(func() { screenshotCommitHook = origHook })

				if err := a.CaptureScreenshotRegion(); err != nil {
					t.Fatalf("CaptureScreenshotRegion: %v", err)
				}
				select {
				case <-seamEntered:
				case <-time.After(2 * time.Second):
					close(seamRelease)
					t.Fatal("未进入提交前 seam")
				}
				if err := a.CancelCaptureSelection(); err != nil {
					close(seamRelease)
					t.Fatalf("CancelCaptureSelection: %v", err)
				}
				close(seamRelease)
			} else {
				if err := a.CaptureScreenshotRegion(); err != nil {
					t.Fatalf("CaptureScreenshotRegion: %v", err)
				}
			}
			select {
			case <-showCh:
			case <-time.After(3 * time.Second):
				t.Fatal("流程未恢复主窗（show 未发生）")
			}
			select {
			case <-idleCh:
			case <-time.After(3 * time.Second):
				t.Fatal("流程未回到 idle")
			}

			orderMu.Lock()
			defer orderMu.Unlock()
			showIdx, idleIdx := -1, -1
			for i, e := range order {
				if e == "show" && showIdx < 0 {
					showIdx = i
				}
				if e == "idle" && idleIdx < 0 {
					idleIdx = i
				}
			}
			if showIdx < 0 || idleIdx < 0 {
				t.Fatalf("缺少 show/idle 事件：order=%v", order)
			}
			if showIdx > idleIdx {
				t.Fatalf("应 show 先于最终 idle，order=%v", order)
			}
		})
	}
}

// commitScreenshotSelection 成功提交时必须在锁外调用一次 selection cancel，
// 避免 ctx 子资源泄漏；取消/重复提交路径不得重复或误调。
func TestCommitScreenshotSelectionCallsCancelOnce(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		a := recordTestApp(t, t.TempDir())
		ctx, _ := a.beginCaptureSelection()
		var calls int32
		a.captureMu.Lock()
		origCancel := a.selectionCancel
		a.selectionCancel = func() {
			atomic.AddInt32(&calls, 1)
			origCancel()
		}
		a.captureMu.Unlock()

		if !a.commitScreenshotSelection(ctx) {
			t.Fatal("提交应成功")
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("成功提交应调用 cancel 恰好一次，got %d", got)
		}
		if got := a.currentCaptureState(); got != CaptureStateCapturing {
			t.Fatalf("提交后状态 = %s, want capturing", got)
		}
		// 重复提交（已 capturing）应失败且不再调用 cancel。
		if a.commitScreenshotSelection(ctx) {
			t.Fatal("重复提交应失败")
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("失败提交不应再调用 cancel，got %d", got)
		}
	})

	t.Run("canceled", func(t *testing.T) {
		a := recordTestApp(t, t.TempDir())
		ctx, _ := a.beginCaptureSelection()
		var calls int32
		a.captureMu.Lock()
		origCancel := a.selectionCancel
		a.selectionCancel = func() {
			atomic.AddInt32(&calls, 1)
			origCancel()
		}
		a.captureMu.Unlock()

		if err := a.CancelCaptureSelection(); err != nil {
			t.Fatalf("CancelCaptureSelection: %v", err)
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("取消耗时应调用 cancel 一次，got %d", got)
		}
		if a.commitScreenshotSelection(ctx) {
			t.Fatal("取消后 commit 应失败")
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("取消路径 commit 不应再调用 cancel，got %d", got)
		}
	})
}

// stubRevealCapture 替换系统定位接缝，记录调用参数。
func stubRevealCapture(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	orig := revealCaptureOS
	revealCaptureOS = func(abs string, isDir bool) error {
		calls = append(calls, abs)
		return nil
	}
	t.Cleanup(func() { revealCaptureOS = orig })
	return &calls
}

// TestCaptureResultPathTempPNGWhenSaveDisabled 覆盖 SaveScreenshots=false 且剪贴板
// 成功时仍须返回非空绝对 Path，且文件为系统临时目录下的 PNG（不在用户输出目录）。
func TestCaptureResultPathTempPNGWhenSaveDisabled(t *testing.T) {
	dir := t.TempDir()
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, dir)
	a.opts.Config.Capture.SaveScreenshots = false

	res, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatalf("CaptureScreenshot: %v", err)
	}
	if !res.Copied {
		t.Fatal("应标记已复制")
	}
	if !filepath.IsAbs(res.Path) {
		t.Fatalf("Path 应为绝对路径: %q", res.Path)
	}
	if !strings.HasSuffix(res.Path, ".png") {
		t.Fatalf("应为 PNG: %q", res.Path)
	}
	if fi, err := os.Stat(res.Path); err != nil || fi.Size() == 0 {
		t.Fatalf("临时 PNG 不可读: %v", err)
	}
	// 不在用户输出目录下。
	if underPath(dir, res.Path) {
		t.Fatalf("SaveScreenshots=false 不应写入用户输出目录: %q（dir=%q）", res.Path, dir)
	}
	// 最近结果已记录。
	if got := a.lastCapturePath; got != res.Path {
		t.Fatalf("lastCapturePath = %q, want %q", got, res.Path)
	}
	t.Cleanup(func() { _ = os.Remove(res.Path) })
}

// TestReadCaptureDataAuthorizedRecent 覆盖最近结果可读、相邻文件/穿越/目录/缺失文件
// 均拒绝；有界窗口内的旧结果仍可读（多附件 chip 预览需要），超出窗口才失效。
func TestReadCaptureDataAuthorizedRecent(t *testing.T) {
	dir := t.TempDir()
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, nil, nil)
	a, _, _ := captureTestApp(t, dir)

	first, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatalf("CaptureScreenshot: %v", err)
	}
	// 最近结果可读且 MIME 正确。
	fb, err := a.ReadCaptureData(first.Path)
	if err != nil {
		t.Fatalf("ReadCaptureData(最近): %v", err)
	}
	if fb.Mime != "image/png" || fb.Base64 == "" || fb.Size == 0 {
		t.Fatalf("最近结果载荷异常: %+v", fb)
	}

	// 相邻文件（同目录另一个文件）不可读。
	sibling := filepath.Join(filepath.Dir(first.Path), "sibling.png")
	if werr := os.WriteFile(sibling, []byte("x"), 0o644); werr == nil {
		if _, err := a.ReadCaptureData(sibling); !errors.Is(err, errCaptureResultUnavailable) {
			t.Fatalf("相邻文件应拒绝，err = %v", err)
		}
	}

	// 穿越路径拒绝。
	if _, err := a.ReadCaptureData(filepath.Join(first.Path, "..", "..", "etc", "passwd")); !errors.Is(err, errCaptureResultUnavailable) {
		t.Fatalf("穿越路径应拒绝，err = %v", err)
	}
	// 空路径拒绝。
	if _, err := a.ReadCaptureData(""); !errors.Is(err, errCaptureResultUnavailable) {
		t.Fatalf("空路径应拒绝，err = %v", err)
	}
	// 目录拒绝。
	if _, err := a.ReadCaptureData(filepath.Dir(first.Path)); !errors.Is(err, errCaptureResultUnavailable) {
		t.Fatalf("目录应拒绝，err = %v", err)
	}

	// 产生新结果后，旧结果仍在有界预览窗口内可读（多附件 chip 逐条预览需要）。
	second, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatalf("CaptureScreenshot(second): %v", err)
	}
	if second.Path == first.Path {
		t.Fatal("两次截图路径不应相同")
	}
	if _, err := a.ReadCaptureData(first.Path); err != nil {
		t.Fatalf("旧结果在窗口内应仍可读: %v", err)
	}
	if _, err := a.ReadCaptureData(second.Path); err != nil {
		t.Fatalf("最新结果应可读: %v", err)
	}

	// 缺失文件：删掉最新结果后拒绝。
	_ = os.Remove(second.Path)
	if _, err := a.ReadCaptureData(second.Path); !errors.Is(err, errCaptureResultUnavailable) {
		t.Fatalf("缺失文件应拒绝，err = %v", err)
	}
}

// TestRevealCaptureOnlyRecent 覆盖 RevealCapture 仅对最近路径调用 revealCaptureOS，
// 越权路径不得触发系统定位。
func TestRevealCaptureOnlyRecent(t *testing.T) {
	dir := t.TempDir()
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, nil, nil)
	calls := stubRevealCapture(t)
	a, _, _ := captureTestApp(t, dir)

	res, err := a.CaptureScreenshot()
	if err != nil {
		t.Fatalf("CaptureScreenshot: %v", err)
	}
	if err := a.RevealCapture(res.Path); err != nil {
		t.Fatalf("RevealCapture(最近): %v", err)
	}
	if len(*calls) != 1 || !samePath((*calls)[0], res.Path) {
		t.Fatalf("最近路径应触发一次定位，calls=%v", *calls)
	}
	// 越权路径不得调用。
	before := len(*calls)
	if err := a.RevealCapture(filepath.Join(dir, "nope.png")); !errors.Is(err, errCaptureResultUnavailable) {
		t.Fatalf("越权路径应拒绝，err = %v", err)
	}
	if len(*calls) != before {
		t.Fatalf("越权路径不应调用系统定位，calls=%v", *calls)
	}
}

// TestPushRecentCaptureBounded 覆盖预览授权列表：最新在前、去重、有界截断。
func TestPushRecentCaptureBounded(t *testing.T) {
	var list []string
	// 依次记录多个结果，最新应排在最前。
	list = pushRecentCapture(list, `C:\a\1.png`)
	list = pushRecentCapture(list, `C:\a\2.png`)
	if len(list) != 2 || list[0] != `C:\a\2.png` || list[1] != `C:\a\1.png` {
		t.Fatalf("最新应在前: %v", list)
	}
	// 重复路径去重且提到最前。
	list = pushRecentCapture(list, `C:\a\1.png`)
	if len(list) != 2 || list[0] != `C:\a\1.png` {
		t.Fatalf("重复路径应去重并置顶: %v", list)
	}
	// 超过上限则截断，且仍只保留最新 maxRecentCapturePaths 条。
	for i := 0; i < maxRecentCapturePaths+5; i++ {
		list = pushRecentCapture(list, fmt.Sprintf(`C:\a\extra-%d.png`, i))
	}
	if len(list) != maxRecentCapturePaths {
		t.Fatalf("应截断到 %d 条，got %d", maxRecentCapturePaths, len(list))
	}
	if list[0] != fmt.Sprintf(`C:\a\extra-%d.png`, maxRecentCapturePaths+4) {
		t.Fatalf("截断后仍应最新在前: %q", list[0])
	}
}

// 截图成功进入原生全屏浮层后必须保持隐藏：主窗全程不被显示/缩放，直到前端浮层
// 挂载完成调 CaptureEditorReady 才显示「原生窗」——主窗始终不受影响（消除闪缩）。
func TestScreenshotFlowWaitsForEditorReadyBeforeShow(t *testing.T) {
	dir := t.TempDir()
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, nil, nil)
	a, _, _ := captureTestApp(t, dir)
	a.ctx = context.Background()
	a.opts.Config.Capture.HideWindow = true
	a.setWindowHidden(false)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor

	var mu sync.Mutex
	var shows int
	windowShow = func(context.Context) { mu.Lock(); shows++; mu.Unlock() }
	windowHide = func(context.Context) {}
	windowMaximise = func(context.Context) {}

	if err := a.CaptureScreenshotRegion(); err != nil {
		t.Fatalf("CaptureScreenshotRegion: %v", err)
	}
	waitState(t, a, CaptureStateOverlay, 3*time.Second)

	a.mu.Lock()
	snap := a.editorWindow
	a.mu.Unlock()
	if snap == nil || !snap.overlay {
		t.Fatalf("应记录整屏浮层快照: %+v", snap)
	}
	if fake.rect != (editorRect{X: 0, Y: 0, W: 1920, H: 1080}) {
		t.Fatalf("浮层几何应为整虚拟屏: %+v", fake.rect)
	}

	mu.Lock()
	if shows != 0 {
		mu.Unlock()
		t.Fatalf("前端未就绪不得显示主窗: show=%d", shows)
	}
	mu.Unlock()
	if fake.opened != 1 {
		t.Fatalf("进入浮层应打开原生窗口: %d", fake.opened)
	}
	if fake.showed != 0 {
		t.Fatalf("ready 前原生窗不得显示: %d", fake.showed)
	}

	a.CaptureEditorReady()
	if fake.showed != 1 {
		t.Fatalf("ready 后原生窗应显示一次: %d", fake.showed)
	}
	mu.Lock()
	got := shows
	mu.Unlock()
	if got != 0 {
		t.Fatalf("原生窗显示不得连带显示主窗: show=%d", got)
	}

	a.captureMu.Lock()
	var seq uint64
	if a.pendingOverlay != nil {
		seq = a.pendingOverlay.seq
	}
	a.captureMu.Unlock()
	if seq != 0 {
		_ = a.CancelScreenshotOverlay(seq)
	}
	// 取消预览（非 attach）：原生窗关闭，主窗全程未显示、未缩放。
	if fake.closed != 1 {
		t.Fatalf("取消预览应关闭原生窗: %d", fake.closed)
	}
	mu.Lock()
	got = shows
	mu.Unlock()
	if got != 0 {
		t.Fatalf("取消预览不得显示主窗: show=%d", got)
	}
}
