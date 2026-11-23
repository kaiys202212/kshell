//go:build !windows

package desktop

// 系统级热键依赖 Win32 RegisterHotKey，仅 Windows 支持；其它平台保持空实现，
// 配置里的热键既不注册也不失效报错（Go 侧无入口，前端也不渲染相关设置）。

// startHotkey 空实现。
func startHotkey(a *App) {}

// stopHotkey 与 startHotkey 配对的空实现（无热键线程可停）。
func stopHotkey() {}

// ApplyHotkeys 空实现：非 Windows 不注册任何系统热键。
func ApplyHotkeys(specs []HotkeySpec) {}

// HotkeyStatuses 空实现：无注册结果可报。
func HotkeyStatuses() []HotkeyStatus { return nil }
