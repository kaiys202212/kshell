//go:build windows

// Package capture 提供屏幕抓取能力（截图帧、区域框选、GIF 录制）。
// 平台门控由本文件的 Supported 常量决定：能力是否存在是构建期事实，
// 业务代码一律读它，不散落 runtime.GOOS 判断。
package capture

// Supported 报告当前构建是否具备屏幕抓取能力。
const Supported = true
