package desktop

import (
	"log"

	"github.com/wailsapp/wails/v2/pkg/logger"
)

// wailsLogger 把 Wails 内部日志接到 desktop.log。
//
// 背景：windowsgui 没有控制台，Wails 默认 logger 写 stdout（=直接丢弃）。
// Wails 里若干「先 logger.Error 再 os.Exit」的路径（如 WebView2 browser
// process exited → MessageBox → os.Exit(-1)、绑定回调 JSON 序列化失败
// → Fatal）在 desktop.log 里完全不留痕，进程消失后无法与其他硬退出区分。
// 把它的输出转发到标准库 log（已重定向到 desktop.log）即可补上这段盲区。
// 注意：Fatal 只负责留痕，真正的 os.Exit 仍由 Wails 调用方执行。
type wailsLogger struct{}

func (wailsLogger) Print(message string) { log.Printf("[wails] %s", message) }

func (wailsLogger) Trace(message string) { log.Printf("[wails][trace] %s", message) }

func (wailsLogger) Debug(message string) { log.Printf("[wails][debug] %s", message) }

func (wailsLogger) Info(message string) { log.Printf("[wails][info] %s", message) }

func (wailsLogger) Warning(message string) { log.Printf("[wails][warn] %s", message) }

func (wailsLogger) Error(message string) { log.Printf("[wails][error] %s", message) }

func (wailsLogger) Fatal(message string) { log.Printf("[wails][fatal] %s", message) }

// WailsLogger 返回接到 desktop.log 的 Wails logger 实现。
func WailsLogger() logger.Logger { return wailsLogger{} }