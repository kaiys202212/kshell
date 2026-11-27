//go:build windows

package desktop

import (
	"fmt"
	"log"
	"time"

	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// captureScreenshot 是 Windows 整屏截图：解析光标所在显示器后委托
// captureScreenshotAt，不重复实现抓帧/编码/落盘/剪贴板/通知逻辑。
func (a *App) captureScreenshot(cfg config.CaptureConfig) (CaptureResult, error) {
	res := CaptureResult{Kind: "screenshot"}
	sys := captureSystem()
	ms, err := sys.Monitors()
	if err != nil {
		return res, err
	}
	// 截图范围：光标所在显示器；取不到光标或不在任何屏上时回落主屏，再回落虚拟桌面。
	target := capture.Rect{}
	if pos, perr := sys.CursorPosition(); perr == nil {
		if mon, ok := capture.MonitorAt(ms, pos); ok {
			target = mon.Bounds
		}
	}
	if target.Empty() && len(ms) > 0 {
		target = ms[0].Bounds
	}
	if target.Empty() {
		target = capture.UnionMonitors(ms)
	}
	if target.Empty() {
		return res, fmt.Errorf("%w|没有可抓取的显示器", capture.ErrNoMonitor)
	}
	return a.captureScreenshotAt(cfg, target)
}

// captureScreenshotAt 对给定精确矩形抓图：隐藏主窗 → 抓帧 → PNG + DIB →
// 落盘（可选）→ 剪贴板 → 通知。整屏与区域截图共享此实现，保证抓帧、编码、
// 落盘、剪贴板、toast 与 capture:done 事件完全一致。
func (a *App) captureScreenshotAt(cfg config.CaptureConfig, rect capture.Rect) (CaptureResult, error) {
	start := captureNow()
	res := CaptureResult{Kind: "screenshot"}

	restore := a.hideForCapture(cfg)
	defer restore()

	frameStart := captureNow()
	frame, err := captureSystem().Capture(rect, cfg.IncludeCursor)
	if err != nil {
		return res, err
	}
	frameMs := captureNow().Sub(frameStart).Milliseconds()

	encodeStart := captureNow()
	pngBytes, err := encodePNGBestSpeed(frame.Image)
	if err != nil {
		return res, fmt.Errorf("%w|PNG 编码: %v", capture.ErrCaptureFailed, err)
	}
	dib := buildDIB(frame.Image)
	encodeMs := captureNow().Sub(encodeStart).Milliseconds()

	res.Width = frame.Image.Bounds().Dx()
	res.Height = frame.Image.Bounds().Dy()
	res.Bytes = int64(len(pngBytes)) // 体积如实上报，与是否落盘无关
	dir := a.captureDir(cfg)
	var saved string
	if cfg.SaveScreenshots {
		saved, err = a.saveCapturePNG(pngBytes, dir)
		if err != nil {
			return res, err
		}
		res.Path = saved
	}

	// 剪贴板：DIB + PNG 同时写入，最大化兼容粘贴目标。
	if err := clipboardWrite(ClipboardBundle{PNG: pngBytes, DIB: dib}); err != nil {
		log.Printf("截图写剪贴板失败（已落盘文件=%q）: %v", saved, err)
		if saved == "" {
			// 未开启落盘时至少要保住结果：退化为强制落盘并回报路径。
			if fallback, ferr := a.saveCapturePNG(pngBytes, dir); ferr == nil {
				saved = fallback
				res.Path = fallback
			}
		}
	} else {
		res.Copied = true
	}

	res.DurationMs = captureNow().Sub(start).Milliseconds()
	log.Printf("截图完成 %dx%d png=%dB 抓帧=%dms 编码=%dms 总计=%dms 已复制=%v 路径=%q",
		res.Width, res.Height, len(pngBytes), frameMs, encodeMs, res.DurationMs, res.Copied, res.Path)

	title := applang.T("toast.capture_saved")
	body := applang.T("toast.capture_copied")
	if !res.Copied {
		body = saved
	}
	_ = captureToast(title, body)
	a.Emit("capture:done", res)
	return res, nil
}

// hideForCapture 按配置隐藏主窗并等待窗口消失，返回恢复函数。
// 主窗原本就是隐藏状态（托盘/热键场景）时保持隐藏，不产生闪动。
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
