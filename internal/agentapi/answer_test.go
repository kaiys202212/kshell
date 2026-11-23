package agentapi

import "testing"

// answer_test.go 覆盖 AnswerTarget 短回答归属判定：无指向短输入 + 最近一条
// 对话在提问（问句结尾或 ≥2 个行首字母选项）→ 返回最近提问的会话。

// ansSession 是构造等待会话的便捷函数：ID 即 chatID。
func ansSession(id, title, ws string) Session {
	return Session{ID: id, SessionID: "s-" + id, Tool: "claude", Title: title, Workspace: ws, Status: StatusIdle}
}

// ansMsgs 按序组装消息（ts 递增）。
func ansMsgs(chatID string, parts ...[2]string) []Message {
	msgs := make([]Message, 0, len(parts))
	for i, p := range parts {
		msgs = append(msgs, Message{ID: int64(i + 1), SessionID: chatID, Kind: p[0], Text: p[1], Ts: int64(100 + i)})
	}
	return msgs
}

func TestAnswerTargetQuestionSession(t *testing.T) {
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": ansMsgs("c1", [2]string{"user", "继续设计"}, [2]string{"agent", "热键方案选哪个？"}),
		},
	}
	api := New(b)
	s, q, ok := api.AnswerTarget("A")
	if !ok {
		t.Fatal("唯一问句会话 + 裸字母应命中")
	}
	if s.ID != "c1" {
		t.Fatalf("命中会话 = %s, want c1", s.ID)
	}
	if q != "热键方案选哪个？" {
		t.Fatalf("问题 = %q", q)
	}
}

func TestAnswerTargetOptionListSession(t *testing.T) {
	// 选择题结尾不是问号（截图场景）：正文含 ≥2 个行首字母选项即视为在等选择。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": ansMsgs("c1", [2]string{"agent", "设计已做彻底，但需你决定：\n- A. 坚持 Alt+A：接受热键失效。\n- B. 改为 Ctrl+Alt+A：多按一个键。\n你确认后，我再开会话。"}),
		},
	}
	api := New(b)
	if _, _, ok := api.AnswerTarget("A"); !ok {
		t.Fatal("选项题会话 + 裸字母应命中")
	}
	if _, _, ok := api.AnswerTarget("就用B吧"); !ok {
		t.Fatal("选项题会话 + 短回答应命中")
	}
}

func TestAnswerTargetLatestQuestionWins(t *testing.T) {
	// 两个会话都在问：取最后一条 agent 消息 Ts 更新者（用户口径：最近一条对话）。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "旧问题", "D:/ws/1"), ansSession("c2", "新问题", "D:/ws/2")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "方案定了吗？", Ts: 100}},
			"c2": {{ID: 2, Kind: "agent", Text: "还要继续吗？", Ts: 200}},
		},
	}
	api := New(b)
	s, _, ok := api.AnswerTarget("A")
	if !ok {
		t.Fatal("多会话问句应命中")
	}
	if s.ID != "c2" {
		t.Fatalf("应取最近提问的 c2, got %s", s.ID)
	}
}

func TestAnswerTargetTsTieFallsBackToLastTs(t *testing.T) {
	// 两个会话最后一条 agent 消息 Ts 相同：回退比 Session.LastTs。
	b := &fakeBackend{
		active: []Session{
			{ID: "c1", Title: "旧会话", Workspace: "D:/ws/1", Status: StatusIdle, LastTs: 100},
			{ID: "c2", Title: "新会话", Workspace: "D:/ws/2", Status: StatusIdle, LastTs: 500},
		},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "方案定了吗？", Ts: 200}},
			"c2": {{ID: 2, Kind: "agent", Text: "还要继续吗？", Ts: 200}},
		},
	}
	api := New(b)
	s, _, ok := api.AnswerTarget("A")
	if !ok {
		t.Fatal("Ts 平局应仍命中")
	}
	if s.ID != "c2" {
		t.Fatalf("Ts 平局应取 LastTs 更新的 c2, got %s", s.ID)
	}
}

func TestAnswerTargetMentionedSessionMisses(t *testing.T) {
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr"), ansSession("c2", "登录修复", "D:/ws/login")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "方案定了吗？", Ts: 200}},
			"c2": {{ID: 2, Kind: "agent", Text: "要继续吗？", Ts: 100}},
		},
	}
	api := New(b)
	// 点名了 c2（标题命中）：有指向，交路由/LLM，不得直投最近提问的 c1。
	if _, _, ok := api.AnswerTarget("登录修复 选A"); ok {
		t.Fatal("点名其它会话不应命中捷径")
	}
	// 工作区末段点名同样算有指向。
	if _, _, ok := api.AnswerTarget("login 用A"); ok {
		t.Fatal("点名工作区末段不应命中捷径")
	}
}

func TestAnswerTargetLongInputMisses(t *testing.T) {
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "方案定了吗？", Ts: 100}},
		},
	}
	api := New(b)
	long := "这个方案看起来不错，就按 A 方案来吧" // 远超 shortAnswerMax
	if _, _, ok := api.AnswerTarget(long); ok {
		t.Fatal("长输入应交管理者循环，不应命中捷径")
	}
}

func TestAnswerTargetPureDigitsMiss(t *testing.T) {
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "方案定了吗？", Ts: 100}},
		},
	}
	api := New(b)
	for _, in := range []string{"1", "12", "１２"} {
		if _, _, ok := api.AnswerTarget(in); ok {
			t.Fatalf("纯数字 %q 是命令层语义，不应命中捷径", in)
		}
	}
}

func TestAnswerTargetNoWaitingMiss(t *testing.T) {
	// 最后一条 agent 消息非问句、无选项列表 → 不算在提问。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": ansMsgs("c1", [2]string{"agent", "设计已完成，报告如下：\n1. 第一步\n2. 第二步"}),
		},
	}
	api := New(b)
	if _, _, ok := api.AnswerTarget("A"); ok {
		t.Fatal("无等待会话不应命中")
	}
}

func TestAnswerTargetAlreadyAnsweredMiss(t *testing.T) {
	// 最后一条可见消息是 user（问题已在会话内被回答过）→ 不得重复直投。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": ansMsgs("c1", [2]string{"agent", "方案定了吗？"}, [2]string{"user", "A"}),
		},
	}
	api := New(b)
	if _, _, ok := api.AnswerTarget("A"); ok {
		t.Fatal("问题已被回答（末条为 user）不应命中")
	}
}

func TestAnswerTargetOptionListNeedsTwo(t *testing.T) {
	// 仅 1 个字母选项行不算在等选择（避免普通正文误伤）。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "注意 A. 这只是说明"}},
		},
	}
	api := New(b)
	if _, _, ok := api.AnswerTarget("A"); ok {
		t.Fatal("单选项行不应视为在等选择")
	}
}

func TestAnswerTargetDigitListNotOptions(t *testing.T) {
	// 数字列表不是字母选项题；但结尾是问号仍命中。
	b := &fakeBackend{
		active: []Session{ansSession("c1", "屏幕抓取", "D:/ws/scr")},
		msgs: map[string][]Message{
			"c1": {{ID: 1, Kind: "agent", Text: "计划如下：\nA. 第一步\nB. 第二步\n要开始吗？"}},
		},
	}
	api := New(b)
	if _, _, ok := api.AnswerTarget("好"); !ok {
		t.Fatal("问句结尾应命中（数字/字母列表不影响问号判定）")
	}
}
