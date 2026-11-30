//go:build windows

package desktop

import (
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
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

// captureScreenshotAt 对给定精确矩形抓图并立即完成（整屏截图/设置页「立即
// 截图测试」用，不进入编辑器）：隐藏主窗 → 抓帧 → 落盘/剪贴板/通知。
func (a *App) captureScreenshotAt(cfg config.CaptureConfig, rect capture.Rect) (CaptureResult, error) {
	start := captureNow()
	restore := a.hideForCapture(cfg)
	defer restore()

	pngBytes, img, err := a.grabScreenshot(cfg, rect)
	if err != nil {
		return CaptureResult{Kind: "screenshot"}, err
	}
	return a.finishScreenshotDeliver(cfg, pngBytes, img, start, "")
}

// grabScreenshot 只做抓帧 + PNG 编码，不落盘、不写剪贴板。调用方负责在抓帧
// 前隐藏主窗（避免截进 kshell 自身）；区域截图与整屏截图共用本实现。
func (a *App) grabScreenshot(cfg config.CaptureConfig, rect capture.Rect) ([]byte, image.Image, error) {
	frame, err := captureSystem().Capture(rect, cfg.IncludeCursor)
	if err != nil {
		return nil, nil, err
	}
	pngBytes, err := encodePNGBestSpeed(frame.Image)
	if err != nil {
		return nil, nil, fmt.Errorf("%w|PNG 编码: %v", capture.ErrCaptureFailed, err)
	}
	return pngBytes, frame.Image, nil
}

// finishScreenshot 是截图产出的统一收尾（无去向，整屏直出）；保留旧签名供既有
// 调用方使用。deliver 为空表示不经预览浮窗，capture:done 不带 Deliver。
func (a *App) finishScreenshot(cfg config.CaptureConfig, pngBytes []byte, img image.Image, start time.Time) (CaptureResult, error) {
	return a.finishScreenshotDeliver(cfg, pngBytes, img, start, "")
}

// finishScreenshotDeliver 是截图产出的统一收尾：落盘（或临时 PNG）→ 剪贴板 → 通知
// → capture:done。整屏截图与编辑器提交都经此，保证两条链路产物一致；deliver
// 仅写入结果字段（attach/copy 的产物与剪贴板行为完全相同）。
func (a *App) finishScreenshotDeliver(cfg config.CaptureConfig, pngBytes []byte, img image.Image, start time.Time, deliver string) (CaptureResult, error) {
	bounds := img.Bounds()
	res := CaptureResult{
		Kind:    "screenshot",
		Width:   bounds.Dx(),
		Height:  bounds.Dy(),
		Bytes:   int64(len(pngBytes)), // 体积如实上报，与是否落盘无关
		Deliver: deliver,
	}
	dib := buildDIB(img)
	dir := a.captureDir(cfg)

	var saveErr error
	if cfg.SaveScreenshots {
		// 用户开启落盘：写到输出目录。
		saved, err := a.saveCapturePNG(pngBytes, dir)
		if err != nil {
			return res, err
		}
		res.Path = saved
	} else {
		// 未开启落盘：仍写系统临时 PNG，作为 Agent 附件的稳定数据源（不入用户
		// 输出目录，交由 OS 临时目录机制清理）。写失败先记下，交给剪贴板兜底判断。
		if saved, serr := a.saveCapturePNG(pngBytes, filepath.Join(os.TempDir(), "kshell-captures")); serr == nil {
			res.Path = saved
		} else {
			saveErr = serr
		}
	}

	// 剪贴板：DIB + PNG 同时写入，最大化兼容粘贴目标。
	if err := clipboardWrite(ClipboardBundle{PNG: pngBytes, DIB: dib}); err != nil {
		log.Printf("截图写剪贴板失败（已落盘文件=%q）: %v", res.Path, err)
		// 剪贴板失败且还没有任何可读产物时，至少保住结果：强制落盘并回报路径。
		if res.Path == "" {
			fallback, ferr := a.saveCapturePNG(pngBytes, dir)
			if ferr != nil {
				if saveErr != nil {
					return res, saveErr
				}
				return res, ferr
			}
			res.Path = fallback
		}
	} else {
		res.Copied = true
	}
	// 文件和剪贴板都失败时不得发成功 done：至少要有可读产物供预览/附件使用。
	if res.Path == "" && !res.Copied {
		if saveErr != nil {
			return res, saveErr
		}
		return res, fmt.Errorf("%w|截图无可读产物", capture.ErrCaptureFailed)
	}

	res.DurationMs = captureNow().Sub(start).Milliseconds()
	log.Printf("截图完成 %dx%d png=%dB 总计=%dms 已复制=%v 路径=%q",
		res.Width, res.Height, len(pngBytes), res.DurationMs, res.Copied, res.Path)

	// 成功路径统一经 emitCaptureDone：校验非空绝对路径 + 最近结果授权。
	if err := a.emitCaptureDone(res); err != nil {
		return res, err
	}
	title := applang.T("toast.capture_saved")
	body := applang.T("toast.capture_copied")
	if !res.Copied {
		body = res.Path
	}
	_ = captureToast(title, body)
	return res, nil
}
