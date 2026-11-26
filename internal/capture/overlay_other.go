//go:build !windows

package capture

import (
	"context"
	"fmt"
)

// SelectRegion 非 Windows 空实现：Supported=false 时上层不会调用。
func SelectRegion(ctx context.Context, initial Rect, hint string) (Rect, bool, error) {
	_, _, _ = ctx, initial, hint
	return Rect{}, false, fmt.Errorf("%w|框选层仅 Windows 支持", ErrUnsupported)
}

// CancelSelectRegion 非 Windows 空实现。
func CancelSelectRegion() {}

// NewStopBar 非 Windows 空实现。
func NewStopBar(opts StopBarOptions) (StopBar, error) {
	_ = opts
	return nil, fmt.Errorf("%w|悬浮停止条仅 Windows 支持", ErrUnsupported)
}
