// 桌面版日志落盘：windowsgui 子系统没有控制台，log.Printf 默认写 stderr
// 等于直接丢弃——此前托盘排查（19a74ac 加的弹出失败日志）从未被人看到，
// 根因即此。统一落到 ~/.kshell/logs/desktop.log。
package desktop

import (
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/chat"
	"github.com/yangk/kshell/internal/hubtools"
)

var desktopLogOnce sync.Once

// EnableEarlyDiagnostics 在 main 最早处（PrepareLaunch / Wails 初始化之前）建立
// 日志与崩溃落盘。windowsgui 下 stderr 直接丢弃，晚一步就意味着单实例锁、
// 升级清场、WebView2 创建这些阶段的崩溃只剩「进程莫名消失」。可重复调用（Once）。
func EnableEarlyDiagnostics() {
	setupDesktopLog()
}

// setupDesktopLog 把标准库 log 重定向到 ~/.kshell/logs/desktop.log。
// 简单轮转：启动时超过 2MB 改名为 desktop.log.old（仅保留一代）。
func setupDesktopLog() {
	desktopLogOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dir := filepath.Join(home, ".kshell", "logs")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
		path := filepath.Join(dir, "desktop.log")
		if fi, err := os.Stat(path); err == nil && fi.Size() > 2<<20 {
			_ = os.Rename(path, path+".old")
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		log.SetFlags(log.LstdFlags | log.Lmicroseconds)
		log.SetOutput(f)
		log.Printf("desktop.log 启动 pid=%d", os.Getpid())
		// 崩溃栈单独落盘：log 包接不住 runtime 的 panic/throw，而 windowsgui
		// 下 stderr 不可见——不接这一层，进程崩了就只有「莫名消失」。
		// SetTraceback("all") 让崩溃时 dump 所有 goroutine（含在途调用栈）。
		debug.SetTraceback("all")
		if crashPath, err := enableCrashOutput(dir); err == nil {
			log.Printf("崩溃输出已重定向 %s", crashPath)
		} else {
			log.Printf("崩溃输出重定向失败（崩溃栈可能丢失）: %v", err)
		}
		// ACP 协议层的日志钩子（agent 退出码 / stderr 尾部）同走 desktop.log。
		acp.Logf = log.Printf
		// chat 层诊断日志（turn 起止 / 在途工具 / 静默回退）同走 desktop.log。
		chat.Logf = log.Printf
		// hubtools 层观测日志（工具化路由进出 / 降级原因 / 工具调用）同走 desktop.log。
		hubtools.Logf = log.Printf
	})
}
