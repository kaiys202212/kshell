//go:build windows

package desktop

import (
	"strings"
	"testing"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
)

// 构造层面的单测：确认通知对象带上了 AppUserModelID 与标题/正文。
// 真实弹窗（Push）留冒烟验证，不在单测里调用。
func TestNewAgentToast(t *testing.T) {
	n := newAgentToast("CodeBuddy 任务完成", "done")
	if n.AppID != toastAppID {
		t.Fatalf("AppID 应为 %q，得到 %q", toastAppID, n.AppID)
	}
	if n.Title != "CodeBuddy 任务完成" || n.Body != "done" {
		t.Fatalf("标题/正文不符: %q / %q", n.Title, n.Body)
	}
}

// toast 是提示旁路：单次 Push panic 必须转成错误返回，worker 线程继续服务，
// 否则一次通知异常就会带走整个桌面进程（且 windowsgui 下无日志）。
func TestShowAgentToastRecoversPanicAndKeepsServing(t *testing.T) {
	silenceLog(t)
	orig := toastPush
	t.Cleanup(func() { toastPush = orig })

	calls := 0
	toastPush = func(toast.Notification) error {
		calls++
		if calls == 1 {
			panic("toast boom")
		}
		return nil
	}

	err := showAgentToast("t", "b")
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("panic 应转成错误返回, got %v", err)
	}
	if err := showAgentToast("t", "b"); err != nil {
		t.Fatalf("panic 后 worker 应继续服务, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d want 2", calls)
	}
}
