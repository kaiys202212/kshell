package agentapi

import (
	"context"
	"strings"
	"testing"

	"github.com/yangk/kshell/internal/hubtools"
)

// 本轮带引用时，管理者 system 注入「引用优先」硬规则与【本轮引用】语境段；
// 无引用时不出现，不影响既有提示形状。
func TestManagerSystemQuoteContext(t *testing.T) {
	api, _ := newLoopAPI(t)
	api.UpdateLLM(hubtools.Config{BaseURL: "http://x", APIKey: "k", Model: "m"})
	sc := &scriptChat{resps: []hubtools.Response{{Text: "结论"}}}
	chatToolsHook = sc.hook
	defer func() { chatToolsHook = nil }()

	quote := strings.Repeat("引", 700) // 超 600 截断
	if _, err := api.Run(context.Background(), "继续完成部署", RunOpts{
		Channel: "wechat",
		Quote:   "【strategy · CodeBuddy · 部署计划】\n" + quote,
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(sc.sysSeen) == 0 {
		t.Fatal("hook 未被调用")
	}
	sys := sc.sysSeen[0]

	if !strings.Contains(sys, "引用优先") {
		t.Errorf("system 缺少最高优先级引用规则:\n%s", sys)
	}
	if !strings.Contains(sys, "【本轮引用】") {
		t.Errorf("system 缺少【本轮引用】语境段:\n%s", sys)
	}
	if !strings.Contains(sys, "引用未匹配到会话") {
		t.Errorf("system 缺少未归属时的说明要求:\n%s", sys)
	}
	if strings.Contains(sys, strings.Repeat("引", 601)) {
		t.Errorf("引用文本未按 600 rune 截断")
	}

	// 无引用：语境段不出现。
	sc2 := &scriptChat{resps: []hubtools.Response{{Text: "结论"}}}
	chatToolsHook = sc2.hook
	defer func() { chatToolsHook = nil }()
	if _, err := api.Run(context.Background(), "继续完成部署", RunOpts{Channel: "wechat"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(sc2.sysSeen[0], "用户回复时引用了下面这条消息") {
		t.Errorf("无引用时不应出现【本轮引用】段:\n%s", sc2.sysSeen[0])
	}
}
