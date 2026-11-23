package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/agentapi"
	"github.com/yangk/kshell/internal/chat"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/hub"
	"github.com/yangk/kshell/internal/weixin"
)

// routeFakeExecutor 是命令层 Executor 的桌面测试替身：只记录 Send 与
// SessionRecentMessages，其余动作空实现。Console 用真实 hub.Console，
// 只把执行后端换成它，以便直接断言投递目标与文本。
type routeFakeExecutor struct {
	list     []hub.SessionRef
	statuses []hub.SessionStatus
	recent   map[string][]hub.Message // chatID → SessionRecentMessages 返回
	lastN    int                      // 最近一次 SessionRecentMessages 的条数

	sendCalls [][2]string
}

func (f *routeFakeExecutor) ListSessions() []hub.SessionRef { return f.list }

func (f *routeFakeExecutor) LastActivity() (int64, hub.SessionRef, bool) {
	return 0, hub.SessionRef{}, false
}

func (f *routeFakeExecutor) SwitchTo(string) error { return nil }

func (f *routeFakeExecutor) OpenSession(sessionID string) (hub.SessionRef, error) {
	for _, r := range f.list {
		if r.SessionID == sessionID {
			return r, nil
		}
	}
	return hub.SessionRef{}, fmt.Errorf("err.hub.no_session")
}

func (f *routeFakeExecutor) RecoverSession(string) (hub.SessionRef, bool) {
	return hub.SessionRef{}, false
}

func (f *routeFakeExecutor) EasyNew() (hub.SessionRef, error) { return hub.SessionRef{}, nil }

func (f *routeFakeExecutor) NewMenuOptions() (tools, workspaces, models []hub.MenuOption) {
	return nil, nil, nil
}

func (f *routeFakeExecutor) CreateNew(string, string, string) (hub.SessionRef, error) {
	return hub.SessionRef{}, nil
}

func (f *routeFakeExecutor) Stop(string) error { return nil }

func (f *routeFakeExecutor) ListModels(string) ([]hub.MenuOption, string, error) {
	return nil, "", nil
}

func (f *routeFakeExecutor) SetModel(string, string) error { return nil }

func (f *routeFakeExecutor) SearchSessions(string) []hub.SessionRef { return nil }

func (f *routeFakeExecutor) Send(chatID, text string) error {
	f.sendCalls = append(f.sendCalls, [2]string{chatID, text})
	return nil
}

func (f *routeFakeExecutor) GrantPermission(string, string, bool) error { return nil }

func (f *routeFakeExecutor) SessionStatuses() []hub.SessionStatus { return f.statuses }

func (f *routeFakeExecutor) Status() hub.ConsoleStatus { return hub.ConsoleStatus{} }

func (f *routeFakeExecutor) RecentMessages(int) []hub.Message { return nil }

func (f *routeFakeExecutor) SessionRecentMessages(chatID string, n int) []hub.Message {
	f.lastN = n
	return f.recent[chatID]
}

// exitSoonBackend 返回「进程已消失」的连接：watchExit 立即把会话标记为已退出
//（仍在册、仍出现在 ListChats/SessionStatuses 里）。配合 hub store 的
// Notification 消息可合成「perm 行 + Send 必败」的会话（ensureChatAlive 走
// rebuild，fixture 无磁盘会话与已装工具 → ErrToolNotRunnable），供捷径 Send
// 失败路径测试。
type exitSoonBackend struct{}

func (exitSoonBackend) Start(chat.Spec, acp.Handler) (chat.Conn, error) {
	return &exitSoonConn{fakeChatConn{waitCh: make(chan struct{})}}, nil
}

// exitSoonConn 复用 fakeChatConn 的握手行为，仅覆写 Wait/Close：Wait 立即返回
// 模拟进程退出；Close 空操作（退出已发生，不能重复关 waitCh——fakeChatConn.Close
// 会对预关 channel panic）。
type exitSoonConn struct {
	fakeChatConn
}

func (c *exitSoonConn) Wait() (int, error) { return 0, nil }
func (c *exitSoonConn) Close() error       { return nil }

// routeFixture 装配 fake App（真实 chat manager 提供 3 个活跃会话，供
// ListSessions 编号映射与捷径路径复用）+ 真 hub.Console + fake Executor。
type routeFixture struct {
	app  *App
	c    *hub.Console
	ex   *routeFakeExecutor
	refs []hub.SessionRef
}

func newRouteFixture(t *testing.T) *routeFixture {
	t.Helper()
	app := wxApp(t, nil)

	m := newChatManagerWith(func(string, ...any) {}, fakeChatBackend{}, nil, nil, nil, nil, nil)
	t.Cleanup(m.CloseAll)
	opens := []struct{ key, sid, ws, title string }{
		{"session:s1", "s1", "D:/w1", "甲"},
		{"session:s2", "s2", "D:/w2", "乙"},
		{"session:s3", "s3", "D:/w3", "丙"},
	}
	for _, o := range opens {
		if _, err := m.Open(o.key, chat.Info{
			Kind: chat.KindSession, SessionID: o.sid, Workspace: o.ws, Title: o.title, ToolID: "claude",
		}, chat.Spec{Path: "x"}, o.sid); err != nil {
			t.Fatalf("open %s: %v", o.key, err)
		}
	}

	app.mu.Lock()
	app.opts.Chats = m
	app.opts.Config = config.Default()
	app.opts.Config.Language = "zh-CN"
	app.mu.Unlock()

	refs := newWXExecutor(app).ListSessions()
	if len(refs) != 3 {
		t.Fatalf("应有 3 个会话, got %d: %+v", len(refs), refs)
	}

	ex := &routeFakeExecutor{list: append([]hub.SessionRef(nil), refs...)}
	c := hub.NewConsoleLang(ex, "zh-CN")
	app.mu.Lock()
	app.hubConsole = c
	app.mu.Unlock()
	return &routeFixture{app: app, c: c, ex: ex, refs: refs}
}

// TestRouteBriefsRealStates 覆盖 routeBriefs 的真实状态映射：statuses 命中的
// 行用真实 State，未命中（磁盘会话无活跃 chat）保留兜底（终端占用 gone /
// 其余 idle），编号保持 ListSessions 顺序不重排。routeBriefs 供 weixin.go 的
// RouteInput 降级路径使用（desktop 主路径已换管理者循环）。
func TestRouteBriefsRealStates(t *testing.T) {
	refs := []hub.SessionRef{
		{ChatID: "c1", SessionID: "s1", Key: "k1", Tool: "claude", Title: "甲", TerminalActive: true},
		{ChatID: "c2", SessionID: "s2", Key: "k2", Tool: "codex", Title: "乙"},
		{ChatID: "c3", SessionID: "s3", Key: "k3", Tool: "gemini", Title: "丙"},
		{ChatID: "c4", SessionID: "s4", Key: "k4", Tool: "cursor", Title: "丁"},
		{Tool: "claude", Title: "磁盘会话（无 ChatID）", TerminalActive: true},
	}
	statuses := []hub.SessionStatus{
		{Ref: hub.SessionRef{ChatID: "c1", SessionID: "s1"}, State: "running"},
		{Ref: hub.SessionRef{ChatID: "c2", SessionID: "s2"}, State: "perm"},
		{Ref: hub.SessionRef{ChatID: "c3", SessionID: "s3"}, State: "idle"},
	}
	got := routeBriefs(refs, statuses)
	if len(got) != len(refs) {
		t.Fatalf("briefs 条数 = %d, 期望 %d", len(got), len(refs))
	}
	wantState := []string{"running", "perm", "idle", "idle", "gone"}
	// 第 4 个（c4）不在 statuses：兜底 idle；第 5 个磁盘会话终端占用 → gone。
	for i, w := range wantState {
		if got[i].Status != w {
			t.Errorf("brief[%d].Status = %q, 期望 %q", i, got[i].Status, w)
		}
		if got[i].Num != i+1 {
			t.Errorf("brief[%d].Num = %d, 期望 %d（不重排）", i, got[i].Num, i+1)
		}
		if got[i].Title != refs[i].Title {
			t.Errorf("brief[%d].Title = %q, 期望 %q", i, got[i].Title, refs[i].Title)
		}
	}
	if got[0].Tool != "claude" {
		t.Errorf("brief[0].Tool = %q", got[0].Tool)
	}
}

// setPermSession 向 hub store 追加一条 Notification 事件 agent 消息，使
// wxExecutor.SessionStatuses 把该会话判为 perm（等待用户）。捷径与循环的
// 等待会话判定同源（State=="perm"，不引入问号启发）。
func setPermSession(t *testing.T, fx *routeFixture, ref hub.SessionRef) {
	t.Helper()
	store := fx.app.snapshot().HubStore
	if store == nil {
		t.Fatal("fixture 应装配 HubStore")
	}
	if err := store.Append(hub.Message{
		ChatID: ref.ChatID, Kind: "agent", Event: "Notification", Text: "等待权限确认",
	}); err != nil {
		t.Fatalf("append perm message: %v", err)
	}
}

// injectHubRunner 注入管理者循环桩并返回调用计数指针。
func injectHubRunner(fx *routeFixture, fn func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error)) *int {
	calls := 0
	fx.app.mu.Lock()
	fx.app.hubRunner = func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
		calls++
		return fn(ctx, input, opts)
	}
	fx.app.mu.Unlock()
	return &calls
}

// withHubSuspend 模拟 hub 渠道挂起反问在场（替换挂起探针），返回还原函数。
// 真实挂起态在 agentapi API 内部（unexported），desktop 循环桩无法触达，
// 测试经探针注入模拟「ask 已挂起」与「无挂起」两种语境。
func withHubSuspend(v bool) func() {
	prev := hubSuspendProbe
	hubSuspendProbe = func(*App, string) bool { return v }
	return func() { hubSuspendProbe = prev }
}

// lastUserMessage 取 hub store 里最后一条指定 ChatID 的用户消息（无则 ok=false）。
func lastUserMessage(t *testing.T, fx *routeFixture, chatID string) (hub.Message, bool) {
	t.Helper()
	store := fx.app.snapshot().HubStore
	if store == nil {
		t.Fatal("fixture 应装配 HubStore")
	}
	var found hub.Message
	ok := false
	for _, m := range store.List() {
		if m.Kind == "user" && m.ChatID == chatID {
			found = m
			ok = true
		}
	}
	return found, ok
}

// TestHubSmartSendRecordsHistory 覆盖 hub 历史落盘：用户原话进历史、思考/结论
// 以 hub_manager_* 消息落盘、捷径不重复落原话、失败只落原话。
func TestHubSmartSendRecordsHistory(t *testing.T) {
	t.Run("循环成功落原话与思考结论", func(t *testing.T) {
		fx := newRouteFixture(t)
		injectHubRunner(fx, func(_ context.Context, _ string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			opts.Progress(agentapi.LoopProgress{Tool: "list_sessions", Round: 1})
			opts.Progress(agentapi.LoopProgress{Tool: "send", Round: 2})
			return agentapi.RunResult{Replies: []string{"已把任务发给「甲」。"}, ToolSteps: 2}, nil
		})
		view, err := fx.app.HubSmartSend("req", "把任务发给甲")
		if err != nil || view.Pending {
			t.Fatalf("view=%+v err=%v", view, err)
		}
		msgs := fx.app.snapshot().HubStore.List()
		var userMsg, thinkMsg *hub.Message
		replies := 0
		for i := range msgs {
			m := msgs[i]
			if m.Kind == "user" && m.Text == "把任务发给甲" {
				userMsg = &msgs[i]
			}
			if m.Event == "hub_manager_think" {
				thinkMsg = &msgs[i]
			}
			if m.Event == "hub_manager_reply" && m.Text == "已把任务发给「甲」。" {
				replies++
			}
		}
		if userMsg == nil || userMsg.ChatID != "" {
			t.Fatalf("用户原话应落盘且无会话归因: %+v", msgs)
		}
		if thinkMsg == nil || thinkMsg.Text != "思考 2 步：查会话列表×1 · 投递×1" {
			t.Fatalf("思考消息应为聚合摘要: %+v", msgs)
		}
		if len(thinkMsg.Steps) != 2 || thinkMsg.Steps[0].Tool != "list_sessions" ||
			thinkMsg.Steps[1].Tool != "send" {
			t.Fatalf("思考消息应携带结构化 Steps: %+v", thinkMsg)
		}
		if replies != 1 {
			t.Fatalf("结论应落一条 hub_manager_reply: %+v", msgs)
		}
	})

	t.Run("思考链聚合摘要与结构化 Steps", func(t *testing.T) {
		fx := newRouteFixture(t)
		injectHubRunner(fx, func(_ context.Context, _ string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			opts.Progress(agentapi.LoopProgress{Tool: "list_sessions", Round: 1})
			for i := 0; i < 3; i++ {
				opts.Progress(agentapi.LoopProgress{Tool: "search_memory", Round: 2})
			}
			opts.Progress(agentapi.LoopProgress{Tool: "open_session", Round: 3})
			return agentapi.RunResult{Replies: []string{"完成"}}, nil
		})
		if _, err := fx.app.HubSmartSend("req", "查一下记忆再打开会话"); err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		var think *hub.Message
		for i := range fx.app.snapshot().HubStore.List() {
			m := fx.app.snapshot().HubStore.List()[i]
			if m.Event == "hub_manager_think" {
				think = &m
			}
		}
		if think == nil {
			t.Fatal("应落 hub_manager_think")
		}
		if !strings.Contains(think.Text, "思考 5 步") || !strings.Contains(think.Text, "查记忆×3") {
			t.Fatalf("聚合摘要不符: %q", think.Text)
		}
		if len(think.Steps) != 5 || think.Steps[0].Tool != "list_sessions" ||
			think.Steps[4].Tool != "open_session" {
			t.Fatalf("Steps 应保留原始 5 步: %+v", think.Steps)
		}
	})

	t.Run("循环失败只落原话", func(t *testing.T) {
		fx := newRouteFixture(t)
		injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, fmt.Errorf("boom")
		})
		if _, err := fx.app.HubSmartSend("req", "失败输入"); err != nil {
			t.Fatalf("HubSmartSend 失败应回落而非报错: %v", err)
		}
		var thinkOrReply bool
		var userOK bool
		for _, m := range fx.app.snapshot().HubStore.List() {
			if m.Kind == "user" && m.Text == "失败输入" {
				userOK = true
			}
			if m.Event == "hub_manager_think" || m.Event == "hub_manager_reply" {
				thinkOrReply = true
			}
		}
		if !userOK {
			t.Fatal("失败路径用户原话仍应落盘")
		}
		if thinkOrReply {
			t.Fatal("失败路径不应落思考/结论消息")
		}
	})

	t.Run("捷径直投不重复落原话但落回执", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Fatal("捷径命中不应进循环")
			return agentapi.RunResult{}, nil
		})
		setPermSession(t, fx, fx.refs[0])
		view, err := fx.app.HubSmartSend("req", "继续")
		if err != nil || view.Pending {
			t.Fatalf("捷径应直投: view=%+v err=%v", view, err)
		}
		if *calls != 0 {
			t.Fatal("捷径不应调用循环")
		}
		var users, replies int
		for _, m := range fx.app.snapshot().HubStore.List() {
			if m.Kind == "user" {
				users++
			}
			if m.Event == "hub_manager_reply" {
				replies++
			}
		}
		// user 消息仅来自捷径的 SendChatPrompt（真实发送链落盘），HubSmartSend 不得重复落；
		// 回执落一条 hub_manager_reply。
		if users != 1 {
			t.Fatalf("捷径应恰好一条 user 消息（发送链落盘），得到 %d", users)
		}
		if replies != 1 {
			t.Fatalf("捷径回执应落一条 hub_manager_reply，得到 %d", replies)
		}
	})
}

// TestRecordHubMessageManagerEventsSkipMirror：hub_manager_* 消息（含 ask
// 卡片）不出站镜像（微信桥路由器已自行推送结论/反问文案），普通 agent 消息
// 仍镜像。
func TestRecordHubMessageManagerEventsSkipMirror(t *testing.T) {
	a, _, rec := newHubTestApp(t)
	sink := make(chan hub.Message, 8)
	r := weixin.NewRuntime(newWXExecutor(a), "zh-CN")
	r.SetHubSink(func(mm hub.Message) { sink <- mm })
	a.mu.Lock()
	a.wx = r
	a.mu.Unlock()

	a.recordHubMessage(hub.Message{Kind: "agent", Event: "hub_manager_reply", Text: "结论"})
	a.recordHubMessage(hub.Message{Kind: "agent", Event: "hub_manager_ask", Text: "要发给哪个会话？"})
	a.recordHubMessage(hub.Message{Kind: "agent", Event: "done", Text: "普通回复"})
	select {
	case mm := <-sink:
		if mm.Event != "done" {
			t.Fatalf("镜像只应收到普通 agent 消息: %+v", mm)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("普通 agent 消息应出站镜像")
	}
	// hub_manager_reply 不进镜像：sink 中 done 已消费，再等即超时。
	select {
	case mm := <-sink:
		t.Fatalf("hub_manager 消息不应出站镜像: %+v", mm)
	case <-time.After(200 * time.Millisecond):
	}
	if rec.count("hub:changed") < 3 {
		t.Fatalf("三条消息都应 emit hub:changed: %v", rec.names)
	}
}

// TestHubSmartSend 覆盖桌面 Hub 管理者循环入口：回执回显/续轮衔接/降级回落。
func TestHubSmartSend(t *testing.T) {
	t.Run("循环成功回执回显", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"已把任务发给「甲」。"}, ToolSteps: 2}, nil
		})
		view, err := fx.app.HubSmartSend("req", "把构建任务发给修复登录那个会话")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("循环成功应 Pending=false")
		}
		if *calls != 1 {
			t.Fatalf("runner 调用 = %d, 期望 1", *calls)
		}
		if len(view.Replies) != 1 || view.Replies[0].Text != "已把任务发给「甲」。" {
			t.Fatalf("回执 = %+v", view.Replies)
		}
		if len(fx.ex.sendCalls) != 0 {
			t.Fatalf("desktop 主路径不直接投递（循环内 send 走 Backend）: %+v", fx.ex.sendCalls)
		}
	})

	t.Run("挂起反问落地，短输入自动续跑", func(t *testing.T) {
		fx := newRouteFixture(t)
		defer withHubSuspend(true)()
		injectHubRunner(fx, func(_ context.Context, input string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			if input == "发一下" {
				return agentapi.RunResult{
					Replies: []string{"要发给哪个会话？\n1. 甲\n2. 乙"},
					Ask:     &agentapi.AskPayload{Question: "要发给哪个会话？", Options: []string{"甲", "乙"}, Mode: "single"},
					Suspended: true,
				}, nil
			}
			return agentapi.RunResult{Replies: []string{"已发给甲"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "发一下")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("挂起反问应 Pending=false（卡片已落盘，回执照常回显）")
		}

		// 长输入：按新需求处理（agentapi Run 内部对长输入清挂起开新轮）。
		var gotInput string
		fx.app.mu.Lock()
		fx.app.hubRunner = func(_ context.Context, input string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			gotInput = input
			return agentapi.RunResult{Replies: []string{"好的"}}, nil
		}
		fx.app.mu.Unlock()
		long := strings.Repeat("这", 30)
		if _, err := fx.app.HubSmartSend("req", long); err != nil {
			t.Fatalf("长输入 HubSmartSend: %v", err)
		}
		if gotInput != long {
			t.Fatalf("长输入应作为新输入进循环, got %q", gotInput)
		}

		// 再次反问后短输入：反问语境仍在（探针模拟挂起在场），数字照常进循环续跑。
		fx.app.mu.Lock()
		fx.app.hubRunner = func(_ context.Context, input string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			if input == "再问一次" {
				return agentapi.RunResult{
					Replies: []string{"要发给哪个会话？\n1. 甲"},
					Ask:     &agentapi.AskPayload{Question: "要发给哪个会话？", Mode: "single"},
					Suspended: true,
				}, nil
			}
			gotInput = input
			return agentapi.RunResult{Replies: []string{"完成"}}, nil
		}
		fx.app.mu.Unlock()
		if _, err := fx.app.HubSmartSend("req", "再问一次"); err != nil {
			t.Fatalf("ask HubSmartSend: %v", err)
		}
		if _, err := fx.app.HubSmartSend("req", "1"); err != nil {
			t.Fatalf("短输入 HubSmartSend: %v", err)
		}
		if gotInput != "1" {
			t.Fatalf("反问语境短输入应进循环续跑, got %q", gotInput)
		}
	})

	t.Run("ErrLoopBusy 回落待选", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, agentapi.ErrLoopBusy
		})
		view, err := fx.app.HubSmartSend("req", "原文不能丢")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("ErrLoopBusy 应 Pending=true 交前端回落待选")
		}
		if *calls != 1 {
			t.Fatalf("runner 调用 = %d, 期望 1", *calls)
		}
		if len(fx.ex.sendCalls) != 0 {
			t.Fatalf("不得发送: %+v", fx.ex.sendCalls)
		}
	})

	t.Run("ErrLLMNotReady 挂起保留，恢复后短输入续跑", func(t *testing.T) {
		fx := newRouteFixture(t)
		defer withHubSuspend(true)()
		injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, agentapi.ErrLLMNotReady
		})
		if view, err := fx.app.HubSmartSend("req", "1"); err != nil || !view.Pending {
			t.Fatalf("ErrLLMNotReady 应 Pending=true: view=%+v err=%v", view, err)
		}
		// 挂起态归 agentapi 所有，desktop 错误路径不得破坏语境（探针保持在场）。
		if !hubSuspendProbe(fx.app, "hub") {
			t.Fatal("挂起语境应保留（用户配好模型后原反问仍在）")
		}
		// 恢复后下一短输入仍进循环续跑。
		var gotInput string
		fx.app.mu.Lock()
		fx.app.hubRunner = func(_ context.Context, input string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			gotInput = input
			return agentapi.RunResult{Replies: []string{"完成"}}, nil
		}
		fx.app.mu.Unlock()
		if _, err := fx.app.HubSmartSend("req", "1"); err != nil {
			t.Fatalf("恢复后 HubSmartSend: %v", err)
		}
		if gotInput != "1" {
			t.Fatalf("恢复后短输入应进循环续跑, got %q", gotInput)
		}
	})

	t.Run("模型未配（默认循环）回落待选", func(t *testing.T) {
		fx := newRouteFixture(t) // 未注入 hubRunner，走真实 AgentAPI().Run
		view, err := fx.app.HubSmartSend("req", "没配模型")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("模型未配（ErrLLMNotReady）应 Pending=true")
		}
		if len(fx.ex.sendCalls) != 0 {
			t.Fatalf("不得发送: %+v", fx.ex.sendCalls)
		}
	})

	t.Run("逃生门命令不进循环", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应到达"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "#g 1 hi")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("逃生门应 Pending=true 交前端走命令路径")
		}
		if *calls != 0 {
			t.Fatalf("逃生门不应调循环, calls=%d", *calls)
		}
	})

	t.Run("explain 不再命中逃生门（走循环）", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"解释如下"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "explain 一下这段报错")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || len(view.Replies) != 1 {
			t.Fatalf("explain 应进循环并回执: %+v", view)
		}
		if *calls != 1 {
			t.Fatalf("循环调用 = %d, 期望 1", *calls)
		}
	})

	t.Run("待选菜单挂起时让路", func(t *testing.T) {
		fx := newRouteFixture(t)
		// 先建立待选菜单（Busy=true）。
		if pick, err := fx.app.HubPickTarget("先选目标"); err != nil || !pick.Pending {
			t.Fatalf("fixture 应能建立待选菜单: view=%+v err=%v", pick, err)
		}
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应到达"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "菜单挂起中的文本")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("Busy 应 Pending=true")
		}
		if *calls != 0 {
			t.Fatalf("Busy 不应调循环, calls=%d", *calls)
		}
	})
}

// TestHubSmartSendShortcut 覆盖「继续类短确认」确定性捷径：唯一等待会话时
// 直投原文不经 LLM；零个/多个等待会话或续轮语境不进捷径。
func TestHubSmartSendShortcut(t *testing.T) {
	t.Run("「继续」唯一 perm 会话直投", func(t *testing.T) {
		fx := newRouteFixture(t)
		setPermSession(t, fx, fx.refs[0])
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "继续")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("捷径直投应 Pending=false")
		}
		if *calls != 0 {
			t.Fatalf("捷径不应进循环, calls=%d", *calls)
		}
		// Send 被调：hub store 落一条发往该会话的用户消息（SendChatPrompt 链路）。
		msg, ok := lastUserMessage(t, fx, fx.refs[0].ChatID)
		if !ok {
			t.Fatal("捷径应经 Send 投递用户原文（hub store 无用户消息）")
		}
		if msg.Text != "继续" {
			t.Fatalf("投递正文 = %q, 期望继续", msg.Text)
		}
		// 回执含会话名。
		want := fmt.Sprintf(hub.CmdText("zh-CN", "shortcut_sent"), "继续", "甲")
		if len(view.Replies) != 1 || view.Replies[0].Text != want {
			t.Fatalf("捷径回执 = %+v, want %q", view.Replies, want)
		}
	})

	t.Run("「好的」同样命中捷径", func(t *testing.T) {
		fx := newRouteFixture(t)
		setPermSession(t, fx, fx.refs[1])
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, nil
		})
		view, err := fx.app.HubSmartSend("req", "好的")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 0 {
			t.Fatalf("捷径应直投: pending=%v calls=%d", view.Pending, *calls)
		}
	})

	t.Run("英文 continue 唯一 perm 会话直投（捷径先于逃生门）", func(t *testing.T) {
		fx := newRouteFixture(t)
		setPermSession(t, fx, fx.refs[2])
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "Continue")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("英文 continue 命中捷径应 Pending=false（不得被逃生门拦下）")
		}
		if *calls != 0 {
			t.Fatalf("捷径不应进循环, calls=%d", *calls)
		}
		msg, ok := lastUserMessage(t, fx, fx.refs[2].ChatID)
		if !ok || msg.Text != "Continue" {
			t.Fatalf("捷径应直投原文（hub store 用户消息）: %v %+v", ok, msg)
		}
		want := fmt.Sprintf(hub.CmdText("zh-CN", "shortcut_sent"), "Continue", "丙")
		if len(view.Replies) != 1 || view.Replies[0].Text != want {
			t.Fatalf("捷径回执 = %+v, want %q", view.Replies, want)
		}
	})

	t.Run("英文 continue 零 perm 会话仍回落逃生门", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "continue")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("零 perm 时英文 continue 应回落逃生门（Pending=true）")
		}
		if *calls != 0 {
			t.Fatalf("逃生门不应进循环, calls=%d", *calls)
		}
		if len(fx.ex.sendCalls) != 0 {
			t.Fatalf("不得发送: %+v", fx.ex.sendCalls)
		}
	})

	t.Run("捷径 Send 失败回落待选且不进循环", func(t *testing.T) {
		fx := newRouteFixture(t)
		// 换「打开即退出」后端的 manager：会话已退出但在册 + Notification 消息
		// → SessionStatuses 判 perm，但 Send 链路 ensureChatAlive 重建必败
		//（fixture 无磁盘会话与已装工具）。
		m2 := newChatManagerWith(func(string, ...any) {}, exitSoonBackend{}, nil, nil, nil, nil, nil)
		t.Cleanup(m2.CloseAll)
		if _, err := m2.Open("session:gone", chat.Info{
			Kind: chat.KindSession, SessionID: "gone", Workspace: "D:/wx", Title: "丁", ToolID: "claude",
		}, chat.Spec{Path: "x"}, "gone"); err != nil {
			t.Fatalf("open gone: %v", err)
		}
		fx.app.mu.Lock()
		fx.app.opts.Chats = m2
		fx.app.mu.Unlock()
		refs := newWXExecutor(fx.app).ListSessions()
		if len(refs) != 1 {
			t.Fatalf("应有 1 个会话, got %d: %+v", len(refs), refs)
		}
		// 等 watchExit 真正标记退出（异步 goroutine），保证状态确定性。
		deadline := time.Now().Add(2 * time.Second)
		for {
			if info, ok := m2.Get(refs[0].ChatID); ok && info.Status == chat.StatusExited {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("会话未按预期退出")
			}
			time.Sleep(5 * time.Millisecond)
		}
		setPermSession(t, fx, refs[0])

		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "继续")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatalf("捷径 Send 失败应 Pending=true 回落待选: %+v", view)
		}
		if *calls != 0 {
			t.Fatalf("Send 失败不得再进循环（避免重复投递）, calls=%d", *calls)
		}
	})

	t.Run("两个等待会话不进捷径", func(t *testing.T) {
		fx := newRouteFixture(t)
		setPermSession(t, fx, fx.refs[0])
		setPermSession(t, fx, fx.refs[1])
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"请指定会话"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "继续")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || len(view.Replies) != 1 {
			t.Fatalf("多等待会话应进循环: %+v", view)
		}
		if *calls != 1 {
			t.Fatalf("应进循环, calls=%d", *calls)
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[0].ChatID); ok {
			t.Fatal("多等待会话时捷径不得直投")
		}
	})

	t.Run("零个等待会话不进捷径", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"没有等待中的会话"}}, nil
		})
		if _, err := fx.app.HubSmartSend("req", "继续"); err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if *calls != 1 {
			t.Fatalf("零等待会话应进循环, calls=%d", *calls)
		}
	})

	t.Run("反问语境下「继续」走续轮不走捷径", func(t *testing.T) {
		fx := newRouteFixture(t)
		defer withHubSuspend(true)()
		setPermSession(t, fx, fx.refs[0]) // 有唯一等待会话也不得劫持续轮
		injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"确认吗？"},
				Ask: &agentapi.AskPayload{Question: "确认吗？", Mode: "confirm"}, Suspended: true}, nil
		})
		if _, err := fx.app.HubSmartSend("req", "继续修吗"); err != nil {
			t.Fatalf("ask HubSmartSend: %v", err)
		}
		var gotInput string
		fx.app.mu.Lock()
		fx.app.hubRunner = func(_ context.Context, input string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			gotInput = input
			return agentapi.RunResult{Replies: []string{"收到"}}, nil
		}
		fx.app.mu.Unlock()
		if _, err := fx.app.HubSmartSend("req", "继续"); err != nil {
			t.Fatalf("续轮 HubSmartSend: %v", err)
		}
		if gotInput != "继续" {
			t.Fatal("反问语境下「继续」应以原话进循环续跑（Run 自动续轮）")
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[0].ChatID); ok {
			t.Fatal("续轮语境下捷径不得直投")
		}
	})
}

// appendQuestion 向 hub store 追加一条普通 agent 消息（非 Notification），
// 使该会话最后一条 agent 消息命中 AnswerTarget 的问句/选项题判定。
func appendQuestion(t *testing.T, fx *routeFixture, ref hub.SessionRef, text string) {
	t.Helper()
	store := fx.app.snapshot().HubStore
	if store == nil {
		t.Fatal("fixture 应装配 HubStore")
	}
	if err := store.Append(hub.Message{ChatID: ref.ChatID, Kind: "agent", Text: text}); err != nil {
		t.Fatalf("append question message: %v", err)
	}
}

// TestHubSmartSendAnswerShortcut 覆盖「短回答直投」捷径：无指向短输入 +
// 最近一条对话在提问（问句结尾或字母选项题）→ 直投原文不经 LLM（2026-11-23
// 用户口径：大概率是回答；截图事故里裸回「A」被管理者循环反问一轮）。
func TestHubSmartSendAnswerShortcut(t *testing.T) {
	t.Run("裸字母直投唯一提问会话", func(t *testing.T) {
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[0], "热键方案选哪个？")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("短回答捷径应 Pending=false")
		}
		if *calls != 0 {
			t.Fatalf("捷径不应进循环, calls=%d", *calls)
		}
		msg, ok := lastUserMessage(t, fx, fx.refs[0].ChatID)
		if !ok || msg.Text != "A" {
			t.Fatalf("捷径应直投原文（hub store 用户消息）: %v %+v", ok, msg)
		}
		want := fmt.Sprintf(hub.CmdText("zh-CN", "shortcut_sent"), "A", "甲")
		if len(view.Replies) != 1 || view.Replies[0].Text != want {
			t.Fatalf("捷径回执 = %+v, want %q", view.Replies, want)
		}
	})

	t.Run("选项题结尾非问号同样直投", func(t *testing.T) {
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[1], "设计已做彻底，但需你决定：\n- A. 坚持 Alt+A：接受热键失效。\n- B. 改为 Ctrl+Alt+A：多按一个键。\n你确认后，我再开工。")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "B")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 0 {
			t.Fatalf("选项题应直投: pending=%v calls=%d", view.Pending, *calls)
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[1].ChatID); !ok {
			t.Fatal("选项题应直投给提问会话")
		}
	})

	t.Run("多会话在问取最近提问者", func(t *testing.T) {
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[0], "旧问题定了吗？")
		appendQuestion(t, fx, fx.refs[1], "新问题要继续吗？") // 后追加 → Ts 更新
		injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("多会话在问应直投最近提问者")
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[1].ChatID); !ok {
			t.Fatal("应直投最近提问的乙")
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[0].ChatID); ok {
			t.Fatal("不得投给较早提问的甲")
		}
	})

	t.Run("长输入走管理者循环", func(t *testing.T) {
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[0], "方案定了吗？")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"循环结论"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "这个方案看起来不错，就按 A 方案来吧")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 1 {
			t.Fatalf("长输入应进循环: pending=%v calls=%d", view.Pending, *calls)
		}
	})

	t.Run("点名工作区末段走管理者循环", func(t *testing.T) {
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[0], "方案定了吗？") // 甲在 D:/w1
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"循环结论"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "w1 用A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 1 {
			t.Fatalf("点名目标应进循环: pending=%v calls=%d", view.Pending, *calls)
		}
	})

	t.Run("挂起反问语境让位续跑", func(t *testing.T) {
		fx := newRouteFixture(t)
		defer withHubSuspend(true)()
		appendQuestion(t, fx, fx.refs[0], "方案定了吗？")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"续跑结论"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 1 {
			t.Fatalf("挂起语境应续跑: pending=%v calls=%d", view.Pending, *calls)
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[0].ChatID); ok {
			t.Fatal("挂起语境下捷径不得直投")
		}
	})

	t.Run("零提问会话走管理者循环", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"循环结论"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 1 {
			t.Fatalf("无提问会话应进循环: pending=%v calls=%d", view.Pending, *calls)
		}
	})

	t.Run("逃生门词不进捷径回落待选", func(t *testing.T) {
		// @ 未命中目标（原样保留进智能入口）是命令意图：不得被字面投给提问
		// 会话，应经 IsDirectPass 回落待选（评审 I-1）。
		fx := newRouteFixture(t)
		appendQuestion(t, fx, fx.refs[0], "方案定了吗？")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "@未知")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatalf("逃生门词应回落待选: %+v", view)
		}
		if *calls != 0 {
			t.Fatalf("逃生门词不应进循环, calls=%d", *calls)
		}
		if _, ok := lastUserMessage(t, fx, fx.refs[0].ChatID); ok {
			t.Fatal("逃生门词不得直投给提问会话")
		}
	})

	t.Run("Send 失败回落管理者循环", func(t *testing.T) {
		// 会话已退出（ensureChatAlive 重建必败）：捷径 Send 失败 handled=false
		// → 落回既有降级路径（进循环），不静默丢正文。
		fx := newRouteFixture(t)
		m2 := newChatManagerWith(func(string, ...any) {}, exitSoonBackend{}, nil, nil, nil, nil, nil)
		t.Cleanup(m2.CloseAll)
		if _, err := m2.Open("session:gone", chat.Info{
			Kind: chat.KindSession, SessionID: "gone", Workspace: "D:/wx", Title: "丁", ToolID: "claude",
		}, chat.Spec{Path: "x"}, "gone"); err != nil {
			t.Fatalf("open gone: %v", err)
		}
		fx.app.mu.Lock()
		fx.app.opts.Chats = m2
		fx.app.mu.Unlock()
		refs := newWXExecutor(fx.app).ListSessions()
		if len(refs) != 1 {
			t.Fatalf("应有 1 个会话, got %d: %+v", len(refs), refs)
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			if info, ok := m2.Get(refs[0].ChatID); ok && info.Status == chat.StatusExited {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("会话未按预期退出")
			}
			time.Sleep(5 * time.Millisecond)
		}
		appendQuestion(t, fx, refs[0], "方案定了吗？")
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"循环结论"}}, nil
		})
		view, err := fx.app.HubSmartSend("req", "A")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if view.Pending || *calls != 1 {
			t.Fatalf("Send 失败应回落循环: pending=%v calls=%d", view.Pending, *calls)
		}
	})
}

// TestHubSmartSendProgressAndCancel 覆盖「思考态」后端契约：
//   - 循环前推 route 阶段、每次工具调用推 tool 阶段（payload 带 tool/round）；
//   - 回调型循环桩（模拟真实模型往返）在途中可被 CancelHubSmartSend 打断，
//     该轮返回 Cancelled 且不投递任何消息。
func TestHubSmartSendProgressAndCancel(t *testing.T) {
	t.Run("阶段事件按序推送且 payload 携带工具信息", func(t *testing.T) {
		fx := newRouteFixture(t)
		var events []hubProgress
		fx.app.mu.Lock()
		fx.app.opts.Emit = func(name string, data ...any) {
			if name != "hub:progress" || len(data) == 0 {
				return
			}
			if p, ok := data[0].(hubProgress); ok && p.ID == "r1" {
				events = append(events, p)
			}
		}
		fx.app.mu.Unlock()
		injectHubRunner(fx, func(_ context.Context, _ string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			if opts.Progress != nil {
				opts.Progress(agentapi.LoopProgress{Tool: "list_sessions", Round: 1})
				opts.Progress(agentapi.LoopProgress{Tool: "send", Round: 2})
			}
			return agentapi.RunResult{Replies: []string{"已发送"}, ToolSteps: 2}, nil
		})

		if _, err := fx.app.HubSmartSend("r1", "发给甲"); err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if len(events) != 3 {
			t.Fatalf("阶段事件 = %+v, 期望 3 条", events)
		}
		if events[0].Step != hubStepRoute {
			t.Fatalf("首事件 = %+v, 期望 route", events[0])
		}
		for i, want := range []struct{ tool string; round int }{{"list_sessions", 1}, {"send", 2}} {
			p := events[i+1]
			if p.Step != hubStepTool || p.Tool != want.tool || p.Round != want.round {
				t.Fatalf("tool 事件[%d] = %+v, 期望 tool=%s round=%d", i, p, want.tool, want.round)
			}
		}
	})

	t.Run("在途取消返回 Cancelled 且不投递", func(t *testing.T) {
		fx := newRouteFixture(t)
		inRoute := make(chan struct{})
		fx.app.mu.Lock()
		fx.app.hubRunner = func(ctx context.Context, _ string, _ agentapi.RunOpts) (agentapi.RunResult, error) {
			close(inRoute)
			// 等取消传播：真实模型请求同样以 ctx 结束
			<-ctx.Done()
			return agentapi.RunResult{}, ctx.Err()
		}
		fx.app.mu.Unlock()

		done := make(chan HubPickView, 1)
		go func() {
			view, _ := fx.app.HubSmartSend("r3", "先别发")
			done <- view
		}()
		<-inRoute
		fx.app.CancelHubSmartSend("r3")

		view := <-done
		if !view.Cancelled {
			t.Fatalf("取消后应返回 Cancelled, got %+v", view)
		}
		if view.Pending {
			t.Fatal("取消不应回落待选（Pending 必须为 false）")
		}
		if len(fx.ex.sendCalls) != 0 {
			t.Fatalf("取消后不得投递: %+v", fx.ex.sendCalls)
		}
	})

	t.Run("取消不存在的请求静默忽略", func(t *testing.T) {
		fx := newRouteFixture(t)
		fx.app.CancelHubSmartSend("")
		fx.app.CancelHubSmartSend("never-started")
	})
}

// TestHubSmartSendBusyGuard 覆盖管理者循环入口的在途守卫：循环调用期间并发
// 提交的第二次调用直接返回 Pending=true，不调循环、不清挂起语境（防重复投递）。
func TestHubSmartSendBusyGuard(t *testing.T) {
	fx := newRouteFixture(t)
	defer withHubSuspend(true)()

	// 循环桩：首次调用阻塞直到放行；若守卫失效第二次也进来，计数后立即返回。
	started := make(chan struct{})
	release := make(chan struct{})
	fx.app.mu.Lock()
	fx.app.hubRunner = func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
		select {
		case <-started:
			// 已有第一个调用在途：第二个并发调用不应到达这里，但若到达（守卫
			// 失效）也立即返回不阻塞，测试用后续断言失败。
			return agentapi.RunResult{Replies: []string{"不应到这"}}, nil
		default:
		}
		close(started)
		<-release
		return agentapi.RunResult{Replies: []string{"第一次问"},
			Ask: &agentapi.AskPayload{Question: "第一次问？", Mode: "single"}, Suspended: true}, nil
	}
	fx.app.mu.Unlock()

	first := make(chan HubPickView, 1)
	go func() {
		view, _ := fx.app.HubSmartSend("req", "第一次")
		first <- view
	}()

	// 等第一个调用真正进入循环（started 关闭即进入）。
	<-started

	// 并发第二次提交：应被在途守卫拦下，Pending=true。
	second, err := fx.app.HubSmartSend("req", "第二次")
	if err != nil {
		t.Fatalf("第二次 HubSmartSend: %v", err)
	}
	if !second.Pending {
		t.Fatal("在途期间第二次提交应 Pending=true")
	}

	// 挂起语境不被后到调用破坏：第一个调用挂起反问落地，探针应保持在场
	//（挂起态归 agentapi 所有，desktop 任何路径都不得清除）。
	close(release)
	view := <-first
	if view.Pending {
		t.Fatal("第一次调用应正常完成 Pending=false")
	}
	if !hubSuspendProbe(fx.app, "hub") {
		t.Fatal("挂起语境应保留（busy 期间不得破坏）")
	}
}

// TestHubSmartSendBareNumber 覆盖裸数字输入的语境分流（管理者 ask 反问编号
// 菜单后用户回数字曾经被前端劫持进命令层、续轮永远收不到答案）：
//   - ask 反问语境：数字自动续跑（Run 内部挂起分流），原话与回执落盘；
//   - 无语境：让位命令层（菜单/编号切换/no_mapping 语义），不喂 LLM、不落盘；
//   - 待选菜单挂起：让位命令层（Busy 让位原则，用户已显式转向命令流）。
func TestHubSmartSendBareNumber(t *testing.T) {
	t.Run("反问语境下数字续轮接管并落盘", func(t *testing.T) {
		fx := newRouteFixture(t)
		defer withHubSuspend(true)()
		// 第一轮 ask 落地（挂起反问在场）。
		injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"用哪个工具来跑？\n1. claude\n2. codebuddy"},
				Ask: &agentapi.AskPayload{Question: "用哪个工具来跑？", Options: []string{"claude", "codebuddy"}, Mode: "single"},
				Suspended: true}, nil
		})
		if _, err := fx.app.HubSmartSend("req", "新建任务"); err != nil {
			t.Fatalf("ask HubSmartSend: %v", err)
		}
		// 用户裸回数字：应进续轮（探针模拟挂起在场）。
		var gotInput string
		var gotOpts agentapi.RunOpts
		fx.app.mu.Lock()
		fx.app.hubRunner = func(_ context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			gotInput, gotOpts = input, opts
			return agentapi.RunResult{Replies: []string{"已用 codebuddy 新建会话并发送任务。"}}, nil
		}
		fx.app.mu.Unlock()
		view, err := fx.app.HubSmartSend("req", "2")
		if err != nil {
			t.Fatalf("数字续轮 HubSmartSend: %v", err)
		}
		if view.Pending {
			t.Fatal("反问语境下的数字应被续轮接管（Pending=false）")
		}
		if gotInput != "2" || gotOpts.Channel != "hub" {
			t.Fatalf("续轮参数不符: input=%q opts=%+v", gotInput, gotOpts)
		}
		var userMsg, replyMsg bool
		for _, m := range fx.app.snapshot().HubStore.List() {
			if m.Kind == "user" && m.Text == "2" {
				userMsg = true
			}
			if m.Event == "hub_manager_reply" && m.Text == "已用 codebuddy 新建会话并发送任务。" {
				replyMsg = true
			}
		}
		if !userMsg {
			t.Fatal("数字原话应落盘（消息流可见）")
		}
		if !replyMsg {
			t.Fatal("续轮回执应落盘")
		}
	})

	t.Run("无反问语境数字让位命令层", func(t *testing.T) {
		fx := newRouteFixture(t)
		// 未替换探针：走真实 AgentAPI().HasSuspendedAsk（无挂起 → false）。
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Fatal("无语境数字不得进管理者循环")
			return agentapi.RunResult{}, nil
		})
		view, err := fx.app.HubSmartSend("req", "2")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("无语境数字应 Pending=true 交前端回落命令层")
		}
		if *calls != 0 {
			t.Fatalf("runner 调用 = %d, 期望 0", *calls)
		}
		for _, m := range fx.app.snapshot().HubStore.List() {
			if m.Kind == "user" && m.Text == "2" {
				t.Fatal("让位路径不得落盘数字（可见性归命令层本地渲染）")
			}
		}
	})

	t.Run("待选挂起时数字让位命令层", func(t *testing.T) {
		fx := newRouteFixture(t)
		calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Fatal("待选挂起时数字不得进管理者循环")
			return agentapi.RunResult{}, nil
		})
		// 建立待选菜单（Console Busy）。
		if _, err := fx.app.HubPickTarget("先选目标"); err != nil {
			t.Fatalf("HubPickTarget: %v", err)
		}
		view, err := fx.app.HubSmartSend("req", "2")
		if err != nil {
			t.Fatalf("HubSmartSend: %v", err)
		}
		if !view.Pending {
			t.Fatal("待选挂起时数字应 Pending=true（Busy 让位）")
		}
		if *calls != 0 {
			t.Fatalf("runner 调用 = %d, 期望 0", *calls)
		}
	})
}

// TestHubSmartSendAskCard：挂起反问落地 → store 出现 hub_manager_ask 卡片
//（Ask 载荷完整），问题文本不再落 hub_manager_reply（卡片承载交互）。
func TestHubSmartSendAskCard(t *testing.T) {
	fx := newRouteFixture(t)
	injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
		return agentapi.RunResult{
			Replies: []string{"要发给哪个会话？\n1. 甲\n2. 乙"},
			Ask:     &agentapi.AskPayload{Question: "要发给哪个会话？", Options: []string{"甲", "乙"}, Mode: "single"},
			Suspended: true,
		}, nil
	})
	view, err := fx.app.HubSmartSend("req", "发一下")
	if err != nil {
		t.Fatalf("HubSmartSend: %v", err)
	}
	if view.Pending {
		t.Fatal("挂起反问应 Pending=false（前端清草稿，卡片承载交互）")
	}
	var askCard *hub.Message
	for i := range fx.app.snapshot().HubStore.List() {
		m := fx.app.snapshot().HubStore.List()[i]
		if m.Event == "hub_manager_ask" {
			askCard = &m
		}
	}
	if askCard == nil {
		t.Fatal("应落 hub_manager_ask 卡片")
	}
	if askCard.Text != "要发给哪个会话？" || askCard.Ask == nil ||
		askCard.Ask.Question != "要发给哪个会话？" ||
		askCard.Ask.Mode != "single" || len(askCard.Ask.Options) != 2 {
		t.Fatalf("卡片载荷不符: %+v", askCard)
	}
	for _, m := range fx.app.snapshot().HubStore.List() {
		if m.Event == "hub_manager_reply" && strings.Contains(m.Text, "要发给哪个会话") {
			t.Fatalf("反问问题不得落 hub_manager_reply（卡片承载）: %+v", m)
		}
	}
}

// TestHubAskAnswer：反问卡片交互答复 → Resume 续跑 → 结论落盘、卡片标记
// 已答复、思考链落盘；答复本身不落 user 消息（卡片交互不进 hub 历史 user 流，
// 自由文本答复走 HubSmartSend 才正常落盘）。
func TestHubAskAnswer(t *testing.T) {
	fx := newRouteFixture(t)
	defer withHubSuspend(true)()
	var resumeInput string
	injectHubRunner(fx, func(_ context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
		if input == "新建任务" {
			opts.Progress(agentapi.LoopProgress{Tool: "list_sessions", Round: 1})
			return agentapi.RunResult{
				Replies: []string{"用哪个工具？\n1. claude\n2. codebuddy"},
				Ask:     &agentapi.AskPayload{Question: "用哪个工具？", Options: []string{"claude", "codebuddy"}, Mode: "single"},
				Suspended: true,
			}, nil
		}
		// Resume 续跑桩：确认编号后走两步工具并给出结论。
		resumeInput = input
		opts.Progress(agentapi.LoopProgress{Tool: "create_session", Round: 1})
		opts.Progress(agentapi.LoopProgress{Tool: "send", Round: 2})
		return agentapi.RunResult{Replies: []string{"已用 codebuddy 新建会话并发送任务。"}}, nil
	})
	if _, err := fx.app.HubSmartSend("req", "新建任务"); err != nil {
		t.Fatalf("ask HubSmartSend: %v", err)
	}
	view, err := fx.app.HubAskAnswer("req", "1")
	if err != nil {
		t.Fatalf("HubAskAnswer: %v", err)
	}
	if view.Pending || len(view.Replies) != 1 ||
		view.Replies[0].Text != "已用 codebuddy 新建会话并发送任务。" {
		t.Fatalf("续跑结论应回显: %+v", view)
	}
	if resumeInput != "1" {
		t.Fatalf("Resume 应收到答复原文, got %q", resumeInput)
	}
	msgs := fx.app.snapshot().HubStore.List()
	var think, reply, askCard *hub.Message
	var askCount int
	for i := range msgs {
		m := msgs[i]
		if m.Event == "hub_manager_ask" {
			askCard = &msgs[i]
			askCount++
		}
		if m.Event == "hub_manager_reply" && m.Text == "已用 codebuddy 新建会话并发送任务。" {
			reply = &msgs[i]
		}
		if m.Event == "hub_manager_think" {
			think = &msgs[i]
		}
	}
	if askCount != 1 {
		t.Fatalf("应恰好一张反问卡片, got %d", askCount)
	}
	if askCard == nil || askCard.Status != hub.StatusAnswered {
		t.Fatalf("答复后卡片应标记 answered: %+v", askCard)
	}
	if reply == nil {
		t.Fatal("结论应落盘 hub_manager_reply")
	}
	if think == nil || len(think.Steps) != 2 ||
		think.Steps[0].Tool != "create_session" || think.Steps[1].Tool != "send" {
		t.Fatalf("续跑思考链应落盘且含 Steps: %+v", think)
	}
	for _, m := range msgs {
		if m.Kind == "user" && m.Text == "1" {
			t.Fatal("卡片交互答复不得落 user 消息（自由文本走 HubSmartSend 才落盘）")
		}
	}
}

// TestHubAskAnswerNoSuspend：无挂起时卡片答复返回错误（前端提示「反问已过期」）；
// 空白答复直接拒绝。
func TestHubAskAnswerNoSuspend(t *testing.T) {
	t.Run("无挂起返回过期错误", func(t *testing.T) {
		fx := newRouteFixture(t) // 未注桩：走真实 AgentAPI().Resume → ErrNoSuspend
		_, err := fx.app.HubAskAnswer("req", "1")
		if !errors.Is(err, agentapi.ErrNoSuspend) {
			t.Fatalf("无挂起期望 ErrNoSuspend, got %v", err)
		}
	})
	t.Run("空白答复报错", func(t *testing.T) {
		fx := newRouteFixture(t)
		if _, err := fx.app.HubAskAnswer("req", "   "); err == nil {
			t.Fatal("空白答复应报错")
		}
	})
}

// TestHubAskAnswerBusy：在途处理期间（smartBusy 置位）卡片答复静默回落
// Pending=true，不进循环、不清挂起。
func TestHubAskAnswerBusy(t *testing.T) {
	fx := newRouteFixture(t)
	defer withHubSuspend(true)()
	calls := injectHubRunner(fx, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
		t.Fatal("busy 期间卡片答复不得进循环")
		return agentapi.RunResult{}, nil
	})
	fx.app.mu.Lock()
	fx.app.smartBusy = true
	fx.app.mu.Unlock()
	view, err := fx.app.HubAskAnswer("req", "1")
	if err != nil {
		t.Fatalf("busy 应静默回落而非报错: %v", err)
	}
	if !view.Pending {
		t.Fatal("在途期间卡片答复应 Pending=true")
	}
	if *calls != 0 {
		t.Fatalf("runner 调用 = %d, 期望 0", *calls)
	}
}
