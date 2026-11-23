//go:build !windows

// Package capture 提供屏幕抓取能力（截图帧、区域框选、GIF 录制）。
// 非 Windows 平台不实现抓取，Supported 恒为 false：配置不注入默认值、
// 界面不渲染入口、热键不注册（见 docs/design/screen-capture-tool.md 13.1）。
package capture

// Supported 报告当前构建是否具备屏幕抓取能力。
const Supported = false
