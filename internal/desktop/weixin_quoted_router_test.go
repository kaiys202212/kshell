package desktop

import (
	"context"
	"testing"

	"github.com/yangk/kshell/internal/agentapi"
)

// weixinQuotedRouter 透传 input/quote 进管理者循环 RunOpts.Quote；总开关关闭时不接管。
func TestWeixinQuotedRouter(t *testing.T) {
	t.Run("quote 透传 RunOpts", func(t *testing.T) {
		app := wxApp(t, nil)
		var gotInput, gotQuote string
		injectWXRunner(app, func(_ context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			gotInput, gotQuote = input, opts.Quote
			return agentapi.RunResult{Replies: []string{"已按引用投递"}}, nil
		})
		out, handled := app.weixinQuotedRouter()(context.Background(), "继续完成整体部署吧", "【strategy · CodeBuddy · 部署计划】收到，先同…")
		if !handled {
			t.Fatal("循环成功应接管")
		}
		if gotInput != "继续完成整体部署吧" || gotQuote != "【strategy · CodeBuddy · 部署计划】收到，先同…" {
			t.Fatalf("quote 未透传: input=%q quote=%q", gotInput, gotQuote)
		}
		if len(out.Replies) != 1 || out.Replies[0] != "已按引用投递" {
			t.Fatalf("Replies 未透传: %+v", out)
		}
	})

	t.Run("门禁关闭不接管", func(t *testing.T) {
		app := wxApp(t, nil)
		off := false
		app.opts.Config.AgentHub.Enabled = &off
		injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Error("门禁关闭不应进循环")
			return agentapi.RunResult{}, nil
		})
		if _, handled := app.weixinQuotedRouter()(context.Background(), "继续", "引用"); handled {
			t.Fatal("门禁关闭不应接管")
		}
	})
}
