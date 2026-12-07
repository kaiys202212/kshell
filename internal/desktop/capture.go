package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// 抓取状态机取值：截图/录制/收尾互斥，前端按 state 禁用入口。
const (
	CaptureStateIdle       = "idle"
	CaptureStateCapturing  = "capturing"
	CaptureStateSelecting  = "selecting"
	CaptureStateRecording  = "recording"
	CaptureStateFinalizing = "finalizing"
	// CaptureStateOverlay：全屏快照已抓到、浮层待确认，等待
	// GetScreenshotOverlay/CommitScreenshotOverlay/CancelScreenshotOverlay。
	// 此状态下不落盘、不写剪贴板，也没有任何产物路径。
	CaptureStateOverlay = "overlay"
	// CaptureStateGifPreview：录制已落盘，主窗改造为预览浮窗，等待用户选择
	// 添加到输入框 / 仅复制 / 关闭。此状态下剪贴板尚未写入。
	CaptureStateGifPreview = "gifpreview"
)

// 结果去向：决定 capture:done 之后前端是否把产物加成 hub 输入框附件。
// attach 与 copy 的产物与剪贴板行为完全一致，唯一区别是事件里的 Deliver 字段。
const (
	DeliverAttach = "attach"
	DeliverCopy   = "copy"
	// DeliverSave 只落盘到输出目录（仍写剪贴板），不触发主窗显示。
	DeliverSave = "save"
)

// validDeliver 校验去向取值（空值用于整屏直出等无预览场景，不在此列）。
func validDeliver(deliver string) bool {
	return deliver == DeliverAttach || deliver == DeliverCopy || deliver == DeliverSave
}

// 抓取相关稳定错误 key（前端 translateBackend 翻译）。
var (
	errCaptureDisabled          = errors.New("err.capture.disabled")
	errCaptureBusy              = errors.New("err.capture.busy")
	errCaptureResultUnavailable = errors.New("err.capture.result_unavailable")
	// 浮层相关：pending 已失效（被新截图覆盖/已取消）或提交内容非法。
	// key 沿用 edit_* 以复用既有本地化文案。
	errCaptureOverlayExpired      = errors.New("err.capture.edit_expired")
	errCaptureOverlayInvalidImage = errors.New("err.capture.edit_invalid_image")
	// deliver 取值非法（前端只应发 attach/copy/save）。
	errCaptureDeliverInvalid = errors.New("err.capture.deliver_invalid")
)

// revealCaptureOS 是 RevealCapture 的系统定位接缝（单测替换，避免真开资源管理器）。
var revealCaptureOS = revealInOS

// validateCaptureResultPath 校验并规范化 res.Path：非空绝对路径且是存在的可读
// 文件，成功时把 res.Path 改为规范化的绝对路径。不推送事件、不记录最近结果。
func validateCaptureResultPath(res *CaptureResult) error {
	raw := strings.TrimSpace(res.Path)
	if raw == "" {
		return errCaptureResultUnavailable
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return fmt.Errorf("%w|%v", errCaptureResultUnavailable, err)
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		return fmt.Errorf("%w|产物不是可读文件", errCaptureResultUnavailable)
	}
	res.Path = filepath.Clean(abs)
	return nil
}

// validateCaptureResultPath 方法包装（供收尾链路调用）。
func (a *App) validateCaptureResultPath(res CaptureResult) error {
	r := res
	return validateCaptureResultPath(&r)
}

// emitCaptureDone 是成功结果的统一出口：校验 Path 为非空绝对路径且是存在的
// 可读文件，规范化后记录为「最近结果」再推送 capture:done。任何成功路径
//（截图同步 API、编辑器提交、GIF 预览提交）都必须经此，保证前端拿到的 Path 一定
// 可读且可授权预览/定位；校验失败不得再发成功事件。
func (a *App) emitCaptureDone(res CaptureResult) error {
	if err := validateCaptureResultPath(&res); err != nil {
		return err
	}
	a.captureMu.Lock()
	a.lastCapturePath = res.Path
	a.recentCapturePaths = pushRecentCapture(a.recentCapturePaths, res.Path)
	a.captureMu.Unlock()
	a.Emit("capture:done", res)
	return nil
}

// maxRecentCapturePaths 是有界预览授权窗口的大小：够覆盖 hub 待发送 chip 的常见数量，
// 又不至于无限累积内存。
const maxRecentCapturePaths = 32

// pushRecentCapture 把 path 放到有界列表最前（去重、最新在前、超限截断）。
func pushRecentCapture(list []string, path string) []string {
	next := make([]string, 0, len(list)+1)
	next = append(next, path)
	for _, p := range list {
		if !samePath(p, path) && len(next) < maxRecentCapturePaths {
			next = append(next, p)
		}
	}
	return next
}

// resolveRecentCapture 校验 path 是否在最近成功结果集内并返回真实路径。
// 授权判据是词法 Clean + Abs 后与该集合中的某项完全一致（放行最近若干次产物，
// 以支持多附件 chip 的逐条预览）；resolveRealPath 只用于把路径归一化为实际落点
//（Windows junction / Unix 符号链接落点），不作为额外授权条件。
func (a *App) resolveRecentCapture(path string) (string, error) {
	req := strings.TrimSpace(path)
	if req == "" {
		return "", errCaptureResultUnavailable
	}
	a.captureMu.Lock()
	recents := a.recentCapturePaths
	a.captureMu.Unlock()
	if len(recents) == 0 {
		return "", errCaptureResultUnavailable
	}
	cleaned := filepath.Clean(req)
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", errCaptureResultUnavailable
	}
	authorized := false
	for _, r := range recents {
		if samePath(abs, r) {
			authorized = true
			break
		}
	}
	if !authorized {
		return "", errCaptureResultUnavailable
	}
	resolved, err := resolveRealPath(abs)
	if err != nil {
		return "", errCaptureResultUnavailable
	}
	// 落点归一后仍须非目录：junction 指向目录时按不可用拒绝。
	fi, err := os.Stat(resolved)
	if err != nil || fi.IsDir() {
		return "", errCaptureResultUnavailable
	}
	return resolved, nil
}

// ReadCaptureData 读取最近一次成功抓取结果（PNG/GIF）供预览；仅授权最近结果，
// 复用 readFileBytesLimited 与 MIME 推断（20MiB 上限）。
func (a *App) ReadCaptureData(path string) (FileBytes, error) {
	resolved, err := a.resolveRecentCapture(path)
	if err != nil {
		return FileBytes{}, err
	}
	return readFileBytesLimited(resolved, maxPreviewBytes)
}

// RevealCapture 在系统文件管理器中定位最近一次成功抓取结果。
func (a *App) RevealCapture(path string) error {
	resolved, err := a.resolveRecentCapture(path)
	if err != nil {
		return err
	}
	return revealCaptureOS(resolved, false)
}

// CaptureResult 是截图/录制的产出摘要（路径、尺寸、字节与耗时）。
type CaptureResult struct {
	Kind       string `json:"Kind"` // screenshot | gif
	Path       string `json:"Path"`
	Bytes      int64  `json:"Bytes"`
	Width      int    `json:"Width"`
	Height     int    `json:"Height"`
	Frames     int    `json:"Frames"`
	Dropped    int    `json:"Dropped"`
	DurationMs int64  `json:"DurationMs"`
	Copied     bool   `json:"Copied"`
	// Deliver 是结果去向（attach|copy，空=无预览场景），仅 capture:done 事件携带。
	Deliver string `json:"Deliver"`
}

// GifSettingsView / CaptureSettingsView 是设置页展示形态（只读）。
type GifSettingsView struct {
	FPS        int  `json:"FPS"`
	MaxSeconds int  `json:"MaxSeconds"`
	MaxWidth   int  `json:"MaxWidth"`
	Colors     int  `json:"Colors"`
	Loop       bool `json:"Loop"`
}

type CaptureSettingsView struct {
	Supported          bool            `json:"Supported"`
	Enabled            bool            `json:"Enabled"`
	ScreenshotHotkey   string          `json:"ScreenshotHotkey"`
	GIFHotkey          string          `json:"GIFHotkey"`
	ToggleWindowHotkey string          `json:"ToggleWindowHotkey"`
	IncludeCursor      bool            `json:"IncludeCursor"`
	HideWindow         bool            `json:"HideWindow"`
	SaveScreenshots    bool            `json:"SaveScreenshots"`
	OutputDir          string          `json:"OutputDir"`
	EffectiveOutputDir string          `json:"EffectiveOutputDir"`
	GIF                GifSettingsView `json:"GIF"`
	HotkeyStatus       []HotkeyStatus  `json:"HotkeyStatus"`
	State              string          `json:"State"`
}

// CaptureSettingsInput 是设置页提交形态（与 View 的只读字段分离）。
type CaptureSettingsInput struct {
	Enabled            bool            `json:"Enabled"`
	ScreenshotHotkey   string          `json:"ScreenshotHotkey"`
	GIFHotkey          string          `json:"GIFHotkey"`
	ToggleWindowHotkey string          `json:"ToggleWindowHotkey"`
	IncludeCursor      bool            `json:"IncludeCursor"`
	HideWindow         bool            `json:"HideWindow"`
	SaveScreenshots    bool            `json:"SaveScreenshots"`
	OutputDir          string          `json:"OutputDir"`
	GIF                GifSettingsView `json:"GIF"`
}

// 依赖注入点：单测替换系统抓取/剪贴板/通知/时钟，不打真实屏幕与剪贴板。
var (
	captureSystem  = capture.System
	clipboardWrite = writeClipboardBundle
	captureToast   = showAgentToast
	captureNow     = time.Now
)

// captureDir 解析产物目录：配置优先，其次 ~/.kshell/captures；两者皆空时用临时目录。
func (a *App) captureDir(cfg config.CaptureConfig) string {
	if dir := cfg.OutputDir; dir != "" {
		return dir
	}
	if dir := a.snapshot().Layout.Captures; dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "kshell-captures")
}

// hideForCapture 按配置隐藏主窗并等待窗口消失，返回恢复函数。
// 只有 hide_window=true 才隐藏（未配置时直接返回 no-op）；主窗原本就是隐藏状态
// （托盘/热键场景）时保持隐藏，不产生闪动。
// 返回的恢复函数无条件 windowShow：它只用于「浮窗前」的取消/失败出口，此时用户
// 还没做出 copy/attach 选择，把主窗还回去是有意行为。浮窗收尾的可见性由
// exitCaptureEditorWindowAfterDeliver 按去向决定。
// 仅依赖跨平台的 windowHide/windowShow 与窗口隐藏标记，故与截图/录制实现一起
// 放在通用文件，避免 !windows 构建缺失实现。
func (a *App) hideForCapture(cfg config.CaptureConfig) func() {
	noop := func() {}
	if !cfg.HideWindow {
		return noop
	}
	a.mu.Lock()
	ctx := a.ctx
	hidden := a.windowHidden
	a.mu.Unlock()
	if ctx == nil || hidden {
		return noop
	}
	windowHide(ctx)
	a.setWindowHidden(true)
	if cfg.HideDelayMs > 0 {
		time.Sleep(time.Duration(cfg.HideDelayMs) * time.Millisecond)
	}
	return func() {
		windowShow(ctx)
		a.setWindowHidden(false)
	}
}

// encodePNGBestSpeed 用最低压缩级别编码：截图追求出图速度，体积不是瓶颈。
func encodePNGBestSpeed(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// setCaptureState 更新状态并推送 capture:status（入口未打开时也推，便于恢复后立即正确）。
func (a *App) setCaptureState(state string) {
	a.captureMu.Lock()
	a.captureState = state
	a.captureMu.Unlock()
	a.emitCaptureStatus()
}

func (a *App) currentCaptureState() string {
	a.captureMu.Lock()
	defer a.captureMu.Unlock()
	if a.captureState == "" {
		return CaptureStateIdle
	}
	return a.captureState
}

// beginCapture 抢占状态机：仅 idle → 目标状态；其它状态返回 errCaptureBusy。
func (a *App) beginCapture(target string) error {
	a.captureMu.Lock()
	if a.captureState != "" && a.captureState != CaptureStateIdle {
		a.captureMu.Unlock()
		return errCaptureBusy
	}
	a.captureState = target
	a.captureMu.Unlock()
	// 状态先落地再推送，且不得持锁调用 Emit（前端可能同步回调绑定方法）。
	a.emitCaptureStatus()
	return nil
}

func (a *App) emitCaptureStatus() {
	if !capture.Supported {
		return
	}
	a.Emit("capture:status", a.GetCaptureSettings())
}

// CaptureScreenshot 截图并进入剪贴板（绑定方法；失败返回稳定 key）。
func (a *App) CaptureScreenshot() (CaptureResult, error) {
	if !capture.Supported {
		return CaptureResult{}, capture.ErrUnsupported
	}
	cfg := a.snapshot().Config.Capture
	if !cfg.Enabled {
		return CaptureResult{}, errCaptureDisabled
	}
	if err := a.beginCapture(CaptureStateCapturing); err != nil {
		return CaptureResult{}, err
	}
	defer a.setCaptureState(CaptureStateIdle)
	return a.captureScreenshot(cfg)
}

// GetCaptureSettings 返回设置页/状态事件使用的只读视图。
func (a *App) GetCaptureSettings() CaptureSettingsView {
	cfg := a.snapshot().Config.Capture
	view := CaptureSettingsView{
		Supported:          capture.Supported,
		Enabled:            cfg.Enabled,
		ScreenshotHotkey:   cfg.ScreenshotHotkey,
		GIFHotkey:          cfg.GIFHotkey,
		ToggleWindowHotkey: cfg.ToggleWindowHotkey,
		IncludeCursor:      cfg.IncludeCursor,
		HideWindow:         cfg.HideWindow,
		SaveScreenshots:    cfg.SaveScreenshots,
		OutputDir:          cfg.OutputDir,
		EffectiveOutputDir: a.captureDir(cfg),
		GIF: GifSettingsView{
			FPS:        cfg.GIF.FPS,
			MaxSeconds: cfg.GIF.MaxSeconds,
			MaxWidth:   cfg.GIF.MaxWidth,
			Colors:     cfg.GIF.Colors,
			Loop:       cfg.GIF.Loop,
		},
		HotkeyStatus: HotkeyStatuses(),
		State:        a.currentCaptureState(),
	}
	return view
}

// SetCaptureSettings 校验并持久化热键/抓取参数，立即重注册热键（无需重启）。
func (a *App) SetCaptureSettings(in CaptureSettingsInput) error {
	if !capture.Supported {
		return capture.ErrUnsupported
	}
	log.Printf("保存抓取设置：截图热键=%q 录制热键=%q 显隐热键=%q 启用=%v 目录=%q 帧率=%d 上限=%ds",
		in.ScreenshotHotkey, in.GIFHotkey, in.ToggleWindowHotkey, in.Enabled, in.OutputDir, in.GIF.FPS, in.GIF.MaxSeconds)
	cfg := config.CaptureConfig{
		Enabled:            in.Enabled,
		ScreenshotHotkey:   in.ScreenshotHotkey,
		GIFHotkey:          in.GIFHotkey,
		ToggleWindowHotkey: in.ToggleWindowHotkey,
		IncludeCursor:      in.IncludeCursor,
		HideWindow:         in.HideWindow,
		SaveScreenshots:    in.SaveScreenshots,
		OutputDir:          in.OutputDir,
		GIF: config.GifConfig{
			FPS:        in.GIF.FPS,
			MaxSeconds: in.GIF.MaxSeconds,
			MaxWidth:   in.GIF.MaxWidth,
			Colors:     in.GIF.Colors,
			Loop:       in.GIF.Loop,
		},
	}.MarkAllSet()
	// 保存路径拒绝非法/重复热键；载入路径才静默回落默认。
	if err := cfg.ValidateHotkeys(); err != nil {
		log.Printf("抓取热键校验失败：%v", err)
		return err
	}
	cfg = cfg.Resolved()
	if err := ensureDirWritable(a.captureDir(cfg)); err != nil {
		log.Printf("抓取输出目录不可写：%v", err)
		return err
	}
	if err := a.saveConfig(func(c *config.Config) { c.Capture = cfg }); err != nil {
		log.Printf("抓取配置保存失败：%v", err)
		return err
	}
	a.applyCaptureHotkeys()
	// 开关变化要立刻反映到托盘菜单与前端状态；热键线程未起时也能刷新。
	refreshTrayTextFn()
	a.emitCaptureStatus()
	log.Printf("抓取设置已保存并触发热键重注册：截图=%q 录制=%q 显隐=%q 启用=%v",
		cfg.ScreenshotHotkey, cfg.GIFHotkey, cfg.ToggleWindowHotkey, cfg.Enabled)
	return nil
}

// OpenCapturesDir 在资源管理器中打开产物目录（不存在则先创建）。
func (a *App) OpenCapturesDir() error {
	if !capture.Supported {
		return capture.ErrUnsupported
	}
	dir := a.captureDir(a.snapshot().Config.Capture)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return revealInOS(dir, true)
}

// ensureDirWritable 创建目录并做一次临时文件写入探测。
func ensureDirWritable(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("err.capture.output_dir_unwritable|" + err.Error())
	}
	f, err := os.CreateTemp(dir, ".capture-check-*")
	if err != nil {
		return errors.New("err.capture.output_dir_unwritable|" + err.Error())
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// applyCaptureHotkeys 按当前配置重注册系统热键（GIF 动作在录制上线后加入）。
func (a *App) applyCaptureHotkeys() {
	if !capture.Supported {
		return
	}
	cfg := a.snapshot().Config.Capture
	specs := []HotkeySpec{{
		Action: HotkeyActionToggleWindow,
		Combo:  cfg.ToggleWindowHotkey,
		Fn:     a.toggleMainWindow,
	}}
	if cfg.Enabled {
		specs = append(specs,
			HotkeySpec{
				Action: HotkeyActionScreenshot,
				Combo:  cfg.ScreenshotHotkey,
				Fn:     a.onScreenshotHotkey,
			},
			HotkeySpec{
				Action: HotkeyActionGIF,
				Combo:  cfg.GIFHotkey,
				Fn:     a.onGifHotkey,
			},
		)
	}
	ApplyHotkeys(specs)
}

// startCapture 在 Startup 装配：状态事件钩子 + 首轮热键注册。
func (a *App) startCapture() {
	if !capture.Supported {
		return
	}
	hotkeyStatusChanged = a.emitCaptureStatus
	if a.snapshot().Config.Capture.ResetHotkeys {
		log.Printf("抓取热键配置非法或重复，已回落默认值")
	}
	a.cleanupStaleParts()
	a.applyCaptureHotkeys()
}

// cleanupStaleParts 清理上次异常退出遗留的 *.gif.part（超过 24h 才删，
// 避免误删用户正在用其它工具处理的临时文件）。
func (a *App) cleanupStaleParts() {
	dir := a.captureDir(a.snapshot().Config.Capture)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := captureNow().Add(-24 * time.Hour)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			log.Printf("清理超龄录制临时文件: %s", e.Name())
		}
	}
}

// onScreenshotHotkey 是截图热键回调（已在独立 goroutine 中执行）：框选/编辑
// 进行中再次触发应取消当前会话（与录制热键一致），而不是报忙碌错误；其余情况
// 交给区域截图入口，立即入口错误（不支持/未启用/忙）在此报告，异步错误由
// screenshotSelectFlow 统一报告一次。托盘复用同一回调，不另设逻辑。
func (a *App) onScreenshotHotkey() {
	switch a.currentCaptureState() {
	case CaptureStateSelecting:
		_ = a.CancelCaptureSelection()
		return
	case CaptureStateOverlay:
		// 浮层里的标注还没确认，按热键视为「重新截一张」：丢弃当前待确认快照
		// 再进新流程，与「抓取中再按热键=取消」的语义保持一致。
		a.discardPendingOverlay("截图热键")
	case CaptureStateGifPreview:
		// GIF 预览中按截图热键：丢弃当前预览并重新框选（与 overlay 一致）。
		a.discardGifPreview("截图热键")
	}
	if err := a.CaptureScreenshotRegion(); err != nil {
		log.Printf("热键区域截图入口失败: %v", err)
		a.reportCaptureError("screenshot", err)
	}
}

// discardPendingOverlay 已移到 capture_overlay.go（随 pending 单槽一起维护）。

// reportCaptureError 统一失败出口：日志 + 状态事件 + 系统通知。
func (a *App) reportCaptureError(kind string, err error) {
	a.Emit("capture:error", map[string]any{"Key": err.Error(), "Kind": kind})
	title := applang.T("toast.capture_failed")
	if kind == "gif" {
		title = applang.T("toast.gif_failed")
	}
	safeToast(title, err.Error())
}

// safeToast 弹系统通知并兜底：通知只是旁路，失败或 panic 都不能影响截图主流程。
func safeToast(title, body string) {
	// toast 是交付收尾的最后一环（COM/WinRT），进出都留痕：进程若停在
	// 「开始」之后，即可判定死因在通知层而不是事件下发。
	log.Printf("toast: 开始 %q", title)
	safeCall("capture.toast", func() { _ = captureToast(title, body) })
	log.Printf("toast: 结束")
}

// showCaptureSavedToast 在交付完成（落盘/剪贴板/关窗）之后提示「已保存」。
// 必须放在关键路径之外：toast 走 COM/WinRT，历史上三次无日志退出都停在
// 「截图完成」之后、关窗之前，而这段区间原先只有 emit 与 toast 两步。
func showCaptureSavedToast(res CaptureResult) {
	title := applang.T("toast.capture_saved")
	body := applang.T("toast.capture_copied")
	if !res.Copied {
		body = res.Path
	}
	safeToast(title, body)
}

// saveCapturePNG 原子落盘截图（临时文件 + rename），返回路径与字节数。
func (a *App) saveCapturePNG(data []byte, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.New("err.capture.output_dir_unwritable|" + err.Error())
	}
	name := "shot-" + captureNow().Format("20060102-150405.000") + ".png"
	path := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".shot-*.tmp")
	if err != nil {
		return "", errors.New("err.capture.save_failed|" + err.Error())
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return "", errors.New("err.capture.save_failed|" + err.Error())
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", errors.New("err.capture.save_failed|" + err.Error())
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return "", errors.New("err.capture.save_failed|" + err.Error())
	}
	return path, nil
}
