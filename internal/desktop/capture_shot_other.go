//go:build !windows

package desktop

import (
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
