//go:build !windows

package desktop

import "github.com/yangk/kshell/internal/capture"

// 非 Windows 平台没有 Win32 窗口：截图本身不受支持（capture.Supported=false），
// 浮窗生命周期自然走不到；这里注入全 no-op，保证平台无关骨架可编译、单测可跑。

func init() {
	captureWindowHwnd = func() uintptr { return 0 }
	captureWindowRectFn = func(uintptr) (capture.Rect, bool) { return capture.Rect{}, false }
	captureWindowZoomed = func(uintptr) bool { return false }
	captureWindowIconic = func(uintptr) bool { return false }
	captureWindowSetPos = func(uintptr, editorRect, bool, bool) bool { return false }
	captureWindowClearMaximised = func(uintptr) bool { return false }
	captureWindowTopmost = func(uintptr, bool) {}
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
}
