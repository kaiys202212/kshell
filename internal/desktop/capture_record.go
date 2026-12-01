package desktop

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// errCaptureNotRecording / errCaptureNotSelecting 是停止/取消入口的状态错误。
var (
	errCaptureNotRecording = errors.New("err.capture.not_recording")
	errCaptureNotSelecting = errors.New("err.capture.not_selecting")
)

// 注入点：单测替换框选/停止条/编码器，避免真弹原生窗口与真实 LZW 编码。
var (
	captureSelectRegion = capture.SelectRegion
	newStopBar          = capture.NewStopBar
	newRegionBorder     = capture.NewRegionBorder
	newGifWriter        = func(w io.Writer, width, height int, opts capture.GifOptions) (gifWriter, error) {
		return capture.NewGifWriter(w, width, height, opts)
	}
)

// gifWriter 是录制编码器的测试接缝：生产实现为 *capture.GifWriter。
type gifWriter interface {
	AddFrame(img *image.RGBA, at time.Time) error
	Close(endAt time.Time) error
}

// screenshotCommitHook 是测试注入点（nil = 无）：在区域截图 commitScreenshotSelection
// 前调用，用于确定性复现「选区已确认、提交前取消」的竞态；生产路径恒为 nil。
var screenshotCommitHook func()

// gifStatsHook 是测试注入点（nil = 无）：finishGif 判定成功前调用，参数为本案录制
// 会话（此时采集/编码 goroutine 均已 join，可安全读统计字段）。生产路径恒为 nil。
var gifStatsHook func(rec *gifRecording)

// gifRecording 是一次录制会话的运行时状态。
type gifRecording struct {
	cfg     config.CaptureConfig
	region  capture.Rect
	started time.Time
	limit   time.Duration

	bar      capture.StopBar
	border   capture.RegionBorder
	stopCh   chan struct{}
	done     chan struct{}
	stopOnce sync.Once
	// shutdown 标记退出中止（区别于手动/超时停止）：中止时即使已编码出帧也删除
	// .part、不发成功结果。
	shutdown atomic.Bool
	// stopAt 记录首次停止请求时间（手动或超时一致），作为媒体结束时间下界，
	// 不取 drain 完成时间，避免收尾耗时被计进 GIF 时长。
	stopAt time.Time

	outPath  string
	partPath string
	file     *os.File

	// 统计字段只在采集 goroutine join 之后由收尾者读取，写入方为采集/编码 goroutine。
	frames  int
	dropped int
	// 丢帧分项：诊断「为什么丢」——调度跳过槽位 / 抓帧失败 / 编码背压替换旧帧。
	// 均由采集 goroutine 写、join 后收尾者读；dropped 恒等于三者之和（对外只报总和）。
	missedSlots   int
	captureErrors int
	backpressure  int
	first         *image.RGBA // 已缩放的首帧（剪贴板 PNG 用）
	width         int
	height        int

	errMu sync.Mutex
	err   error

	// restoreWindow 恢复主窗（录制全程保持隐藏，收尾时调用；nil 表示无需恢复）。
	restoreWindow func()
	// restoreVisible 记录预览关闭后是否恢复主窗可见（见 gifSelectFlow 的说明）。
	restoreVisible bool
}

// fail 记录首个错误（并发安全；后续错误不覆盖首个）。
func (r *gifRecording) fail(err error) {
	r.errMu.Lock()
	if r.err == nil && err != nil {
		r.err = err
	}
	r.errMu.Unlock()
}

func (r *gifRecording) failure() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.err
}

// CaptureGifRegion 异步启动框选 → 录制；立即返回，进度经 capture:status 推送。
func (a *App) CaptureGifRegion() error {
	if !capture.Supported {
		return capture.ErrUnsupported
	}
	cfg := a.snapshot().Config.Capture
	if !cfg.Enabled {
		return errCaptureDisabled
	}
	ctx, err := a.beginCaptureSelection()
	if err != nil {
		return err
	}
	go a.gifSelectFlow(ctx, cfg)
	return nil
}

// beginCaptureSelection 原子抢占 selecting 并登记本轮取消句柄，避免状态事件
// 已发出但 cancel 尚未装配的入口竞态。
func (a *App) beginCaptureSelection() (context.Context, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a.captureMu.Lock()
	if a.captureState != "" && a.captureState != CaptureStateIdle {
		a.captureMu.Unlock()
		cancel()
		return nil, errCaptureBusy
	}
	a.captureState = CaptureStateSelecting
	a.selectionCtx = ctx
	a.selectionCancel = cancel
	a.selectionCanceled = false
	a.captureMu.Unlock()
	a.emitCaptureStatus()
	return ctx, nil
}

// CancelCaptureSelection 取消当前框选；状态保持 selecting，直到 selector 退出。
func (a *App) CancelCaptureSelection() error {
	a.captureMu.Lock()
	if a.captureState != CaptureStateSelecting {
		a.captureMu.Unlock()
		return errCaptureNotSelecting
	}
	a.selectionCanceled = true
	cancel := a.selectionCancel
	a.captureMu.Unlock()
	if cancel != nil {
		cancel()
	} else {
		// 兼容极早期/手工装配状态；正常入口一定存在 selectionCancel。
		capture.CancelSelectRegion()
	}
	return nil
}

// CancelGifRegion 保留旧绑定名，行为委托给通用框选取消入口。
func (a *App) CancelGifRegion() error {
	return a.CancelCaptureSelection()
}

// StopGifRecording 请求停止录制；收尾异步完成，结果经 capture:done 推送。
func (a *App) StopGifRecording() error {
	// 检查与转移必须同一个临界区：超时自动停与手动停并发时，若先解锁再置
	// Finalizing，finishGif 可能已把状态复位成 idle，随后这里又写成 Finalizing
	// 且无人再复位 → 此后所有抓取都 err.busy（只能重启恢复）。
	a.captureMu.Lock()
	rec := a.gif
	if rec == nil || a.captureState != CaptureStateRecording {
		a.captureMu.Unlock()
		return errCaptureNotRecording
	}
	a.captureState = CaptureStateFinalizing
	a.captureMu.Unlock()
	a.emitCaptureStatus()
	a.requestGifStop(rec)
	return nil
}

// requestGifStop 记录首次停止时间并关闭 stopCh；手动停止与超时停止共用，
// 由 stopOnce 保证 stopAt 只写一次、close(stopCh) 只执行一次。
func (a *App) requestGifStop(rec *gifRecording) {
	rec.stopOnce.Do(func() {
		rec.stopAt = captureNow()
		close(rec.stopCh)
	})
}

// requestGifStopTimeout 是达到时长上限时的停止入口：先 recording → finalizing
// （与手动停止同语义，前端在收尾期间按 finalizing 禁用入口），再请求停止。
// 状态转移与 StopGifRecording 同样在单个临界区内完成，避免与 finishGif 的
// idle 复位互相覆盖。
func (a *App) requestGifStopTimeout(rec *gifRecording) {
	a.captureMu.Lock()
	advanced := a.gif == rec && a.captureState == CaptureStateRecording
	if advanced {
		a.captureState = CaptureStateFinalizing
	}
	a.captureMu.Unlock()
	// 先落地状态再锁外推送（Emit 不得持锁，前端可能同步回调绑定方法）。
	if advanced {
		a.emitCaptureStatus()
	}
	a.requestGifStop(rec)
}

// abortCaptureOnShutdown 在退出时收口抓取：框选直接取消、录制放弃并删除 .part
// （按设计默认：退出不做收尾，避免拖慢 Shutdown）。
func (a *App) abortCaptureOnShutdown() {
	a.captureMu.Lock()
	state, rec := a.captureState, a.gif
	a.captureMu.Unlock()
	switch state {
	case CaptureStateSelecting:
		_ = a.CancelCaptureSelection()
	case CaptureStateEditing:
		// 退出时正处于编辑浮窗：恢复主窗原状，避免下次启动窗口卡在小尺寸。
		a.exitCaptureEditorWindow()
	case CaptureStateGifPreview:
		// 退出时正处于 GIF 预览浮窗：恢复主窗原状（文件已落盘，无需删除）。
		a.exitCaptureEditorWindow()
	case CaptureStateRecording, CaptureStateFinalizing:
		if rec == nil {
			return
		}
		rec.shutdown.Store(true)
		rec.fail(errors.New("err.capture.aborted"))
		a.requestGifStop(rec)
		select {
		case <-rec.done:
		case <-time.After(time.Second):
		}
	}
}

// onGifHotkey 是录制热键回调：idle 开始、框选中取消、录制中停止。
func (a *App) onGifHotkey() {
	switch a.currentCaptureState() {
	case CaptureStateIdle:
		if err := a.CaptureGifRegion(); err != nil {
			log.Printf("热键开始录制失败: %v", err)
			a.reportCaptureError("gif", err)
		}
	case CaptureStateSelecting:
		_ = a.CancelGifRegion()
	case CaptureStateRecording:
		_ = a.StopGifRecording()
	default:
		// 其它状态（含截图编辑页）不打断用户：明确回报忙碌，而不是静默吞掉。
		log.Printf("录制热键被忽略：当前状态 %s", a.currentCaptureState())
		a.reportCaptureError("gif", errCaptureBusy)
	}
}

// gifSelectFlow 隐藏主窗 → 框选 → 启动录制。
// 配置了 hide_window 时主窗保持隐藏到录制收尾（设计决策 8「入口隐藏」），避免
// 录进 kshell 自身；成功时恢复动作移交 finishGif，失败/取消则由本函数 defer
// 恢复（浮窗前的失败/取消视为「放弃这次抓取」，有意把主窗还给用户）。
// 默认不隐藏：允许用户自愿把可见的 kshell 窗口录进画面。
func (a *App) gifSelectFlow(ctx context.Context, cfg config.CaptureConfig) {
	// restoreVisible 记录预览关闭/复制（非 attach）后是否恢复主窗可见：
	// 只有「未配置抓取前隐藏」且录制开始时主窗可见，才恢复；为录制隐藏过的主窗
	// 保持隐藏，只有 attach 才主动显示（由 exitCaptureEditorWindowAfterDeliver 决定）。
	// 托盘热键录制的窗口本来就隐藏，不能把它唤到前台。
	a.mu.Lock()
	restoreVisible := !a.windowHidden && !cfg.HideWindow
	a.mu.Unlock()
	restore := a.hideForCapture(cfg)
	finished := false
	defer func() {
		if !finished {
			// 先恢复本轮窗口再释放状态，旧会话的收尾不会落进新会话。
			restore()
			a.finishCaptureSelection(ctx)
		}
	}()

	if ctx.Err() != nil || !a.captureSelectionCurrent(ctx) {
		return
	}
	sys := captureSystem()
	ms, err := sys.Monitors()
	if err != nil {
		a.abortGif(err)
		return
	}
	initial := capture.Rect{}
	if pos, perr := sys.CursorPosition(); perr == nil {
		if mon, ok := capture.MonitorAt(ms, pos); ok {
			initial = mon.Bounds
		}
	}
	if initial.Empty() && len(ms) > 0 {
		initial = ms[0].Bounds
	}
	if initial.Empty() {
		a.abortGif(fmt.Errorf("%w|没有可录制的显示器", capture.ErrNoMonitor))
		return
	}

	region, ok, err := captureSelectRegion(ctx, initial, applang.T("overlay.capture_hint"))
	// selector 返回后、创建任何录制产物前，同时核对取消信号和会话身份。
	if ctx.Err() != nil || !a.captureSelectionCurrent(ctx) {
		return
	}
	if err != nil {
		a.abortGif(err)
		return
	}
	if !ok || region.Empty() {
		return
	}
	if err := a.startGifRecording(ctx, cfg, region, ms, restore, restoreVisible); err != nil {
		// 提交回滚时 ctx.Err 可能尚未落地，用户取消必须静默；其它真实错误照常通知。
		if errors.Is(err, context.Canceled) || a.captureSelectionCanceled() {
			return
		}
		if ctx.Err() == nil && a.captureSelectionCurrent(ctx) {
			a.abortGif(err)
		}
		return
	}
	finished = true // 隐藏状态转交给录制会话，由 finishGif 恢复
}

func (a *App) captureSelectionCurrent(ctx context.Context) bool {
	a.captureMu.Lock()
	defer a.captureMu.Unlock()
	return a.captureState == CaptureStateSelecting && a.selectionCtx == ctx
}

func (a *App) captureSelectionCanceled() bool {
	a.captureMu.Lock()
	defer a.captureMu.Unlock()
	return a.selectionCanceled
}

func (a *App) finishCaptureSelection(ctx context.Context) {
	a.captureMu.Lock()
	if a.captureState != CaptureStateSelecting || a.selectionCtx != ctx {
		a.captureMu.Unlock()
		return
	}
	cancel := a.selectionCancel
	a.captureState = CaptureStateIdle
	a.selectionCtx = nil
	a.selectionCancel = nil
	a.selectionCanceled = false
	a.captureMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.emitCaptureStatus()
}

// abortGif 记录并通知失败；状态由 gifSelectFlow 在窗口恢复后统一收口。
func (a *App) abortGif(err error) {
	log.Printf("GIF 录制失败: %v", err)
	a.reportCaptureError("gif", err)
}

// CaptureScreenshotRegion 异步启动框选 → 区域截图；立即返回，结果经
// capture:done / capture:error 推送。入口校验与录制一致，复用可取消框选。
func (a *App) CaptureScreenshotRegion() error {
	if !capture.Supported {
		return capture.ErrUnsupported
	}
	cfg := a.snapshot().Config.Capture
	if !cfg.Enabled {
		return errCaptureDisabled
	}
	ctx, err := a.beginCaptureSelection()
	if err != nil {
		return err
	}
	go a.screenshotSelectFlow(ctx, cfg)
	return nil
}

// screenshotSelectFlow 隐藏主窗 → 框选 → 精确抓图 → 进入编辑态。配置了
// hide_window 时主窗保持隐藏到抓帧完成（与录制同策略），避免截进 kshell 自身；
// 默认不隐藏。抓帧成功后先恢复主窗再发布 editing：编辑器渲染在主窗内，窗口
// 不可见时用户看不到任何东西。取消/抓图失败发生在浮窗之前，恢复函数直接把
// 主窗还给用户（此时还没有 copy/attach 去向可选）。
// 取消保持 selecting 直到 selector 退出，由 finishCaptureSelection 收口；
// 抓图失败按既有失败出口报告并回 idle。
func (a *App) screenshotSelectFlow(ctx context.Context, cfg config.CaptureConfig) {
	// 进入截图前记录主窗原状（隐藏/最大化/矩形），供离开编辑器时恢复。
	windowSnap := a.captureWindowState()
	// 快照 hidden 是「收尾后是否保持隐藏」：配置了「抓取前隐藏」时，即使主窗原本
	// 可见也算作为截图藏起来——copy/取消后保持隐藏，只有 attach 才主动显示。
	if cfg.HideWindow {
		windowSnap.hidden = true
	}
	restore := a.hideForCapture(cfg)
	restored := false
	doRestore := func() {
		if restored {
			return
		}
		restored = true
		restore()
	}
	committed := false
	editing := false
	enteredEditor := false
	defer func() {
		// 已进入浮窗：可见性与几何由 exitCaptureEditorWindow 按快照恢复，
		// 这里不能再 show（会打断「隐藏待前端就绪」的状态）。
		if !enteredEditor {
			doRestore()
		}
		switch {
		case editing:
			// 状态已由 beginScreenshotEdit 落到 editing，这里不再改状态。
		case committed:
			a.setCaptureState(CaptureStateIdle)
		default:
			a.finishCaptureSelection(ctx)
		}
	}()

	if ctx.Err() != nil || !a.captureSelectionCurrent(ctx) {
		return
	}
	sys := captureSystem()
	ms, err := sys.Monitors()
	if err != nil {
		a.abortScreenshot(err)
		return
	}
	initial := capture.Rect{}
	if pos, perr := sys.CursorPosition(); perr == nil {
		if mon, ok := capture.MonitorAt(ms, pos); ok {
			initial = mon.Bounds
		}
	}
	if initial.Empty() && len(ms) > 0 {
		initial = ms[0].Bounds
	}
	if initial.Empty() {
		a.abortScreenshot(fmt.Errorf("%w|没有可抓取的显示器", capture.ErrNoMonitor))
		return
	}

	region, ok, err := captureSelectRegion(ctx, initial, applang.T("overlay.capture_hint"))
	// selector 返回后、抓图前，同时核对取消信号和会话身份。
	if ctx.Err() != nil || !a.captureSelectionCurrent(ctx) {
		return
	}
	if err != nil {
		a.abortScreenshot(err)
		return
	}
	if !ok || region.Empty() {
		return
	}
	// 提交：selecting → capturing。必须在抓图完成前完成状态转移，且不得调用
	// finishCaptureSelection（它会把状态提前改回 idle，破坏抓取中状态）。
	if screenshotCommitHook != nil {
		screenshotCommitHook()
	}
	if !a.commitScreenshotSelection(ctx) {
		return
	}
	committed = true
	pngBytes, img, err := a.grabScreenshot(cfg, region)
	if err != nil {
		// 提交窗口内的取消已由 commit 静默吞掉；此处只报告真实错误。
		a.abortScreenshot(err)
		return
	}
	// 主窗保持隐藏进入浮窗：先定位，等前端渲染完成（CaptureEditorReady）才显示，
	// 避免用户在最大化等旧几何上看到「闪一下变小」。进入失败时回退全屏 overlay。
	enteredEditor = a.enterCaptureEditorWindow(windowSnap, img.Bounds().Dx(), img.Bounds().Dy(), region)
	if !enteredEditor {
		doRestore()
	}
	a.beginScreenshotEdit(pngBytes, img.Bounds().Dx(), img.Bounds().Dy())
	editing = true
}

// commitScreenshotSelection 在 captureMu 内把框选会话提交为抓取中：校验取消
// 与身份后切换 capturing 并清空 selection 句柄，锁外推送状态。返回 false 表示
// 提交前用户已取消，调用方应静默收口。
func (a *App) commitScreenshotSelection(ctx context.Context) bool {
	a.captureMu.Lock()
	if ctx.Err() != nil || a.selectionCanceled || a.captureState != CaptureStateSelecting || a.selectionCtx != ctx {
		a.captureMu.Unlock()
		return false
	}
	cancel := a.selectionCancel
	a.captureState = CaptureStateCapturing
	a.selectionCtx = nil
	a.selectionCancel = nil
	a.selectionCanceled = false
	a.captureMu.Unlock()
	// 提交后框选会话已结束，锁外释放其 ctx 子资源（不再被 finishCaptureSelection 接管）。
	if cancel != nil {
		cancel()
	}
	a.emitCaptureStatus()
	return true
}

// abortScreenshot 记录并通知区域截图失败；状态由 screenshotSelectFlow 在
// 窗口恢复后统一收口。
func (a *App) abortScreenshot(err error) {
	log.Printf("区域截图失败: %v", err)
	a.reportCaptureError("screenshot", err)
}

// startGifRecording 建立文件/编码器/停止条并启动采集循环。
// restore 移交录制会话负责（成功时由 finishGif 调用）；失败路径由
// gifSelectFlow 的 defer 统一恢复，此处不回滚，避免重复恢复。
func (a *App) startGifRecording(ctx context.Context, cfg config.CaptureConfig, region capture.Rect, ms []capture.Monitor, restore func(), restoreVisible bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !a.captureSelectionCurrent(ctx) {
		return context.Canceled
	}
	dir := a.captureDir(cfg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("err.capture.output_dir_unwritable|%s", err.Error())
	}
	ts := captureNow()
	rec := &gifRecording{
		cfg:           cfg,
		region:        region,
		started:       ts,
		limit:         time.Duration(cfg.GIF.MaxSeconds) * time.Second,
		stopCh:        make(chan struct{}),
		done:          make(chan struct{}),
		outPath:            filepath.Join(dir, "rec-"+ts.Format("20060102-150405.000")+".gif"),
		restoreWindow:      restore,
		restoreVisible:     restoreVisible,
	}
	rec.partPath = rec.outPath + ".part"

	f, err := os.Create(rec.partPath)
	if err != nil {
		return fmt.Errorf("err.capture.save_failed|%s", err.Error())
	}
	rec.file = f

	dw, dh := capture.FitSize(region.W, region.H, cfg.GIF.MaxWidth)
	w, err := newGifWriter(f, dw, dh, capture.GifOptions{Loop: cfg.GIF.Loop, Colors: cfg.GIF.Colors})
	if err != nil {
		f.Close()
		_ = os.Remove(rec.partPath)
		return err
	}
	rec.width, rec.height = dw, dh

	// 停止条：置于选区外沿；尺寸随显示器缩放。
	scale := 1.0
	work := capture.UnionMonitors(ms)
	if mon, ok := capture.MonitorAt(ms, image.Pt(region.X+region.W/2, region.Y+region.H/2)); ok {
		if mon.Scale > 0 {
			scale = mon.Scale
		}
		// 夹紧边界必须用选区所在显示器的工作区（排除任务栏），而非虚拟桌面
		// 并集——后者含任务栏与屏间空隙，选区贴底时会把停止条压到任务栏后面。
		if !mon.WorkArea.Empty() {
			work = mon.WorkArea
		} else if !mon.Bounds.Empty() {
			work = mon.Bounds
		}
	}
	size := capture.Rect{W: int(200 * scale), H: int(44 * scale)}
	barRect := capture.PlaceStopBarIn(region, work, size)
	log.Printf("停止条定位 region=%+v work=%+v size=%+v bar=%+v", region, work, size, barRect)
	if bar, berr := newStopBar(capture.StopBarOptions{
		Rect:      barRect,
		StartedAt: rec.started,
		Limit:     rec.limit,
		OnStop:    func() { _ = a.StopGifRecording() },
	}); berr == nil {
		rec.bar = bar
	} else {
		log.Printf("停止条创建失败（仍可用热键/托盘停止）: %v", berr)
	}

	// 常驻边框：选区外沿描边，录制全程可见；环带在选区之外，不会入镜。
	// 创建失败只影响视觉提示，不阻断录制。
	thickness := int(4 * scale) // 100% 缩放约 4px，随 DPI 放大
	if thickness < 2 {
		thickness = 2
	}
	if bd, err := newRegionBorder(capture.RegionBorderOptions{
		Region:    region,
		Thickness: thickness,
	}); err == nil {
		rec.border = bd
	} else {
		log.Printf("录制边框创建失败（不影响录制）: %v", err)
	}

	a.captureMu.Lock()
	if ctx.Err() != nil || a.selectionCanceled || a.captureState != CaptureStateSelecting || a.selectionCtx != ctx {
		a.captureMu.Unlock()
		// 取消发生在 selector 返回之后、recording 提交之前：撤掉已准备的资源，
		// 不启动采集循环，也不能留下 .part、剪贴板或 capture:done。
		_ = w.Close(captureNow())
		_ = f.Close()
		if rec.bar != nil {
			rec.bar.Close()
		}
		if rec.border != nil {
			rec.border.Close()
		}
		_ = os.Remove(rec.partPath)
		if err := ctx.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	a.gif = rec
	a.captureState = CaptureStateRecording
	a.selectionCtx = nil
	a.selectionCancel = nil
	a.captureMu.Unlock()
	a.emitCaptureStatus()

	go a.runGifLoop(rec, w)
	return nil
}

// runGifLoop 是有界录制管线：采集 goroutine 按绝对槽位抓帧并投递到容量 1 队列，
// 编码 goroutine 串行编码（去重/量化/LZW），两者通过 stopCh 停止；本函数是唯一
// 收尾者——join 采集、drain 最新帧、以 max(stopAt,lastAcceptedAt) 结束媒体时间轴，
// 再关闭文件、重命名、写剪贴板并推送结果。编码耗时不再阻塞抓帧，落后时只保留
// 最新帧（背压丢帧计入 Dropped）。
func (a *App) runGifLoop(rec *gifRecording, writer gifWriter) {
	defer close(rec.done)
	fps := rec.cfg.GIF.FPS
	if fps <= 0 {
		fps = config.DefaultGIFPS
	}
	interval := time.Second / time.Duration(fps)

	sys := captureSystem()
	barRect := capture.Rect{}
	if rec.bar != nil {
		barRect = rec.bar.Rect()
	}

	frames := make(chan recordFrame, 1)
	collectDone := make(chan struct{})
	var encErr error
	// lastAccepted 由采集 goroutine 写、join 后由收尾者读，无需锁。
	lastAccepted := rec.started

	go func() {
		defer close(collectDone)
		defer close(frames)
		next := rec.started
		seq := uint64(0)
		consecutiveFail := 0
		limit := rec.started.Add(rec.limit)

		for {
			select {
			case <-rec.stopCh:
				return
			default:
			}
			now := captureNow()
			if !now.Before(limit) {
				a.requestGifStopTimeout(rec)
				return
			}
			// 抓帧/编码落后时跳过已过期槽位，累计 missedSlots，保持绝对时间轴对齐。
			if missed := dueSlot(next, now, interval); missed > 0 {
				rec.missedSlots += missed
				rec.dropped += missed
				next = next.Add(time.Duration(missed) * interval)
			}
			if now.Before(next) {
				// 未到下一槽：睡眠到槽位或提前被 stop 唤醒。
				timer := time.NewTimer(next.Sub(now))
				select {
				case <-rec.stopCh:
					timer.Stop()
					return
				case <-timer.C:
				}
				continue
			}
			frame, err := sys.Capture(rec.region, rec.cfg.IncludeCursor)
			if err != nil {
				consecutiveFail++
				rec.captureErrors++
				rec.dropped++
				if consecutiveFail > 3 {
					rec.fail(err)
					a.requestGifStop(rec)
					return
				}
				next = next.Add(interval)
				continue
			}
			consecutiveFail = 0
			maskStopBar(frame.Image, rec.region, barRect)
			img := frame.Image
			if img.Bounds().Dx() != rec.width || img.Bounds().Dy() != rec.height {
				img = capture.Downscale(img, rec.width, rec.height)
			}
			if rec.first == nil {
				rec.first = img
			}
			at := frame.CapturedAt
			if at.IsZero() {
				at = now
			}
			seq++
			if offerLatest(frames, recordFrame{img: img, capturedAt: at, seq: seq}) {
				rec.backpressure++
				rec.dropped++
			}
			lastAccepted = at
			next = next.Add(interval)
		}
	}()

	// 编码 goroutine：串行消费最新帧，落后时由 offerLatest 丢弃旧帧。
	for f := range frames {
		if werr := writer.AddFrame(f.img, f.capturedAt); werr != nil {
			rec.fail(werr)
			a.requestGifStop(rec)
			// 停止采集后继续 drain，避免采集方阻塞在投递上。
			for range frames {
			}
			break
		}
		rec.frames++
	}
	<-collectDone

	// 媒体结束时间下界取停止请求时刻，绝不取 drain 完成时间；若最后一帧
	// 时间戳晚于停止请求（停止前刚投递），则以最后一帧结束时间收尾。
	endAt := rec.stopAt
	if endAt.IsZero() {
		endAt = captureNow()
	}
	if lastAccepted.After(endAt) {
		endAt = lastAccepted
	}
	encErr = writer.Close(endAt)
	_ = rec.file.Close()
	rec.fail(encErr)
	a.finishGif(rec)
}

// maskStopBar 在停止条与选区相交时把该区域涂黑（WDA 不支持时的兜底，保证不入镜）。
func maskStopBar(img *image.RGBA, region, bar capture.Rect) {
	if bar.Empty() {
		return
	}
	// 换算到帧内坐标（帧与选区 1:1）。
	x0 := bar.X - region.X
	y0 := bar.Y - region.Y
	x1 := x0 + bar.W
	y1 := y0 + bar.H
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > region.W {
		x1 = region.W
	}
	if y1 > region.H {
		y1 = region.H
	}
	if x1 <= x0 || y1 <= y0 {
		return
	}
	for y := y0; y < y1; y++ {
		row := img.Pix[y*img.Stride:]
		for x := x0; x < x1; x++ {
			i := x * 4
			row[i], row[i+1], row[i+2], row[i+3] = 0, 0, 0, 255
		}
	}
}

// captureOverlayCloseTimeout 是收尾时等待覆盖层关闭的上限。
const captureOverlayCloseTimeout = 500 * time.Millisecond

// closeOverlayBounded 有界关闭录制覆盖层（停止条/边框）：Close 会等窗口消息循环
// 退出，消息泵异常时会永久阻塞。超时后放弃等待并记日志——预览浮窗是 topmost，
// 会盖住残留窗口，用户的后续操作不受影响。
func closeOverlayBounded(name string, closeFn func()) {
	done := make(chan struct{})
	go func() {
		closeFn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(captureOverlayCloseTimeout):
		log.Printf("%s 关闭超时，放弃等待（窗口可能残留）", name)
	}
}

// finishGif 收尾：关闭停止条、重命名、剪贴板、通知、状态复位。
// 主窗保持隐藏到预览就绪：成功进入预览浮窗后由 CaptureEditorReady / 兜底定时器显示，
// 提前恢复会让用户在旧几何（最大化）上看到「闪一下变小」；失败/中止路径由 defer 恢复。
func (a *App) finishGif(rec *gifRecording) {
	restoreWindow := func() {
		if rec.restoreWindow != nil {
			rec.restoreWindow()
			rec.restoreWindow = nil
		}
	}
	// 成功进入预览浮窗时状态应停在 gifpreview，其余（失败/中止）恢复主窗并收口回 idle。
	enteredPreview := false
	defer func() {
		if !enteredPreview {
			restoreWindow()
			a.setCaptureState(CaptureStateIdle)
		}
	}()
	// 覆盖层收尾有界：停止条 Close 会等消息循环退出，异常时可能永久阻塞。
	// 不能让它挡在主窗恢复/进入预览之前（否则应用像消失），超时就放弃等待。
	if rec.bar != nil {
		closeOverlayBounded("停止条", rec.bar.Close)
	}
	if rec.border != nil {
		closeOverlayBounded("录制边框", rec.border.Close)
	}
	a.captureMu.Lock()
	a.gif = nil
	a.captureMu.Unlock()

	// 测试接缝：此时两个 goroutine 均已 join，统计字段可安全读取。
	if gifStatsHook != nil {
		gifStatsHook(rec)
	}

	if rec.failure() != nil || rec.frames == 0 || rec.shutdown.Load() {
		_ = os.Remove(rec.partPath)
		err := rec.failure()
		if err == nil {
			err = errors.New("err.capture.nothing_recorded")
		}
		log.Printf("GIF 录制中止: %v", err)
		a.reportCaptureError("gif", err)
		return
	}
	if err := os.Rename(rec.partPath, rec.outPath); err != nil {
		_ = os.Remove(rec.partPath)
		a.reportCaptureError("gif", fmt.Errorf("err.capture.save_failed|%s", err.Error()))
		return
	}

	res := CaptureResult{
		Kind:       "gif",
		Path:       rec.outPath,
		Width:      rec.width,
		Height:     rec.height,
		Frames:     rec.frames,
		Dropped:    rec.dropped,
		DurationMs: captureNow().Sub(rec.started).Milliseconds(),
	}
	if fi, err := os.Stat(rec.outPath); err == nil {
		res.Bytes = fi.Size()
	}

	log.Printf("GIF 录制完成 %dx%d 帧=%d 丢帧=%d（跳过槽位=%d 抓帧失败=%d 背压=%d）耗时=%dms 字节=%d 路径=%q",
		res.Width, res.Height, res.Frames, res.Dropped,
		rec.missedSlots, rec.captureErrors, rec.backpressure,
		res.DurationMs, res.Bytes, res.Path)

	// 成功：不立即写剪贴板/发 done/toast，改为进入预览浮窗等待用户选择去向。
	// 先校验结果路径契约（授权 ReadCaptureData 预览与后续落盘一致性），失败按失败收口。
	if err := a.validateCaptureResultPath(res); err != nil {
		log.Printf("GIF 结果路径校验失败: %v", err)
		a.reportCaptureError("gif", err)
		return
	}
	if a.enterGifPreview(res, rec.region, rec.restoreVisible) {
		enteredPreview = true
	}
}
