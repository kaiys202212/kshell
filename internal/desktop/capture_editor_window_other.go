//go:build !windows

package desktop

// 非 Windows 平台没有 Win32 窗口、也不支持截图（capture.Supported=false）：
// captureOpener 保持 nil，enterCaptureEditorWindow 会走 overlay 回退（实际到不了）。
// 位置记忆读写注入为 no-op，保证平台无关骨架可编译、单测可跑。

func init() {
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
}
