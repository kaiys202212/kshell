package weixin

import (
	"context"
	"strings"
	"testing"

	"github.com/yangk/kshell/internal/hub"
)

// 引用未归因时，优先交管理者循环并携带被引用文本（引用是最强目标信号）；
// 循环接管失败回退待选；未装配保持原待选行为。
func TestBridgeQuotedUnresolvedRoutesManager(t *testing.T) {
	sessions := []hub.SessionRef{
		{ChatID: "c1", Title: "会话A"},
		{ChatID: "c2", Title: "会话B"},
	}

	t.Run("管理者接管并携带引用语境", func(t *testing.T) {
		rc := &recorder{}
		ex := &fakeExec{sessions: sessions, hasCur: true, current: hub.SessionRef{ChatID: "c2", Title: "会话B"}}
		b := newBridge(t, "u1", ex, rc.handler(t))
		var gotInput, gotQuote string
		b.SetQuotedRouter(func(_ context.Context, input, quote string) (ManagerOutcome, bool) {
			gotInput, gotQuote = input, quote
			return ManagerOutcome{Replies: []string{"已按引用投递到部署会话"}}, true
		})
		b.HandleInboundMsg(context.Background(), quoteMsg("ct-1", "x", "【proj · Claude Code · 部署计划】收到，先同…", "继续完成整体部署吧"))
		if gotInput != "继续完成整体部署吧" {
			t.Errorf("input = %q", gotInput)
		}
		if gotQuote != "【proj · Claude Code · 部署计划】收到，先同…" {
			t.Errorf("quote = %q", gotQuote)
		}
		if len(ex.sentTexts) != 0 {
			t.Errorf("管理者结论不直投会话: %v", ex.sentTexts)
		}
		sends := rc.sends()
		if len(sends) == 0 || !strings.Contains(sendText(t, sends[0].body), "已按引用投递") {
			t.Fatalf("应回显管理者结论: %v", sends)
		}
	})

	t.Run("循环失败回退待选并带原因", func(t *testing.T) {
		rc := &recorder{}
		ex := &fakeExec{sessions: sessions, hasCur: true, current: hub.SessionRef{ChatID: "c2", Title: "会话B"}}
		b := newBridge(t, "u1", ex, rc.handler(t))
		b.SetQuotedRouter(func(context.Context, string, string) (ManagerOutcome, bool) {
			return ManagerOutcome{FailureKey: "err.router.llm_not_ready"}, false
		})
		b.HandleInboundMsg(context.Background(), quoteMsg("ct-1", "x", "无前缀引用", "继续"))
		if len(ex.sentTexts) != 0 {
			t.Fatalf("循环失败不得直投: %v", ex.sentTexts)
		}
		sends := rc.sends()
		if len(sends) == 0 {
			t.Fatal("应有回执")
		}
		out := sendText(t, sends[0].body)
		if !strings.Contains(out, "模型") && !strings.Contains(out, "去设置") && !strings.Contains(out, "未精确匹配") {
			t.Errorf("回执应带失败原因或待选提示: %q", out)
		}
	})

	t.Run("未装配保持待选", func(t *testing.T) {
		rc := &recorder{}
		ex := &fakeExec{sessions: sessions, hasCur: true, current: hub.SessionRef{ChatID: "c2", Title: "会话B"}}
		b := newBridge(t, "u1", ex, rc.handler(t))
		b.HandleInboundMsg(context.Background(), quoteMsg("ct-1", "x", "无前缀引用", "继续"))
		if len(ex.sentTexts) != 0 {
			t.Fatalf("归因失败不得直投: %v", ex.sentTexts)
		}
		sends := rc.sends()
		if len(sends) == 0 {
			t.Fatal("应有待选回执")
		}
		if out := sendText(t, sends[0].body); !strings.Contains(out, "未精确匹配") && !strings.Contains(out, "No exact") {
			t.Errorf("应转待选: %q", out)
		}
	})

	t.Run("引用命中不走管理者", func(t *testing.T) {
		// 回归：归因命中仍走确定性 HandleQuoted，管理者不得参与。
		rc := &recorder{}
		ex := &fakeExec{sessions: sessions, hasCur: true, current: hub.SessionRef{ChatID: "c2", Title: "会话B"}}
		b := newBridge(t, "u1", ex, rc.handler(t))
		called := false
		b.SetQuotedRouter(func(context.Context, string, string) (ManagerOutcome, bool) {
			called = true
			return ManagerOutcome{Replies: []string{"接管"}}, true
		})
		b.rememberSvrID("9001", "c1")
		b.HandleInboundMsg(context.Background(), quoteMsg("ct-1", "9001", "【会话A】旧回复", "继续这个"))
		if called {
			t.Error("归因命中不应调用管理者循环")
		}
		if len(ex.switchCalls) != 1 || ex.switchCalls[0] != "c1" {
			t.Errorf("应确定性切换到 c1: %v", ex.switchCalls)
		}
	})
}
