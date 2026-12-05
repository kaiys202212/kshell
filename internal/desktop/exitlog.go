package desktop

import (
	"log"
	"runtime/debug"
)

// logExit 记录一次进程退出路径与调用栈。桌面版没有全局 panic 捕获，
// 「进程莫名消失」与「正常退出」在日志里必须可区分，否则无法定责。
// 只在退出路径调用，频率极低，栈开销可忽略。
func logExit(reason string) {
	log.Printf("退出审计: %s\n%s", reason, debug.Stack())
}
