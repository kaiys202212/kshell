//go:build windows

package desktop

import (
	"fmt"
	"log"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
)

// toastAppID 是 toast 的 AppUserModelID：Windows 用它归组通知中心条目，
// 与应用名保持一致的展示形态即可（无需注册表级 AppData）。
const toastAppID = "KShell"

// toastTimeout 是单次 toast 的最长等待：COM/WinRT 卡死时不能把截图提交
// （Wails 绑定调用）一起拖住。
const toastTimeout = 3 * time.Second

// toastPush 是真正执行 WinRT Push 的接缝，单测注入用。
var toastPush = func(n toast.Notification) error { return n.Push() }

type toastJob struct {
	title, body string
	reply       chan error
}

var (
	toastStart sync.Once
	toastJobs  = make(chan toastJob, 8)
)

// newAgentToast 构造一条系统通知（独立出来便于做构造层面的单测）。
func newAgentToast(title, body string) toast.Notification {
	return toast.Notification{AppID: toastAppID, Title: title, Body: body}
}

// showAgentToast 弹出 Windows 系统通知；失败返回 error，调用方降级为仅 emit。
//
// 所有 Push 串行到一条 LockOSThread 的 worker 上：go-toast 的 RoInitialize
// 只对首次调用所在线程生效（包内 atomic CAS），而 Wails 绑定 goroutine 会在
// 不同 OS 线程间迁移；直接在调用方线程 Push 可能踩到未初始化 apartment 的
// WinRT 调用——这类失败是进程级致命错误，Go 侧 recover 接不住。
func showAgentToast(title, body string) error {
	toastStart.Do(func() { goSafe("toast-worker", toastWorker) })
	reply := make(chan error, 1)
	// 队列满即丢弃：toast 是提示，不能反压截图交付。
	select {
	case toastJobs <- toastJob{title: title, body: body, reply: reply}:
	default:
		return fmt.Errorf("toast queue full")
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(toastTimeout):
		return fmt.Errorf("toast timeout after %s", toastTimeout)
	}
}

// toastWorker 独占一条 OS 线程消费队列：RoInitialize 的 apartment 与线程绑定，
// 固定线程才能保证每次 WinRT 调用都在同一个已初始化的 apartment 上。
func toastWorker() {
	// 故意常驻、不 UnlockOSThread：worker 随进程退出，线程随之释放；
	// 写一个永不执行的 defer 反而误导读者。
	runtime.LockOSThread()
	defer log.Printf("toast worker 已退出：后续通知将全部超时（queue 仍可入队）")
	for job := range toastJobs {
		job.reply <- pushToastSafely(job.title, job.body)
	}
}

// pushToastSafely 兜底单次 Push 的 panic：toast 只是提示，绝不能带走应用。
func pushToastSafely(title, body string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("toast panic: %v", v)
			log.Printf("toast panic 已拦截: %v\n%s", v, debug.Stack())
		}
	}()
	return toastPush(newAgentToast(title, body))
}
