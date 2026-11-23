package desktop

// 系统级热键的跨平台契约：Windows 用 RegisterHotKey 实现，其它平台保持空实现。
// 动作与状态是平台无关的，放这里供绑定层与测试共用。

// HotkeyAction 是热键触发的业务动作。
type HotkeyAction string

const (
	// HotkeyActionToggleWindow 显示/隐藏主窗口（原有 Alt+Shift+K 行为）。
	HotkeyActionToggleWindow HotkeyAction = "toggle_window"
	// HotkeyActionScreenshot 截图并写入剪贴板。
	HotkeyActionScreenshot HotkeyAction = "screenshot"
	// HotkeyActionGIF 开始/停止 GIF 录制。
	HotkeyActionGIF HotkeyAction = "gif"
)

// HotkeySpec 是一条热键注册意图：组合字符串 + 触发回调。
type HotkeySpec struct {
	Action HotkeyAction
	// Combo 是用户可读组合（如 "Alt+A"）；解析失败时该条只报状态不注册。
	Combo string
	Fn    func()
}

// HotkeyStatus 是单条热键的注册结果，供设置页展示冲突/非法状态。
type HotkeyStatus struct {
	Action     string `json:"Action"`
	Combo      string `json:"Combo"`
	Registered bool   `json:"Registered"`
	ErrorKey   string `json:"ErrorKey,omitempty"`
	Detail     string `json:"Detail,omitempty"`
}

// hotkeyStatusChanged 在热键注册结果变化后调用（Windows 热键线程内触发）。
// Startup 时绑定为推送 capture:status；nil 表示不推送（测试默认）。
var hotkeyStatusChanged func()
