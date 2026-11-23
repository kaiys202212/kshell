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
