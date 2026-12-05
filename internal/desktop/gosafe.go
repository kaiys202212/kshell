package desktop

import (
	"fmt"
	"log"
	"runtime/debug"
)

// goSafe 启动常驻 goroutine 并兜底 panic。
// 桌面进程没有全局 recover，任何一个后台循环 panic 都会让整个应用无现场退出
// （windowsgui 丢弃 stderr）；常驻循环与回调类 goroutine 一律经此启动，
// panic 只记日志，不扩散到进程。
func goSafe(name string, fn func()) {
	go func() {
		defer recoverLog(name)
		fn()
	}()
}

// safeCall 同步执行回调并兜底 panic，用于 time.AfterFunc、菜单/热键动作等
// 已经在别人 goroutine 上执行的回调：panic 就地拦截，避免带走调用方。
func safeCall(name string, fn func()) {
	defer recoverLog(name)
	fn()
}

// callSafe 是带返回值的 safeCall：panic 转成 error 就地返回。
// IPC 这类「必须回包」的调用点用它——panic 既不能带走进程，也不能让前端永远等不到结果。
func callSafe(name string, fn func() (any, error)) (value any, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("%s panic: %v", name, v)
			log.Printf("goroutine panic 已拦截 name=%s panic=%v\n%s", name, v, debug.Stack())
		}
	}()
	return fn()
}

// recoverLog 供 defer 使用：把 panic 连同栈写进 desktop.log。
func recoverLog(name string) {
	if v := recover(); v != nil {
		log.Printf("goroutine panic 已拦截 name=%s panic=%v\n%s", name, v, debug.Stack())
	}
}
