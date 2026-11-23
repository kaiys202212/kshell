//go:build !windows

package capture

import (
	"fmt"
	"image"
)

// systemCapturer 在非 Windows 上不提供抓取：所有方法返回 ErrUnsupported，
// 上层（desktop 绑定 / 热键 / 界面）由 Supported=false 提前拦掉。
type systemCapturer struct{}

func (systemCapturer) Monitors() ([]Monitor, error) {
	return nil, fmt.Errorf("%w|非 Windows 平台不支持屏幕抓取", ErrUnsupported)
}

func (systemCapturer) CursorPosition() (image.Point, error) {
	return image.Point{}, fmt.Errorf("%w|非 Windows 平台不支持屏幕抓取", ErrUnsupported)
}

func (systemCapturer) Capture(Rect, bool) (*Frame, error) {
	return nil, fmt.Errorf("%w|非 Windows 平台不支持屏幕抓取", ErrUnsupported)
}
