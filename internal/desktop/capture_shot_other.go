//go:build !windows

package desktop

import (
	"image"
	"time"

	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/config"
)

// captureScreenshot 非 Windows 空实现：Supported=false 时绑定层已提前拦截。
func (a *App) captureScreenshot(cfg config.CaptureConfig) (CaptureResult, error) {
	return CaptureResult{}, capture.ErrUnsupported
}

// captureScreenshotAt 非 Windows 空实现：区域截图流程在 Supported=false 时
// 不会进入，此处仅为保证跨平台编译。
func (a *App) captureScreenshotAt(cfg config.CaptureConfig, rect capture.Rect) (CaptureResult, error) {
	return CaptureResult{}, capture.ErrUnsupported
}

// grabScreenshot / finishScreenshot 非 Windows 空实现：编辑态与整屏截图共用这两个
// 方法，抓帧能力只在 Windows 提供，这里只为保证跨平台编译（实际入口已被 Supported
// 拦截）。签名必须与 capture_shot_windows.go 保持一致。
func (a *App) grabScreenshot(cfg config.CaptureConfig, rect capture.Rect) ([]byte, image.Image, error) {
	return nil, nil, capture.ErrUnsupported
}

func (a *App) finishScreenshot(cfg config.CaptureConfig, pngBytes []byte, img image.Image, start time.Time) (CaptureResult, error) {
	return CaptureResult{}, capture.ErrUnsupported
}

// finishScreenshotDeliver 非 Windows 空实现：编辑态提交（带去向）与 Windows 共用，
// 仅为跨平台编译保持签名一致。
func (a *App) finishScreenshotDeliver(cfg config.CaptureConfig, pngBytes []byte, img image.Image, start time.Time, deliver string) (CaptureResult, error) {
	return CaptureResult{}, capture.ErrUnsupported
}
