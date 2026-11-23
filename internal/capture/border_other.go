//go:build !windows

package capture

import "fmt"

// NewRegionBorder 非 Windows 空实现：Supported=false 时上层不会调用。
func NewRegionBorder(opts RegionBorderOptions) (RegionBorder, error) {
	_ = opts
	return nil, fmt.Errorf("%w|录制边框仅 Windows 支持", ErrUnsupported)
}
