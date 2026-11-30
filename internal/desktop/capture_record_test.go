//go:build windows

package desktop

import (
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// closeSignalStopBar 在关闭时发信号，用于确定「提交回滚清理已发生」。
type closeSignalStopBar struct {
	fakeStopBar
	once   sync.Once
	closed chan struct{}
}

func (b *closeSignalStopBar) Close() {
	b.fakeStopBar.Close()
	b.once.Do(func() { close(b.closed) })
}

// firstFrameCapturer 在第一帧采集时发信号，证明是否启动了采集循环。
type firstFrameCapturer struct {
	fakeCapturer
	once  sync.Once
	first chan struct{}
}

func (f *firstFrameCapturer) Capture(r capture.Rect, includeCursor bool) (*capture.Frame, error) {
	f.once.Do(func() { close(f.first) })
	return f.fakeCapturer.Capture(r, includeCursor)
}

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
	captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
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

// 选区贴底、显示器带任务栏（WorkArea 比 Bounds 矮）时，停止条必须完整落在
// 工作区内，不能压进任务栏——这是线上「录制中看不到停止条」的回归用例。
func TestGifStopBarClampedIntoWorkArea(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	region := capture.Rect{X: 20, Y: 20, W: 320, H: 220} // 底边 240
	work := capture.Rect{X: 0, Y: 0, W: 400, H: 260}     // 任务栏占底部 40
	ms := []capture.Monitor{{ID: "mon-0", Bounds: capture.Rect{X: 0, Y: 0, W: 400, H: 300}, WorkArea: work, Primary: true, Scale: 1}}

	origSel, origBar, origBorder, origClip, origToast := captureSelectRegion, newStopBar, newRegionBorder, clipboardWrite, captureToast
	origSys := captureSystem
	captureSelectRegion = func(context.Context, capture.Rect, string) (capture.Rect, bool, error) {
		return region, true, nil
	}
	newStopBar = func(opts capture.StopBarOptions) (capture.StopBar, error) {
		bar.rect = opts.Rect
		return bar, nil
	}
	newRegionBorder = func(opts capture.RegionBorderOptions) (capture.RegionBorder, error) {
		border.region = opts.Region
		return border, nil
	}
	captureSystem = func() capture.Capturer {
		return fakeCapturer{monitors: ms, pos: image.Pt(25, 25)}
	}
	clipboardWrite = func(ClipboardBundle) error { return nil }
	captureToast = func(string, string) error { return nil }
	t.Cleanup(func() {
		captureSelectRegion, newStopBar, newRegionBorder, clipboardWrite, captureToast = origSel, origBar, origBorder, origClip, origToast
		captureSystem = origSys
	})

	a := recordTestApp(t, dir)
	if err := a.CaptureGifRegion(); err != nil {
		t.Fatalf("CaptureGifRegion: %v", err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	// 停止条几何在进入 recording 前已确定。
	if bar.rect.Empty() {
		t.Fatal("停止条未创建")
	}
	if bar.rect.Y < work.Y || bar.rect.Bottom() > work.Bottom() ||
		bar.rect.X < work.X || bar.rect.Right() > work.Right() {
		t.Fatalf("停止条越出工作区: bar=%+v work=%+v", bar.rect, work)
	}
	_ = a.StopGifRecording()
	waitState(t, a, CaptureStateIdle, 3*time.Second)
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

func TestCaptureGifRegionEmitsSelectingBeforeSelector(t *testing.T) {
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	stubRecordDeps(t, nil, false, bar, border)
	entered := make(chan struct{})
	release := make(chan struct{})
	captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
		close(entered)
		<-release
		return capture.Rect{}, false, nil
	}
	a := recordTestApp(t, t.TempDir())
	status := make(chan CaptureSettingsView, 1)
	a.opts.Emit = func(name string, data ...any) {
		if name != "capture:status" || len(data) == 0 {
			return
		}
		if view, ok := data[0].(CaptureSettingsView); ok && view.State == CaptureStateSelecting {
			select {
			case status <- view:
			default:
			}
		}
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("录制未进入阻塞框选")
	}
	select {
	case <-status:
	case <-time.After(500 * time.Millisecond):
		close(release)
		waitState(t, a, CaptureStateIdle, 2*time.Second)
		t.Fatal("框选已阻塞，但未先收到 selecting 状态事件")
	}
	close(release)
	waitState(t, a, CaptureStateIdle, 2*time.Second)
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

func TestCancelCaptureSelectionImmediatelyAfterEntry(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	bundle := stubRecordDeps(t, nil, false, bar, border)
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		<-release
		return capture.Rect{}, false, nil
	}
	a := recordTestApp(t, dir)
	var mu sync.Mutex
	doneEvents := 0
	a.opts.Emit = func(name string, data ...any) {
		if name == "capture:done" {
			mu.Lock()
			doneEvents++
			mu.Unlock()
		}
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("未进入框选")
	}
	if err := a.CancelCaptureSelection(); err != nil {
		close(release)
		t.Fatalf("CancelCaptureSelection: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("框选上下文未取消")
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		close(release)
		t.Fatalf("selector 退出前状态 = %s, want selecting", got)
	}
	if err := a.CancelGifRegion(); err != nil {
		close(release)
		t.Fatalf("兼容取消入口应可重复调用: %v", err)
	}
	close(release)
	waitState(t, a, CaptureStateIdle, 2*time.Second)

	mu.Lock()
	gotDone := doneEvents
	mu.Unlock()
	if gotDone != 0 || len(bundle.Files) != 0 {
		t.Fatalf("取消不应产出结果: done=%d clipboard=%v", gotDone, bundle.Files)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".gif") || strings.HasSuffix(f.Name(), ".part") {
			t.Fatalf("取消不应生成文件: %s", f.Name())
		}
	}
}

func TestCancelCaptureSelectionAfterSelectorBeforeRecording(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	bundle := stubRecordDeps(t, nil, true, bar, border)
	barEntered := make(chan struct{})
	releaseBar := make(chan struct{})
	newStopBar = func(opts capture.StopBarOptions) (capture.StopBar, error) {
		bar.rect = opts.Rect
		close(barEntered)
		<-releaseBar
		return bar, nil
	}
	a := recordTestApp(t, dir)
	var mu sync.Mutex
	doneEvents := 0
	a.opts.Emit = func(name string, data ...any) {
		if name == "capture:done" {
			mu.Lock()
			doneEvents++
			mu.Unlock()
		}
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-barEntered:
	case <-time.After(2 * time.Second):
		close(releaseBar)
		t.Fatal("selector 返回后未进入录制准备")
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		close(releaseBar)
		t.Fatalf("录制提交前状态 = %s, want selecting", got)
	}
	if err := a.CancelCaptureSelection(); err != nil {
		close(releaseBar)
		t.Fatalf("CancelCaptureSelection: %v", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		close(releaseBar)
		t.Fatalf("取消后准备阶段状态 = %s, want selecting", got)
	}
	close(releaseBar)
	waitState(t, a, CaptureStateIdle, 2*time.Second)

	mu.Lock()
	gotDone := doneEvents
	mu.Unlock()
	if gotDone != 0 || len(bundle.Files) != 0 {
		t.Fatalf("取消不应产出结果: done=%d clipboard=%v", gotDone, bundle.Files)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".gif") || strings.HasSuffix(f.Name(), ".part") {
			t.Fatalf("取消不应生成文件: %s", f.Name())
		}
	}
}

func TestCancelCaptureSelectionBlocksRecordingCommit(t *testing.T) {
	dir := t.TempDir()
	bar := &closeSignalStopBar{closed: make(chan struct{})}
	border := &fakeRegionBorder{}
	bundle := stubRecordDeps(t, nil, true, &bar.fakeStopBar, border)

	barEntered := make(chan struct{})
	releaseBar := make(chan struct{})
	newStopBar = func(opts capture.StopBarOptions) (capture.StopBar, error) {
		bar.rect = opts.Rect
		close(barEntered)
		<-releaseBar
		return bar, nil
	}
	firstFrame := &firstFrameCapturer{
		fakeCapturer: fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)},
		first:        make(chan struct{}),
	}
	captureSystem = func() capture.Capturer { return firstFrame }

	a := recordTestApp(t, dir)
	var statusMu sync.Mutex
	statuses := make(chan string, 16)
	doneEvents := 0
	errorEvents := 0
	toastEvents := 0
	a.opts.Emit = func(name string, data ...any) {
		switch name {
		case "capture:status":
			if len(data) > 0 {
				if view, ok := data[0].(CaptureSettingsView); ok {
					select {
					case statuses <- view.State:
					default:
					}
				}
			}
		case "capture:error":
			statusMu.Lock()
			errorEvents++
			statusMu.Unlock()
		case "capture:done":
			statusMu.Lock()
			doneEvents++
			statusMu.Unlock()
		}
	}
	captureToast = func(title, body string) error {
		statusMu.Lock()
		toastEvents++
		statusMu.Unlock()
		return nil
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-barEntered:
	case <-time.After(2 * time.Second):
		close(releaseBar)
		t.Fatal("未进入录制资源准备")
	}

	// 卡住真正的 context cancel，复现 CancelCaptureSelection 已释放 captureMu
	// 但 cancel() 尚未执行时，录制提交恰好拿锁的窗口。
	a.captureMu.Lock()
	origCancel := a.selectionCancel
	cancelInvoked := make(chan struct{}, 2)
	releaseCancel := make(chan struct{})
	a.selectionCancel = func() {
		cancelInvoked <- struct{}{}
		<-releaseCancel
		origCancel()
	}
	a.captureMu.Unlock()

	cancelDone := make(chan error, 1)
	go func() { cancelDone <- a.CancelCaptureSelection() }()
	select {
	case <-cancelInvoked:
	case <-time.After(2 * time.Second):
		close(releaseBar)
		close(releaseCancel)
		t.Fatal("CancelCaptureSelection 未进入 cancel 调用")
	}

	// 取消已通过状态校验、但 cancel 尚未执行；此时放行录制资源准备。
	close(releaseBar)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	committed := false
	rolledBack := false
waitOutcome:
	for {
		select {
		case state := <-statuses:
			if state == CaptureStateRecording {
				committed = true
				break waitOutcome
			}
		case <-bar.closed:
			rolledBack = true
			break waitOutcome
		case <-firstFrame.first:
			committed = true
			break waitOutcome
		case <-timer.C:
			close(releaseCancel)
			<-cancelDone
			t.Fatal("等待录制提交/回滚结果超时")
		}
	}

	// finishCaptureSelection 会再次调用 cancel；等到这次调用才能确定
	// gifSelectFlow 已越过错误处理，此时错误通知断言不再受放行时序影响。
	select {
	case <-cancelInvoked:
	case <-time.After(2 * time.Second):
		close(releaseCancel)
		<-cancelDone
		t.Fatal("gifSelectFlow 未完成取消收尾")
	}
	close(releaseCancel)
	select {
	case err := <-cancelDone:
		if err != nil {
			t.Fatalf("CancelCaptureSelection: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CancelCaptureSelection 未返回")
	}
	if committed {
		_ = a.StopGifRecording()
	}
	waitState(t, a, CaptureStateIdle, 3*time.Second)

	statusMu.Lock()
	gotDone := doneEvents
	gotErrors := errorEvents
	gotToasts := toastEvents
	statusMu.Unlock()
	select {
	case <-firstFrame.first:
		if !committed {
			t.Fatal("取消成功后采集循环仍被启动")
		}
	default:
	}
	files, _ := os.ReadDir(dir)
	if committed || !rolledBack {
		t.Fatalf("取消已返回但录制已提交: committed=%v rolledBack=%v files=%v clipboard=%v done=%d",
			committed, rolledBack, files, bundle.Files, gotDone)
	}
	if gotErrors != 0 || gotToasts != 0 {
		t.Fatalf("用户取消不应通知错误: capture:error=%d toast=%d", gotErrors, gotToasts)
	}
	if gotDone != 0 || len(bundle.Files) != 0 {
		t.Fatalf("取消不应产出结果: done=%d clipboard=%v", gotDone, bundle.Files)
	}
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

// stubGifWriter 是 gifWriter 测试接缝：可选让 AddFrame 阻塞，用于制造编码滞后；
// 记录 Close 次数与结束时间，验证收尾恰好一次且媒体结束时间取停止请求时刻。
type stubGifWriter struct {
	addEntered chan struct{}
	addRelease chan struct{}

	mu     sync.Mutex
	adds   int
	closes int
	endAt  time.Time
}

func (s *stubGifWriter) AddFrame(_ *image.RGBA, _ time.Time) error {
	s.mu.Lock()
	s.adds++
	s.mu.Unlock()
	if s.addEntered != nil {
		select {
		case s.addEntered <- struct{}{}:
		default:
		}
	}
	if s.addRelease != nil {
		<-s.addRelease
	}
	return nil
}

func (s *stubGifWriter) Close(endAt time.Time) error {
	s.mu.Lock()
	s.closes++
	s.endAt = endAt
	s.mu.Unlock()
	return nil
}

func (s *stubGifWriter) counts() (adds, closes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adds, s.closes
}

func stubGifWriterFactory(t *testing.T, w gifWriter) {
	t.Helper()
	orig := newGifWriter
	newGifWriter = func(io.Writer, int, int, capture.GifOptions) (gifWriter, error) { return w, nil }
	t.Cleanup(func() { newGifWriter = orig })
}

// TestGifManualStopAndTimeout 覆盖手动停止与超时停止并发：Close、Rename、
// clipboardWrite、capture:done 均最多一次，且不留 .part。
func TestGifManualStopAndTimeout(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	border := &fakeRegionBorder{}
	stubRecordDeps(t, nil, true, bar, border)
	writer := &stubGifWriter{}
	stubGifWriterFactory(t, writer)
	a := recordTestApp(t, dir)
	// 上限很短，让超时与手动停止都能在一个窗口内触发（本用例验证二者并发时
	// 只收尾一次）。慢机上首帧编码可能迟于 1s 而超时先赢，此时手动停止返回
	// not_recording 属预期，下方容忍该错误——断言的是收尾次数，不是谁先赢。
	a.opts.Config.Capture.GIF.MaxSeconds = 1

	var mu sync.Mutex
	doneEvents, errEvents, clipEvents := 0, 0, 0
	origClip := clipboardWrite
	clipboardWrite = func(ClipboardBundle) error {
		mu.Lock()
		clipEvents++
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { clipboardWrite = origClip })
	a.opts.Emit = func(name string, _ ...any) {
		switch name {
		case "capture:done":
			mu.Lock()
			doneEvents++
			mu.Unlock()
		case "capture:error":
			mu.Lock()
			errEvents++
			mu.Unlock()
		}
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	// 等首帧编码启动后立即手动停止。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if adds, _ := writer.counts(); adds > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 超时可能已先触发并进入收尾：此时手动停止返回 not_recording 属预期，
	// 用例断言的是「收尾恰好一次」而非谁先赢，故只容忍该错误。
	if err := a.StopGifRecording(); err != nil && !errors.Is(err, errCaptureNotRecording) {
		t.Fatalf("StopGifRecording: %v", err)
	}
	waitState(t, a, CaptureStateIdle, 4*time.Second)

	adds, closes := writer.counts()
	if adds == 0 {
		t.Fatal("应至少编码一帧")
	}
	if closes != 1 {
		t.Fatalf("writer Close 次数 = %d, want 1", closes)
	}
	mu.Lock()
	gotDone, gotErr, gotClip := doneEvents, errEvents, clipEvents
	mu.Unlock()
	if gotDone != 1 {
		t.Fatalf("capture:done 次数 = %d, want 1", gotDone)
	}
	if gotErr != 0 {
		t.Fatalf("成功停止不应有 capture:error，got %d", gotErr)
	}
	if gotClip != 1 {
		t.Fatalf("clipboardWrite 次数 = %d, want 1", gotClip)
	}
	files, _ := os.ReadDir(dir)
	gifCount := 0
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") {
			t.Fatalf("残留 .part: %s", f.Name())
		}
		if strings.HasSuffix(f.Name(), ".gif") {
			gifCount++
		}
	}
	if gifCount != 1 {
		t.Fatalf("GIF 文件数 = %d, want 1（files=%v）", gifCount, files)
	}
}

// TestGifStopTail 覆盖「停止时编码被阻塞」：媒体结束时间仍取停止请求时刻，
// 不取 drain 完成时间；且收尾只 Close 一次。
func TestGifStopTail(t *testing.T) {
	dir := t.TempDir()
	bar := &fakeStopBar{}
	stubRecordDeps(t, nil, true, bar, &fakeRegionBorder{})
	writer := &stubGifWriter{
		addEntered: make(chan struct{}, 4),
		addRelease: make(chan struct{}),
	}
	stubGifWriterFactory(t, writer)
	a := recordTestApp(t, dir)
	a.opts.Config.Capture.GIF.MaxSeconds = 30 // 避免超时干扰

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	// 等编码进入阻塞的 AddFrame。
	select {
	case <-writer.addEntered:
	case <-time.After(2 * time.Second):
		close(writer.addRelease)
		t.Fatal("编码未进入阻塞 AddFrame")
	}

	stopRequested := time.Now()
	if err := a.StopGifRecording(); err != nil {
		t.Fatalf("StopGifRecording: %v", err)
	}
	// 停止后人为让编码继续阻塞一段时间，媒体结束时间不得随之后移。
	time.Sleep(150 * time.Millisecond)
	close(writer.addRelease)
	waitState(t, a, CaptureStateIdle, 4*time.Second)

	_, closes := writer.counts()
	if closes != 1 {
		t.Fatalf("writer Close 次数 = %d, want 1", closes)
	}
	writer.mu.Lock()
	endAt := writer.endAt
	writer.mu.Unlock()
	// endAt 应贴近停止请求时刻（±100ms），且明显早于 drain 完成后的当前时刻。
	if endAt.Before(stopRequested.Add(-100 * time.Millisecond)) {
		t.Fatalf("结束时间早于停止请求：endAt=%v stop=%v", endAt, stopRequested)
	}
	if endAt.After(stopRequested.Add(100 * time.Millisecond)) {
		t.Fatalf("结束时间应取停止请求时刻而非 drain 完成：endAt=%v stop=%v", endAt, stopRequested)
	}
	files, _ := os.ReadDir(dir)
	gifCount := 0
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") {
			t.Fatalf("残留 .part: %s", f.Name())
		}
		if strings.HasSuffix(f.Name(), ".gif") {
			gifCount++
		}
	}
	if gifCount != 1 {
		t.Fatalf("GIF 文件数 = %d, want 1（files=%v）", gifCount, files)
	}
}

// failingCapturer 每 every 次抓帧返回一次错误（其余成功），用于制造「抓帧失败」
// 这一类丢帧且不触发连续失败上限。
type failingCapturer struct {
	fakeCapturer
	every int
	calls int
}

func (f *failingCapturer) Capture(r capture.Rect, includeCursor bool) (*capture.Frame, error) {
	f.calls++
	if f.every > 0 && f.calls%f.every == 0 {
		return nil, errors.New("capture failed")
	}
	return f.fakeCapturer.Capture(r, includeCursor)
}

// slowGifWriter 每帧编码固定耗时，配合高帧率制造编码背压（队列容量 1 被替换）。
type slowGifWriter struct {
	delay  time.Duration
	mu     sync.Mutex
	adds   int
	closes int
}

func (s *slowGifWriter) AddFrame(*image.RGBA, time.Time) error {
	s.mu.Lock()
	s.adds++
	s.mu.Unlock()
	time.Sleep(s.delay)
	return nil
}

func (s *slowGifWriter) Close(time.Time) error {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
	return nil
}

// gifStats 是录制统计快照（不复制含锁的 gifRecording）。
type gifStats struct {
	frames, dropped            int
	missedSlots, captureErrors int
	backpressure               int
}

// snapshotGifStats 只读采集/编码 goroutine join 之后可用的统计字段。
func snapshotGifStats(rec *gifRecording) gifStats {
	return gifStats{
		frames:        rec.frames,
		dropped:       rec.dropped,
		missedSlots:   rec.missedSlots,
		captureErrors: rec.captureErrors,
		backpressure:  rec.backpressure,
	}
}

// TestGifDropAccounting 验证三类丢帧分别计数且总和恒等于对外 Dropped：
// 跳过槽位（missedSlots）、抓帧失败（captureErrors）、编码背压（backpressure）。
func TestGifDropAccounting(t *testing.T) {
	dir := t.TempDir()
	stubRecordDeps(t, nil, true, &fakeStopBar{}, &fakeRegionBorder{})
	// 覆盖 capturer：每 4 次抓帧失败 1 次（< 连续 3 次上限，不会中止）。
	captureSystem = func() capture.Capturer {
		return &failingCapturer{
			fakeCapturer: fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)},
			every:        4,
		}
	}
	writer := &slowGifWriter{delay: 80 * time.Millisecond}
	stubGifWriterFactory(t, writer)

	var stats *gifStats
	origHook := gifStatsHook
	gifStatsHook = func(rec *gifRecording) {
		s := snapshotGifStats(rec)
		stats = &s
	}
	t.Cleanup(func() { gifStatsHook = origHook })

	a := recordTestApp(t, dir)
	a.opts.Config.Capture.GIF.FPS = 50 // 20ms 槽位，编码 80ms/帧 → 必然背压
	a.opts.Config.Capture.GIF.MaxSeconds = 30

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateRecording, 2*time.Second)
	time.Sleep(600 * time.Millisecond)
	if err := a.StopGifRecording(); err != nil && !errors.Is(err, errCaptureNotRecording) {
		t.Fatalf("StopGifRecording: %v", err)
	}
	waitState(t, a, CaptureStateIdle, 4*time.Second)

	if stats == nil {
		t.Fatal("未拿到录制统计（gifStatsHook 未触发）")
	}
	if stats.frames == 0 {
		t.Fatal("应至少编码一帧")
	}
	if stats.captureErrors == 0 {
		t.Fatalf("应记录抓帧失败丢帧，got %d", stats.captureErrors)
	}
	if stats.backpressure == 0 {
		t.Fatalf("编码慢于采集应产生背压丢帧，got %d", stats.backpressure)
	}
	if sum := stats.missedSlots + stats.captureErrors + stats.backpressure; sum != stats.dropped {
		t.Fatalf("三类之和 = %d 与 dropped = %d 不一致（missed=%d captureErr=%d bp=%d）",
			sum, stats.dropped, stats.missedSlots, stats.captureErrors, stats.backpressure)
	}
}

// TestGifTimeoutEntersFinalizing 验证超时自动停止也经过 finalizing，与手动停止
// 状态序列一致（前端在收尾期间按 finalizing 禁用入口）。
func TestGifTimeoutEntersFinalizing(t *testing.T) {
	dir := t.TempDir()
	stubRecordDeps(t, nil, true, &fakeStopBar{}, &fakeRegionBorder{})
	a := recordTestApp(t, dir)
	a.opts.Config.Capture.GIF.MaxSeconds = 1

	var mu sync.Mutex
	var states []string
	a.opts.Emit = func(name string, data ...any) {
		if name != "capture:status" || len(data) == 0 {
			return
		}
		if v, ok := data[0].(CaptureSettingsView); ok {
			mu.Lock()
			states = append(states, v.State)
			mu.Unlock()
		}
	}

	if err := a.CaptureGifRegion(); err != nil {
		t.Fatal(err)
	}
	waitState(t, a, CaptureStateIdle, 6*time.Second)

	mu.Lock()
	defer mu.Unlock()
	sawFinalizing := false
	for _, s := range states {
		if s == CaptureStateFinalizing {
			sawFinalizing = true
		}
	}
	if !sawFinalizing {
		t.Fatalf("超时停止应推送 finalizing，实际状态序列 = %v", states)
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
