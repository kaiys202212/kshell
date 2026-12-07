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

// 通知内容必须经过 XML 转义：标题/正文来自任务名与 agent 文案，可能含 & < > 引号。
func TestToastXMLEscapes(t *testing.T) {
	got := toastXML(`a<b>&"'`, "c")
	want := `<toast><visual><binding template="ToastGeneric"><text>a&lt;b&gt;&amp;&#34;&#39;</text><text>c</text></binding></visual></toast>`
	if got != want {
		t.Fatalf("XML 转义不符\n got: %s\nwant: %s", got, want)
	}
}

// PowerShell 单引号字符串不做变量展开，内部单引号需双写；路径与 AppID 都要走这条规则。
func TestToastScriptQuotesLiterals(t *testing.T) {
	s := toastScript(`C:\a'b\c.xml`, "K'Shell")
	if !strings.Contains(s, `'C:\a''b\c.xml'`) {
		t.Fatalf("路径未按 PowerShell 单引号规则转义:\n%s", s)
	}
	if !strings.Contains(s, "CreateToastNotifier('K''Shell')") {
		t.Fatalf("AppID 未按 PowerShell 单引号规则转义:\n%s", s)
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
