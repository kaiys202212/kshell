package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
)

// fakeConn 按脚本记录调用；Wait 阻塞到 Close（模拟真实进程生命周期）。
type fakeConn struct {
	mu              sync.Mutex
	newStart        acp.SessionStart
	loadErr         error
	promptErr       error
	promptErrs      []error // 按调用序号返回错误；缺省回退 promptErr
	deadOnPromptErr bool    // 非 nil 时 Prompt 出错即把连接标记为已死（模拟进程退出）
	dead            bool
	stderrOnPrompt  []string // 按调用序号在 Prompt 内追加 stderr（模拟真实时序）
	stop            string
	stderr          string
	cancelled       []string
	closed          bool
	waitCh          chan struct{}
	waitOnce        sync.Once

	promptGate   chan struct{}        // 非 nil 时 Prompt 阻塞等待，直到收到信号或 Close
	prompts      []string             // 记录每次 Prompt 的展开文本（断言投递顺序）
	promptBlocks [][]acp.ContentBlock // 记录每次 Prompt 的原始 blocks（断言附件形态）
	modelErr     error
	modelCalls   []string
	setModelGate chan struct{} // 非 nil 时 SetModel 阻塞等待，直到收到信号或 ctx 取消（模拟 agent 不应答）

	configSet   []acp.SessionConfigOption // SetConfigOption 返回值（模拟 agent 返回的完整配置状态）
	configCalls []string                  // 记录每次 SetConfigOption 的 configID=value

	initGate   chan struct{} // 非 nil 时 Initialize 阻塞等待，模拟握手耗时
	initSet    bool
	initResult acp.InitializeResult

	newAuthN  int      // >0 时 NewSession 前 N 次返回 authRequired（模拟未登录脚本）
	loadAuthN int      // 同上，作用于 LoadSession
	newCalls  int      // NewSession 调用次数（断言 -32000 后重试恰好一次）
	loadCalls int      // LoadSession 调用次数
	authCalls []string // 记录每次 Authenticate 的 methodID
	authErr   error    // 非 nil 时 Authenticate 返回该错误
}

func (c *fakeConn) Initialize(ctx context.Context) (acp.InitializeResult, error) {
	if c.initGate != nil {
		// 模拟真实 acp.Agent.call：ctx 取消时返回 DeadlineExceeded（握手挂死超时依赖此行为）
		select {
		case <-c.initGate:
		case <-ctx.Done():
			return acp.InitializeResult{}, ctx.Err()
		}
	}
	if c.initSet {
		return c.initResult, nil
	}
	return acp.InitializeResult{ProtocolVersion: 1, AgentCapabilities: acp.AgentCapabilities{LoadSession: true}}, nil
}
func (c *fakeConn) NewSession(ctx context.Context, cwd string) (acp.SessionStart, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.newCalls++
	if c.newAuthN > 0 {
		c.newAuthN--
		return acp.SessionStart{}, &acp.RPCError{Code: acp.ErrCodeAuthRequired, Message: "authRequired"}
	}
	if c.newStart.SessionID == "" {
		c.newStart.SessionID = "sess-new"
	}
	return c.newStart, nil
}
func (c *fakeConn) LoadSession(ctx context.Context, sessionID, cwd string) (acp.SessionStart, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadCalls++
	if c.loadAuthN > 0 {
		c.loadAuthN--
		return acp.SessionStart{}, &acp.RPCError{Code: acp.ErrCodeAuthRequired, Message: "authRequired"}
	}
	start := c.newStart
	if start.SessionID == "" {
		start.SessionID = sessionID
	}
	return start, c.loadErr
}

// Authenticate 记录 methodID 并按脚本应答（断言登录流程用）。
func (c *fakeConn) Authenticate(ctx context.Context, methodID string) error {
	c.mu.Lock()
	c.authCalls = append(c.authCalls, methodID)
	err := c.authErr
	c.mu.Unlock()
	return err
}
func (c *fakeConn) Prompt(ctx context.Context, sessionID string, blocks []acp.ContentBlock) (string, error) {
	c.mu.Lock()
	call := len(c.prompts)
	c.promptBlocks = append(c.promptBlocks, blocks)
	c.prompts = append(c.prompts, flattenBlocks(blocks))
	err := c.promptErr
	if call < len(c.promptErrs) {
		err = c.promptErrs[call]
	}
	if err != nil && c.deadOnPromptErr {
		c.dead = true
	}
	if call < len(c.stderrOnPrompt) {
		c.stderr += c.stderrOnPrompt[call]
	}
	gate := c.promptGate
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if c.stop == "" {
		c.stop = "end_turn"
	}
	return c.stop, err
}

// promptCount 取某连接的 Prompt 调用次数（断言投递顺序用）。
func (c *fakeConn) promptCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.prompts)
}
func (c *fakeConn) SetModel(ctx context.Context, sessionID, modelID string) error {
	c.mu.Lock()
	c.modelCalls = append(c.modelCalls, modelID)
	gate := c.setModelGate
	c.mu.Unlock()
	if gate != nil {
		// 模拟真实 acp.Agent.call：ctx 取消时返回取消原因（超时挂死依赖此行为）
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.modelErr
}
func (c *fakeConn) SetConfigOption(_ context.Context, _, configID, value string) ([]acp.SessionConfigOption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.configCalls = append(c.configCalls, configID+"="+value)
	return c.configSet, nil
}
func (c *fakeConn) Cancel(sessionID string) error {
	c.mu.Lock()
	c.cancelled = append(c.cancelled, sessionID)
	c.mu.Unlock()
	return nil
}
func (c *fakeConn) Stderr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stderr
}

func (c *fakeConn) StderrLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.stderr)
}

func (c *fakeConn) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.dead
}
func (c *fakeConn) Wait() (int, error) {
	<-c.waitCh
	return 0, nil
}
func (c *fakeConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.waitOnce.Do(func() { close(c.waitCh) })
	return nil
}

// crash 模拟进程异常退出：只结束 Wait，不经过 Manager.Close。
func (c *fakeConn) crash() {
	c.waitOnce.Do(func() { close(c.waitCh) })
}

type fakeBackend struct {
	conn     *fakeConn
	err      error
	last     acp.Handler
	lastSpec Spec
}

func (b *fakeBackend) Start(spec Spec, h acp.Handler) (Conn, error) {
	b.last = h
	b.lastSpec = spec
	if b.err != nil {
		return nil, b.err
	}
	return b.conn, nil
}

type collector struct {
	mu         sync.Mutex
	updates    []Update
	permission *PermissionRequest
	permCh     chan string
}

func (c *collector) onUpdate(id string, u Update) {
	c.mu.Lock()
	c.updates = append(c.updates, u)
	c.mu.Unlock()
}
func (c *collector) onPermission(id string, r PermissionRequest) {
	c.mu.Lock()
	c.permission = &r
	c.mu.Unlock()
	if c.permCh != nil {
		c.permCh <- r.RequestID
	}
}
func (c *collector) onExit(id string, code int, errMsg string) {}

func newTestManager(t *testing.T) (*Manager, *fakeBackend, *collector) {
	t.Helper()
	b := &fakeBackend{conn: &fakeConn{waitCh: make(chan struct{})}}
	c := &collector{}
	m := NewManager(b, c.onUpdate, c.onPermission, c.onExit)
	return m, b, c
}

// TestSessionIDUniqueAcrossManagers 回归测试：会话 ID 必须跨 Manager 实例（等价
// 跨进程重启）不重复。旧实现用纯递增序列 c1/c2/...，重启后归零，落盘的 chatId
// （如需求绑定）会撞上新一轮的同名 ID，导致新会话被误展示为历史需求的绑定会话。
func TestSessionIDUniqueAcrossManagers(t *testing.T) {
	idOf := func(key string) string {
		m, _, _ := newTestManager(t)
		info, err := m.Open(key, Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		return info.ID
	}
	id1 := idOf("new:1")
	id2 := idOf("new:1")
	if id1 == id2 {
		t.Fatalf("不同 Manager 实例生成了相同会话 ID: %q", id1)
	}
	// 同一 Manager 内序列仍单调：两次 Open 的 ID 必须不同
	m, _, _ := newTestManager(t)
	a, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open a: %v", err)
	}
	b, err := m.Open("new:2", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open b: %v", err)
	}
	if a.ID == b.ID {
		t.Fatalf("同一 Manager 内会话 ID 重复: %q", a.ID)
	}
}

// Open 必须把聊天 ID/工具写进 Spec.Label：acp 层进程退出日志靠它归因，
// 否则 desktop.log 里的 agent 退出无法对应到具体聊天。
func TestManagerOpenSetsSpecLabel(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", ToolID: "cursor"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	want := info.ID + "/cursor"
	if b.lastSpec.Label != want {
		t.Fatalf("Spec.Label = %q, want %q", b.lastSpec.Label, want)
	}
}

// 握手期 agent 进程死亡（failPending 上抛 -32603 exit status/EOF、连接已关闭）
// 必须映射成稳定 wire key，前端才能翻译；业务性 -32603 原样透传。
func TestWrapHandshakeErrAgentDied(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"exit status", &acp.RPCError{Code: -32603, Message: "exit status 1"}, "err.chat.agent_died"},
		{"eof", &acp.RPCError{Code: -32603, Message: "EOF"}, "err.chat.agent_died"},
		{"closed", errors.New("err.acp.closed"), "err.chat.agent_died"},
		{"timeout", context.DeadlineExceeded, "err.chat.handshake_timeout"},
		{"business internal", &acp.RPCError{Code: -32603, Message: "model overloaded"}, "acp rpc error -32603: model overloaded"},
		{"other", errors.New("boom"), "boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := wrapHandshakeErr(tc.err).Error()
			if got != tc.want {
				t.Fatalf("wrapHandshakeErr(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestManagerOpenNewAndPrompt(t *testing.T) {
	m, _, c := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", Title: "新会话"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Info.SessionID 只存磁盘会话 ID：新建聊天的 ACP 内部 ID（sess-new）不写入，留空等扫描回填
	if info.Status != StatusReady || info.SessionID != "" {
		t.Fatalf("info = %+v", info)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		found := false
		for _, u := range c.updates {
			if u.Type == "turn_done" {
				found = true
			}
		}
		c.mu.Unlock()
		if found {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no turn_done; updates=%+v", c.updates)
}

// 异常 stopReason（refusal 等）时 turn_done 必须附带 agent stderr 尾部：
// 上游 CLI 把 429 等 API 错误映射成 refusal，具体原因只在 stderr 里。
func TestManagerTurnDoneAttachesStderrTail(t *testing.T) {
	b := &fakeBackend{conn: &fakeConn{
		waitCh:         make(chan struct{}),
		stop:           "refusal",
		stderrOnPrompt: []string{"2026-10-16 10:00:00 error: 429 Requests are too frequent. Please retry"},
	}}
	c := &collector{}
	m := NewManager(b, c.onUpdate, c.onPermission, c.onExit)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var done Update
		found := false
		for _, u := range c.updates {
			if u.Type == "turn_done" {
				done, found = u, true
			}
		}
		c.mu.Unlock()
		if found {
			if done.StopReason != "refusal" {
				t.Fatalf("StopReason = %q", done.StopReason)
			}
			if !strings.Contains(done.Text, "429") {
				t.Fatalf("turn_done.Text 缺 stderr 内容：%q", done.Text)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no turn_done; updates=%+v", c.updates)
}

// 正常结束（end_turn）不附 stderr：避免把调试日志噪声灌进时间线。
func TestManagerTurnDoneEndTurnNoStderr(t *testing.T) {
	m, _, c := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var done Update
		found := false
		for _, u := range c.updates {
			if u.Type == "turn_done" {
				done, found = u, true
			}
		}
		c.mu.Unlock()
		if found {
			if done.Text != "" {
				t.Fatalf("end_turn 不应附 stderr，Text=%q", done.Text)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no turn_done; updates=%+v", c.updates)
}

func TestManagerPromptEmitsUserMessage(t *testing.T) {
	m, _, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := m.Prompt(info.ID, "hello world"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	// 实时轮次不回显用户消息，客户端必须自己补一条（否则响应期间界面全空）
	got := m.History(info.ID)
	found := false
	for _, u := range got {
		if u.Type == "user" && u.Text == "hello world" {
			found = true
		}
	}
	if !found {
		t.Fatalf("user message not appended; history=%+v", got)
	}
}

func TestManagerLoadReplay(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("session:s1", Info{Kind: KindSession, SessionID: "s1", Workspace: "/w"}, Spec{Path: "x"}, "s1")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	raw := json.RawMessage(`{"sessionUpdate":"user_message_chunk","messageId":"m0","content":{"type":"text","text":"old"}}`)
	b.last.SessionUpdate("s1", raw)
	got := m.History(info.ID)
	if len(got) == 0 || got[0].Type != "user" || got[0].Text != "old" {
		t.Fatalf("history = %+v", got)
	}
}

// TurnText 累计当前回合 assistant 正文：maxHistory 窗口驱逐把回合开头挤出
// history 时，TurnText 仍含全部分片（done 摘要不再被截断）；新回合起轮清零。
func TestTurnTextSurvivesHistoryWindowEviction(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("session:s1", Info{Kind: KindSession, SessionID: "s1", Workspace: "/w"}, Spec{Path: "x"}, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	// 灌超过 maxHistory 的 assistant 分片：history 只留尾部，turnText 全量累计
	for i := 0; i < maxHistory+50; i++ {
		b.last.SessionUpdate("s1", json.RawMessage(fmt.Sprintf(
			`{"sessionUpdate":"agent_message_chunk","messageId":"a%d","content":{"type":"text","text":"片段%d"}}`, i, i)))
	}
	if got := len(m.History(info.ID)); got != maxHistory {
		t.Fatalf("history 应被窗口截断到 %d，得到 %d", maxHistory, got)
	}
	got := m.TurnText(info.ID)
	if !strings.Contains(got, "片段0") || !strings.Contains(got, fmt.Sprintf("片段%d", maxHistory+49)) {
		t.Fatalf("TurnText 应含窗口外最早与最新分片: len=%d head=%q", len(got), got[:min(60, len(got))])
	}
	// 新回合起轮清零
	if err := m.Prompt(info.ID, "第二轮"); err != nil {
		t.Fatal(err)
	}
	if got := m.TurnText(info.ID); got != "" {
		t.Fatalf("新回合 TurnText 应清零，得到 %q", got)
	}
}

// load 重放的历史分片不带 turn_done：投递新输入前必须先在时间线补一个回合
// 边界哨兵，否则 done 摘要（lastAssistantText）会把重放的旧轮正文拼进本轮
// Summary。哨兵只进 history 不出站推送（避免 desktop 侧触发空气泡通知）。
func TestManagerLoadReplayGetsTurnBoundaryBeforeNewPrompt(t *testing.T) {
	m, b, c := newTestManager(t)
	info, err := m.Open("session:s1", Info{Kind: KindSession, SessionID: "s1", Workspace: "/w"}, Spec{Path: "x"}, "s1")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// agent 重放旧轮（无 turn_done）
	b.last.SessionUpdate("s1", json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"old"}}`))
	b.last.SessionUpdate("s1", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"旧回复"}}`))
	if err := m.Prompt(info.ID, "新输入"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	h := m.History(info.ID)
	var replayIdx, boundaryIdx, newUserID = -1, -1, -1
	for i, u := range h {
		switch {
		case u.Type == "assistant" && u.Text == "旧回复":
			if replayIdx < 0 {
				replayIdx = i
			}
		case u.Type == "turn_done":
			// 取重放内容后的第一个 turn_done（即边界哨兵）；新回合的收尾
			// turn_done 由异步 turn 泵落位，读 History 时是否已写入取决于
			// 调度，取最后一个会让断言变成竞态（2026-11-11 修复错绑时显形）。
			if boundaryIdx < 0 {
				boundaryIdx = i
			}
		case u.Type == "user" && u.Text == "新输入":
			newUserID = i
		}
	}
	if replayIdx < 0 || newUserID < 0 {
		t.Fatalf("前置分片缺失: history=%+v", h)
	}
	if boundaryIdx < 0 || boundaryIdx <= replayIdx || boundaryIdx >= newUserID {
		t.Fatalf("重放旧轮与新输入之间应有 turn_done 边界: replay=%d boundary=%d newUser=%d", replayIdx, boundaryIdx, newUserID)
	}
	// 哨兵不得出站推送（否则 desktop 的 turn_done 处理会多触发一条 done 通知）
	for _, u := range c.updates {
		if u.Type == "turn_done" && u.StopReason == "replay_boundary" {
			t.Fatalf("哨兵 turn_done 不应出站推送给前端: %+v", u)
		}
	}
}

func TestManagerPermissionRoundTrip(t *testing.T) {
	m, b, c := newTestManager(t)
	c.permCh = make(chan string, 1)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.PermissionOutcome, 1)
	go func() {
		out, _ := b.last.RequestPermission(context.Background(), "sess-new", "77", acp.RequestPermissionParams{
			SessionID: "sess-new",
			ToolCall:  acp.ToolCall{ToolCallID: "c1", Title: "Write"},
			Options:   []acp.PermissionOption{{OptionID: "allow", Name: "Allow", Kind: "allow_once"}},
		})
		done <- out
	}()
	reqID := <-c.permCh
	if err := m.RespondPermission(info.ID, reqID, "allow"); err != nil {
		t.Fatalf("respond: %v", err)
	}
	select {
	case out := <-done:
		if out.Outcome != "selected" || out.OptionID != "allow" {
			t.Fatalf("outcome %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("permission not resolved")
	}
}

func TestManagerAutoAllowPermission(t *testing.T) {
	m, b, c := newTestManager(t)
	c.permCh = make(chan string, 1)
	m.SetAutoAllowPermission(func() bool { return true })
	_, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.PermissionOutcome, 1)
	go func() {
		out, _ := b.last.RequestPermission(context.Background(), "sess-new", "auto", acp.RequestPermissionParams{
			SessionID: "sess-new",
			Options:   []acp.PermissionOption{{OptionID: "allow", Name: "Allow", Kind: "allow_once"}},
		})
		done <- out
	}()
	select {
	case <-c.permCh:
		t.Fatal("auto-allow 不应发 chat:permission")
	case out := <-done:
		if out.Outcome != "selected" || out.OptionID != "allow" {
			t.Fatalf("outcome %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("auto-allow 未完成")
	}
}

func TestManagerCloseCancelsPendingPermission(t *testing.T) {
	m, b, c := newTestManager(t)
	c.permCh = make(chan string, 1)
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	done := make(chan acp.PermissionOutcome, 1)
	go func() {
		out, _ := b.last.RequestPermission(context.Background(), "sess-new", "88", acp.RequestPermissionParams{SessionID: "sess-new"})
		done <- out
	}()
	<-c.permCh
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case out := <-done:
		if out.Outcome != "cancelled" {
			t.Fatalf("outcome %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending permission not cancelled on close")
	}
}

// TestManagerCloseRemovesFromList：主动关闭应从 List 摘除。
// 前端关闭页签后会在 scan:done 时用 ListChats 整表重建镜像；若 Close 只标 exited
// 仍留在 List 里，已关的聊天页签会被「复活」。
func TestManagerCloseRemovesFromList(t *testing.T) {
	m, _, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("重复 Close 应幂等: %v", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("Close 后 List 应为空, got %+v", got)
	}
}

// 握手挂死保护：Initialize 永不应答（已知 codebuddy --acp session/new 死锁场景）时，
// Open 必须在超时后返回错误，而不是永久挂起 Wails 绑定 goroutine。
func TestManagerOpenHandshakeTimeout(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.initGate = make(chan struct{}) // 卡死 Initialize，永不放行
	defer close(b.conn.initGate)          // 测试结束后放行，避免 goroutine 泄漏

	// 缩短握手超时，避免测试实等 30s
	old := handshakeTimeout
	handshakeTimeout = 500 * time.Millisecond
	defer func() { handshakeTimeout = old }()

	done := make(chan error, 1)
	go func() {
		_, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("握手挂死时 Open 应返回错误")
		}
		if !strings.Contains(err.Error(), "err.chat.handshake_timeout") {
			t.Fatalf("应返回握手超时 wire key, got %v", err)
		}
		// 失败会话不得留幽灵
		if got := m.List(); len(got) != 0 {
			t.Fatalf("failed open left ghost sessions: %+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Open 在握手挂死时未超时返回（永久挂起）")
	}
}

// handshakeTimeoutFor 按工具选超时:cursor 命中 slow 值,其余命中默认值。
// 通过临时改两个 var 到可区分的值断言路由正确。
func TestHandshakeTimeoutFor(t *testing.T) {
	oldDef, oldSlow := handshakeTimeout, handshakeTimeoutSlow
	handshakeTimeout, handshakeTimeoutSlow = 30*time.Second, 120*time.Second
	defer func() { handshakeTimeout, handshakeTimeoutSlow = oldDef, oldSlow }()

	if got := handshakeTimeoutFor("cursor"); got != 120*time.Second {
		t.Fatalf("cursor 应命中 slow 超时, got %v", got)
	}
	for _, id := range []string{"claude", "codex", "codebuddy", "", "unknown"} {
		if got := handshakeTimeoutFor(id); got != 30*time.Second {
			t.Fatalf("工具 %q 应命中默认超时, got %v", id, got)
		}
	}
}

// cursor 握手用 slow 超时:默认超时已到点时,cursor 会话不得被误杀;
// slow 超时到点后才按 wire key 失败(与默认路径同一出口)。
func TestManagerOpenHandshakeTimeoutCursorSlow(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.initGate = make(chan struct{}) // 卡死 Initialize,模拟握手耗时
	defer close(b.conn.initGate)

	// 默认 30s 太长:缩成 50ms 证明 cursor 不受它约束;slow 缩成 300ms 可控验证。
	oldDef, oldSlow := handshakeTimeout, handshakeTimeoutSlow
	handshakeTimeout = 50 * time.Millisecond
	handshakeTimeoutSlow = 300 * time.Millisecond
	defer func() { handshakeTimeout, handshakeTimeoutSlow = oldDef, oldSlow }()

	done := make(chan error, 1)
	go func() {
		_, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", ToolID: "cursor"}, Spec{Path: "x"}, "")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("默认超时(50ms)不该杀掉 cursor 握手, got %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "err.chat.handshake_timeout") {
			t.Fatalf("slow 超时应返回握手超时 wire key, got %v", err)
		}
		if got := m.List(); len(got) != 0 {
			t.Fatalf("failed open left ghost sessions: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cursor 握手未在 slow 超时后返回")
	}
}

func TestManagerOpenBackendError(t *testing.T) {
	b := &fakeBackend{conn: &fakeConn{waitCh: make(chan struct{})}, err: errors.New("boom")}
	m := NewManager(b, nil, nil, nil)
	if _, err := m.Open("new:1", Info{}, Spec{Path: "x"}, ""); err == nil {
		t.Fatal("want error")
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("failed open left ghost sessions: %+v", got)
	}
}

func TestManagerProcessExitCancelsPendingPermission(t *testing.T) {
	m, b, c := newTestManager(t)
	c.permCh = make(chan string, 1)
	_, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.PermissionOutcome, 1)
	go func() {
		out, _ := b.last.RequestPermission(context.Background(), "sess-new", "99", acp.RequestPermissionParams{SessionID: "sess-new"})
		done <- out
	}()
	<-c.permCh
	b.conn.crash()
	select {
	case out := <-done:
		if out.Outcome != "cancelled" {
			t.Fatalf("outcome %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending permission not cancelled on process exit")
	}
}

func TestNormalizeUpdateIgnoresUnknownVariant(t *testing.T) {
	if _, _, ok := normalizeUpdate(json.RawMessage(`{"sessionUpdate":"usage_update"}`)); ok {
		t.Fatal("want ok=false for unknown variant")
	}
}

func TestManagerSynthesizesMessageIDForChunks(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	chunk := func(text string) json.RawMessage {
		return json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + text + `"}}`)
	}
	b.last.SessionUpdate("sess-new", chunk("a"))
	b.last.SessionUpdate("sess-new", chunk("b"))
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"T"}`))
	b.last.SessionUpdate("sess-new", chunk("c"))

	h := m.History(info.ID)
	if len(h) != 4 {
		t.Fatalf("history len = %d: %+v", len(h), h)
	}
	if h[0].MessageID == "" || h[0].MessageID != h[1].MessageID {
		t.Fatalf("连续同类分片应共用合成 id: %q vs %q", h[0].MessageID, h[1].MessageID)
	}
	if h[3].MessageID == "" || h[3].MessageID == h[0].MessageID {
		t.Fatalf("tool_call 后的分片应换新 id: %q (首个 %q)", h[3].MessageID, h[0].MessageID)
	}
}

func TestManagerRejectsUnsupportedProtocol(t *testing.T) {
	b := &fakeBackend{conn: &fakeConn{waitCh: make(chan struct{}), initSet: true, initResult: acp.InitializeResult{ProtocolVersion: 2}}}
	m := NewManager(b, nil, nil, nil)
	if _, err := m.Open("new:1", Info{}, Spec{Path: "x"}, ""); err == nil || err.Error() != "err.chat.unsupported_protocol|2" {
		t.Fatalf("want protocol version wire key, got %v", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("failed open left ghost sessions: %+v", got)
	}
}

func TestManagerRejectsLoadWithoutCapability(t *testing.T) {
	b := &fakeBackend{conn: &fakeConn{
		waitCh:     make(chan struct{}),
		initSet:    true,
		initResult: acp.InitializeResult{ProtocolVersion: 1, AgentCapabilities: acp.AgentCapabilities{LoadSession: false}},
	}}
	m := NewManager(b, nil, nil, nil)
	if _, err := m.Open("session:s1", Info{Kind: KindSession, Workspace: "/w"}, Spec{Path: "x"}, "s1"); err == nil || err.Error() != "err.chat.no_session_load" {
		t.Fatalf("want load-capability wire key, got %v", err)
	}
}

// chat 面向用户的错误统一走 wire key，前端按 key 翻译。
func TestChatErrorsWireKeys(t *testing.T) {
	if _, err := NewManager(nil, nil, nil, nil).Open("k", Info{}, Spec{Path: "x"}, ""); err == nil || err.Error() != "err.chat.not_ready" {
		t.Fatalf("not_ready = %v", err)
	}
	m, _, _ := newTestManager(t)
	if _, err := m.Open("", Info{}, Spec{Path: "x"}, ""); err == nil || err.Error() != "err.chat.empty_key" {
		t.Fatalf("empty_key = %v", err)
	}
	if err := m.Prompt("nope", "hi"); err == nil || err.Error() != "err.chat.gone" {
		t.Fatalf("gone = %v", err)
	}
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m.mu.Lock()
	m.byID[info.ID].info.Status = StatusRunning
	m.mu.Unlock()
	// 忙时不再拒绝：Prompt 应入队并返回 nil（见 TestManagerPromptQueuesWhenRunning）。
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("busy prompt 应入队而非报错: %v", err)
	}
}

// promptSessionID 记录最近一次 Prompt 收到的协议 sessionID（不受 Info 绑定影响）。
func TestAttachSessionBindsNewChatInfo(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: `D:\ws · CodeBuddy`}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	if !m.AttachSession("disk-1", `d:/WS/`, "codebuddy", "修复页签标题", 1, time.Time{}) {
		t.Fatal("匹配的新建聊天应绑定成功")
	}
	got := m.List()[0]
	if got.ID != info.ID || got.SessionID != "disk-1" || got.Title != "修复页签标题" {
		t.Fatalf("绑定后 Info 未回填: %+v", got)
	}

	// 绑定只改 Info：协议层仍用 agent 返回的 sessionID（sess-new），Prompt 正常
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("prompt after attach: %v", err)
	}
	b.conn.mu.Lock()
	gotNew := b.conn.newStart.SessionID
	b.conn.mu.Unlock()
	if gotNew != "sess-new" {
		t.Fatalf("协议 sessionID 不应被绑定改写: %q", gotNew)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		ready := m.byID[info.ID] != nil
		m.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUpdateSessionTitleSyncsBound(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, ToolID: "claude", Title: "占位"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if !m.AttachSession("disk-1", `D:\ws`, "claude", "", 0, time.Time{}) {
		t.Fatal("前置绑定失败")
	}
	if !m.UpdateSessionTitle("disk-1", "真实标题", 1) {
		t.Fatal("已绑定会话应能更新标题")
	}
	if got := m.List()[0]; got.Title != "真实标题" {
		t.Fatalf("Title = %q", got.Title)
	}
	if m.UpdateSessionTitle("disk-1", "真实标题", 1) {
		t.Fatal("标题未变时不应报告有更新")
	}
}

// TestUpdateSessionTitleFiresOnInfo 扫描回填标题命中时经 onInfo 推送更新后的
// Info（desktop 层据此 Emit chat:meta 并回填需求 sessionTitle 快照）；
// 未命中（无绑定会话/标题未变）不触发。
func TestUpdateSessionTitleFiresOnInfo(t *testing.T) {
	m, _, _ := newTestManager(t)
	infos := make(chan Info, 4)
	m.SetOnInfo(func(info Info) { infos <- info })
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, ToolID: "claude", Title: "占位"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if !m.AttachSession("disk-1", `D:\ws`, "claude", "", 0, time.Time{}) {
		t.Fatal("前置绑定失败")
	}

	// 未命中：无该磁盘会话绑定
	if m.UpdateSessionTitle("disk-404", "别家标题", 1) {
		t.Fatal("未绑定会话不应报告有更新")
	}
	select {
	case info := <-infos:
		t.Fatalf("未命中不应触发 onInfo: %+v", info)
	default:
	}

	// 命中：推送的 Info 带新标题
	if !m.UpdateSessionTitle("disk-1", "真实标题", 1) {
		t.Fatal("已绑定会话应能更新标题")
	}
	select {
	case info := <-infos:
		if info.Title != "真实标题" || info.SessionID != "disk-1" {
			t.Fatalf("onInfo Info 不符: %+v", info)
		}
	case <-time.After(time.Second):
		t.Fatal("命中后应触发 onInfo")
	}

	// 标题未变：再次调用返回 false 且不触发
	if m.UpdateSessionTitle("disk-1", "真实标题", 1) {
		t.Fatal("标题未变时不应报告有更新")
	}
	select {
	case info := <-infos:
		t.Fatalf("标题未变不应触发 onInfo: %+v", info)
	default:
	}
}

func TestAttachSessionSkipsNonCandidates(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, ToolID: "codebuddy"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}

	for _, c := range []struct{ ws, tool string }{{`D:\other`, "codebuddy"}, {`D:\ws`, "claude"}} {
		if m.AttachSession("disk-1", c.ws, c.tool, "标题", 1, time.Time{}) {
			t.Fatalf("ws=%q tool=%q 不应绑定", c.ws, c.tool)
		}
	}
	// KindSession 不改写
	if _, err := m.Open("session:s1", Info{Kind: KindSession, SessionID: "s1", Workspace: `D:\ws`}, Spec{Path: "x"}, "s1"); err != nil {
		t.Fatalf("open session: %v", err)
	}
	if m.AttachSession("disk-1", `D:\ws`, "claude", "标题", 1, time.Time{}) {
		t.Fatal("KindSession 聊天不应被改写")
	}
	for _, it := range m.List() {
		if it.Kind == KindSession && (it.SessionID != "s1" || it.SessionID == "disk-1") {
			t.Fatalf("KindSession Info 被意外改写: %+v", it)
		}
	}
}

// 新建聊天的 Info.SessionID 不应被 agent 返回的 ACP 会话 ID 污染：
// 那是协议内部 ID，与磁盘会话 ID 不是同一体系；Info.SessionID 留空等扫描回填。
// Cursor 例外：ACP sessionId 与 ~/.cursor/acp-sessions/<id> 同一体系，见
// TestManagerOpenNewCursorBindsACPSessionID。
func TestManagerOpenNewKeepsInfoSessionIDEmpty(t *testing.T) {
	m, _, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", Title: "新会话", ToolID: "claude"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if info.SessionID != "" {
		t.Fatalf("KindNew 的 Info.SessionID 应留空等回填, got %q", info.SessionID)
	}
}

// Cursor ACP 的 session/new ID 即 acp-sessions 目录名：新建时立刻写入 Info.SessionID，
// 欢迎词与后续 hub 消息才能带快照，关闭页签后「继续/引用」才能精确 resume。
func TestManagerOpenNewCursorBindsACPSessionID(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.newStart.SessionID = "2ce99fcb-7257-4521-bb55-8b9b1a86f48b"
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", Title: "新会话", ToolID: "cursor"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if info.SessionID != "2ce99fcb-7257-4521-bb55-8b9b1a86f48b" {
		t.Fatalf("Cursor KindNew 应绑定 ACP SessionID, got %q", info.SessionID)
	}
}

// CodeBuddy 与 Cursor 同理：--acp 的 session/new 返回 ID 即磁盘会话 ID
// （~/.codebuddy/projects/<工作区>/<id>.jsonl，CLI 源码 + 本机实测），
// 新建握手后立刻写入 Info.SessionID，欢迎/hub 快照与「继续/引用」resume
// 才有真实归属，也避免扫描期把会话抢绑给同工作区更早打开的无主聊天。
func TestManagerOpenNewCodeBuddyBindsACPSessionID(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.newStart.SessionID = "01a1ca21-bd18-7d0d-b596-c1cb4e448cfa"
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w", Title: "新会话", ToolID: "codebuddy"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if info.SessionID != "01a1ca21-bd18-7d0d-b596-c1cb4e448cfa" {
		t.Fatalf("CodeBuddy KindNew 应绑定 ACP SessionID, got %q", info.SessionID)
	}
}

func TestAttachSessionSkipsKnownIDs(t *testing.T) {
	m, _, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "占位", ToolID: "claude"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m.RememberKnownIDs(info.ID, []string{"s1"})
	if m.AttachSession("s1", `D:\ws`, "claude", "左侧旧标题", 12, time.Time{}) {
		t.Fatal("打开时已存在的会话不得绑到新建聊天")
	}
	if got := m.List()[0]; got.Title != "占位" || got.SessionID != "" {
		t.Fatalf("Info 被误绑: %+v", got)
	}
}

func TestAttachSessionSkipsOldCreatedAt(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "占位", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if m.AttachSession("s1", `D:\ws`, "claude", "左侧旧标题", 12, old) {
		t.Fatal("CreatedAt 早于打开时刻的旧会话不得绑定")
	}
}

// 同工作区多个未绑定新建聊天并存时，会话应绑给打开时刻与 会话createdAt 最接近的
// 聊天，而不是 m.order 里排最前的：事故中无主的旧聊天抢走了新会话
// （2026-11-11 错绑导致旧卡片标题被新会话的 CLI 英文标题覆盖）。
func TestAttachSessionPicksChatClosestToSessionCreation(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "旧无主", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := m.Open("new:2", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "真正归属", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	earlier := time.Now().Add(-47 * time.Minute)
	later := time.Now()
	m.mu.Lock()
	m.byKey["new:1"].openedAt = earlier
	m.byKey["new:2"].openedAt = later
	m.mu.Unlock()
	sessionAt := later.Add(2 * time.Second)
	if !m.AttachSession("s-new", `D:\ws`, "claude", "真实标题", 3, sessionAt) {
		t.Fatal("应命中候选聊天")
	}
	for _, it := range m.List() {
		if it.Title == "真正归属" && it.SessionID != "s-new" {
			t.Fatalf("会话应绑给打开时刻最接近的聊天, got %+v", it)
		}
		if it.Title == "旧无主" && it.SessionID == "s-new" {
			t.Fatal("无主的更早聊天不得抢绑新会话")
		}
	}
}

// 距离并列时保持先出现者优先（严格小于比较，锁定实现契约）。
func TestAttachSessionTieKeepsFirstCandidate(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "先开", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := m.Open("new:2", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "后开", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	base := time.Now().Add(-time.Hour)
	m.mu.Lock()
	m.byKey["new:1"].openedAt = base
	m.byKey["new:2"].openedAt = base.Add(time.Minute)
	m.mu.Unlock()
	// createdAt 恰在两聊天 openedAt 的中点：距离并列
	sessionAt := base.Add(30 * time.Second)
	if !m.AttachSession("s-tie", `D:\ws`, "claude", "标题", 1, sessionAt) {
		t.Fatal("应命中候选聊天")
	}
	if got := m.List()[0]; got.SessionID != "s-tie" {
		t.Fatalf("并列时应保持先出现者优先, got %+v", got)
	}
}

// createdAt 零值（provider 未落时间）时距离恒 0，回落旧行为：首个候选绑定。
func TestAttachSessionZeroCreatedAtKeepsFirstCandidate(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "先开", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := m.Open("new:2", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "后开", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if !m.AttachSession("s-zero", `D:\ws`, "claude", "标题", 1, time.Time{}) {
		t.Fatal("应命中候选聊天")
	}
	if got := m.List()[0]; got.SessionID != "s-zero" {
		t.Fatalf("零值 createdAt 应回落首个候选, got %+v", got)
	}
}

func TestAttachSessionKeepsPlaceholderUntilMessages(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Open("new:1", Info{Kind: KindNew, Workspace: `D:\ws`, Title: "占位", ToolID: "claude"}, Spec{Path: "x"}, ""); err != nil {
		t.Fatalf("open: %v", err)
	}
	if !m.AttachSession("disk-new", `D:\ws`, "claude", "", 0, time.Time{}) {
		t.Fatal("无消息时仍应绑定 SessionID")
	}
	if got := m.List()[0]; got.SessionID != "disk-new" || got.Title != "占位" {
		t.Fatalf("无消息不得改标题: %+v", got)
	}
	if m.UpdateSessionTitle("disk-new", "真实标题", 0) {
		t.Fatal("messages=0 不得改标题")
	}
	if !m.UpdateSessionTitle("disk-new", "真实标题", 1) {
		t.Fatal("有消息后应改标题")
	}
	if got := m.List()[0]; got.Title != "真实标题" {
		t.Fatalf("Title = %q", got.Title)
	}
}

// 忙时排队：running 中再 Prompt 应入队并补时间线，不返回 errRunning。
func TestManagerPromptQueuesWhenRunning(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{}) // 让第一轮卡住，保持 running
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatalf("first prompt: %v", err)
	}
	waitStatus(t, m, info.ID, StatusRunning)

	// 第二轮在忙时应被接受（入队），不得返回 errRunning
	if err := m.Prompt(info.ID, "second"); err != nil {
		t.Fatalf("queued prompt should be accepted, got %v", err)
	}
	// 排队消息也要立刻进时间线，界面才看得到
	if !historyHasText(m.History(info.ID), "second") {
		t.Fatalf("queued user message missing from history")
	}
}

// turn_done 后自动投递队列下一条。
func TestManagerPromptDrainsQueueOnTurnDone(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitStatus(t, m, info.ID, StatusRunning)
	_ = m.Prompt(info.ID, "second")

	// 放行第一轮 → 收尾应自动发起第二轮（文本 "second"）
	b.conn.mu.Lock()
	gate := b.conn.promptGate
	b.conn.mu.Unlock()
	close(gate)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b.conn.promptCount() >= 2 {
			b.conn.mu.Lock()
			got := b.conn.prompts
			b.conn.mu.Unlock()
			if got[1] != "second" {
				t.Fatalf("second prompt = %q, want %q", got[1], "second")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("queue not drained; prompts=%d", b.conn.promptCount())
}

// starting 态（握手可能数秒）期间 Prompt 会入队；Open 就绪后必须 drain 队列投递，
// 否则该消息永远等不到 turn_done 触发，静默卡死。
// waitAnyStatus 等待 Manager 中任意一个会话到达指定状态，返回其 ID。
// 用于 Open 尚未返回（后台 goroutine 中握手被卡住）、拿不到 info.ID 的场景；
// 不假设 ID 具体格式（ID 含 bootID 前缀，跨 Manager 不再是稳定的 c1/c2）。
func waitAnyStatus(t *testing.T, m *Manager, want string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, info := range m.List() {
			if info.Status == want {
				return info.ID
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no session reached %s", want)
	return ""
}

// TestManagerPromptQueuesWhileStarting 验证 starting 态 Prompt 入队、就绪后投递
// （否则握手期消息会静默卡死）。
func TestManagerPromptQueuesWhileStarting(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.initGate = make(chan struct{}) // 卡住 Initialize，让会话停在 StatusStarting

	// Open 内部同步等待 Initialize，必须后台跑，否则测试自身死锁。
	opened := make(chan Info, 1)
	go func() {
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			opened <- Info{}
			return
		}
		opened <- info
	}()

	// 会话在 Initialize 前已进 order/byID，状态为 StatusStarting；等它出现后取 id。
	id := waitAnyStatus(t, m, StatusStarting)
	if err := m.Prompt(id, "握手期消息"); err != nil {
		t.Fatalf("starting 期间 prompt 应入队: %v", err)
	}

	// 放行握手 → Open 完成并把队列首条投递出去
	close(b.conn.initGate)
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("Open 未完成")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.conn.mu.Lock()
		delivered := false
		for _, p := range b.conn.prompts {
			if p == "握手期消息" {
				delivered = true
			}
		}
		b.conn.mu.Unlock()
		if delivered {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("starting 入队消息未在就绪后投递; prompts=%v", b.conn.prompts)
}

// 排队消息在入队时已补过时间线，投递时不得再补一条，否则同一条用户消息出现两次。
func TestManagerDrainedMessageNotDuplicated(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitStatus(t, m, info.ID, StatusRunning)
	_ = m.Prompt(info.ID, "second")

	b.conn.mu.Lock()
	gate := b.conn.promptGate
	b.conn.mu.Unlock()
	close(gate)
	waitStatus(t, m, info.ID, StatusReady)

	n := 0
	for _, u := range m.History(info.ID) {
		if u.Type == "user" && u.Text == "second" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("排队消息在时间线出现 %d 次, 想要 1", n)
	}
}

// Close 必须清空队列：不应再投递已排队的消息。
func TestManagerCloseClearsQueue(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitStatus(t, m, info.ID, StatusRunning)
	_ = m.Prompt(info.ID, "second")
	_ = m.Close(info.ID)

	b.conn.mu.Lock()
	gate := b.conn.promptGate
	b.conn.mu.Unlock()
	close(gate)

	time.Sleep(100 * time.Millisecond)
	if n := b.conn.promptCount(); n != 1 {
		t.Fatalf("closed session should not drain queue; prompts=%d want 1", n)
	}
}

// 测试辅助：等待某会话到达指定状态。
func waitStatus(t *testing.T, m *Manager, id, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := m.Get(id); ok && info.Status == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %s never reached %s", id, want)
}

func historyHasText(h []Update, text string) bool {
	for _, u := range h {
		if u.Type == "user" && u.Text == text {
			return true
		}
	}
	return false
}

// 忙时 PromptHub 入队并返回 queued=true；撤回后队列条目不再投递。
func TestPromptHubQueueAndRecall(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)

	queued, err := m.PromptHub(info.ID, "second", "h1")
	if err != nil || !queued {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
	if removed := m.RecallQueued(info.ID, "h1"); !removed {
		t.Fatal("RecallQueued 应移除队列条目")
	}
	if m.RecallQueued(info.ID, "h1") {
		t.Fatal("重复撤回应返回 false")
	}
	close(b.conn.promptGate)
	// 等 first 投递完成，确认 second 不再投递
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b.conn.promptCount() >= 1 {
			time.Sleep(100 * time.Millisecond) // 给潜在的误投递留窗口
			b.conn.mu.Lock()
			got := append([]string(nil), b.conn.prompts...)
			b.conn.mu.Unlock()
			for _, p := range got {
				if p == "second" {
					t.Fatalf("已撤回消息不得投递: %v", got)
				}
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("first 未投递")
}

// ViaHub 标记与 hubMsgID 解耦：聊天页普通发送（sendAndRecord 预留 hubMsgID
// 用于队列撤回与 hub 镜像）不是管理者代发，时间线不得打代发标签；只有显式
// viaHub=true 才置标记。
func TestPromptBlocksHubViaHubDecoupled(t *testing.T) {
	t.Run("立即投递_带hubMsgID但viaHub_false不打标", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.PromptBlocksHub(info.ID, []acp.ContentBlock{{Type: "text", Text: "hi"}}, "h1", false); err != nil {
			t.Fatal(err)
		}
		h := m.History(info.ID)
		last := h[len(h)-1]
		if last.Type != "user" || last.ViaHub {
			t.Fatalf("hubMsgID 非空但 viaHub=false 不应带 ViaHub: %+v", last)
		}
	})
	t.Run("忙时入队_viaHub_false不打标", func(t *testing.T) {
		m, b, _ := newTestManager(t)
		b.conn.promptGate = make(chan struct{})
		defer close(b.conn.promptGate)
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Prompt(info.ID, "first"); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, m, info.ID, StatusRunning)
		if _, err := m.PromptBlocksHub(info.ID, []acp.ContentBlock{{Type: "text", Text: "second"}}, "h2", false); err != nil {
			t.Fatal(err)
		}
		for _, u := range m.History(info.ID) {
			if u.Type == "user" && u.Text == "second" && u.ViaHub {
				t.Fatalf("入队路径 viaHub=false 不应带 ViaHub: %+v", u)
			}
		}
	})
}

// ViaHub 标记：hub 投递（PromptHub 显式 viaHub=true，立即/入队/竞态兜底）在
// 时间线 user 更新上置 ViaHub，普通 Prompt 不置。
func TestPromptHubMarksViaHub(t *testing.T) {
	t.Run("立即投递", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.PromptHub(info.ID, "hi", "h1"); err != nil {
			t.Fatal(err)
		}
		h := m.History(info.ID)
		last := h[len(h)-1]
		if last.Type != "user" || !last.ViaHub {
			t.Fatalf("hub 投递的 user 更新应带 ViaHub: %+v", last)
		}
	})
	t.Run("忙时入队", func(t *testing.T) {
		m, b, _ := newTestManager(t)
		b.conn.promptGate = make(chan struct{})
		defer close(b.conn.promptGate)
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Prompt(info.ID, "first"); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, m, info.ID, StatusRunning)
		if _, err := m.PromptHub(info.ID, "second", "h2"); err != nil {
			t.Fatal(err)
		}
		for _, u := range m.History(info.ID) {
			if u.Type == "user" && u.Text == "second" && !u.ViaHub {
				t.Fatalf("入队路径的 user 更新应带 ViaHub: %+v", u)
			}
		}
	})
	t.Run("普通 Prompt 不带标记", func(t *testing.T) {
		m, _, _ := newTestManager(t)
		info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Prompt(info.ID, "hi"); err != nil {
			t.Fatal(err)
		}
		h := m.History(info.ID)
		last := h[len(h)-1]
		if last.Type != "user" || last.ViaHub {
			t.Fatalf("普通 Prompt 的 user 更新不应带 ViaHub: %+v", last)
		}
	})
}

// 空闲时 PromptHub 返回 queued=false；投递时触发 onHubDelivered。
func TestPromptHubImmediateDeliversWithCallback(t *testing.T) {
	m, _, _ := newTestManager(t)
	delivered := make(chan string, 4)
	m.SetOnHubCallbacks(func(hubID string) {}, func(hubID string) {
		if hubID != "" {
			delivered <- hubID
		}
	})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	queued, err := m.PromptHub(info.ID, "hi", "h9")
	if err != nil || queued {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
	select {
	case got := <-delivered:
		if got != "h9" {
			t.Fatalf("delivered hubID = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("onHubDelivered 未触发")
	}
}

// 竞态兜底：deliverTurn 期间会话转忙时改入队并触发 onHubQueued。
func TestPromptHubRaceFallbackTriggersQueuedCallback(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)

	queuedC := make(chan string, 4)
	m.SetOnHubCallbacks(func(hubID string) {
		if hubID != "" {
			queuedC <- hubID
		}
	}, func(hubID string) {})
	// 模拟竞态：直接调内部 deliverTurn（会话忙，应兜底入队并触发回调）
	qm := queuedMsg{blocks: []acp.ContentBlock{{Type: "text", Text: "raced"}}, hubMsgID: "h2"}
	if err := m.deliverTurn(info.ID, m.byID[info.ID], qm, true); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-queuedC:
		if got != "h2" {
			t.Fatalf("queued hubID = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("onHubQueued 未触发")
	}
	if !m.RecallQueued(info.ID, "h2") {
		t.Fatal("竞态入队条目应按 hubMsgID 分配条目标识，否则按 hub ID 撤回失效")
	}
	close(b.conn.promptGate)
}

// ---- 状态活动跟随：提前返回 prompt 的 agent（codebuddy 等）随后仍推流水，
// 后端 Info.Status 必须跟随实际活动，否则 ListChats/chat:meta 携带的 ready
// 会在前端镜像同步时冲掉已拉回的 running（表现为任务在跑却显示「空闲」）。

func newIdleTestManager(t *testing.T) (*Manager, *fakeBackend, *collector, chan Info) {
	t.Helper()
	old := activityIdleFallback
	activityIdleFallback = 60 * time.Millisecond
	t.Cleanup(func() { activityIdleFallback = old })
	m, b, c := newTestManager(t)
	infoCh := make(chan Info, 16)
	m.SetOnInfo(func(info Info) {
		select {
		case infoCh <- info:
		default:
		}
	})
	return m, b, c, infoCh
}

func waitIdleReady(t *testing.T, m *Manager, id string) Info {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := m.Get(id); ok && info.Status == StatusReady {
			return info
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %s never fell back to ready", id)
	return Info{}
}

// turn_done 后活动类更新（thought/assistant/tool/plan）把后端状态拉回 running；
// user 更新不算活动。
func TestManagerActivityPullsStatusBackToRunning(t *testing.T) {
	m, b, _, _ := newIdleTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)

	for _, raw := range []string{
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"t"}}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"a"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"T","status":"completed"}`,
		`{"sessionUpdate":"plan","entries":[{"content":"s","priority":"high","status":"pending"}]}`,
	} {
		// 等上一轮回退到 ready，再注入本轮更新，状态应立即拉回 running
		waitIdleReady(t, m, info.ID)
		b.last.SessionUpdate("sess-new", json.RawMessage(raw))
		waitStatus(t, m, info.ID, StatusRunning)
	}
	// user 分片不代表 agent 活动，不拉回
	waitIdleReady(t, m, info.ID)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"u"}}`))
	if info, ok := m.Get(info.ID); !ok || info.Status != StatusReady {
		t.Fatalf("user 更新不应拉回 running: %+v", info)
	}
}

// drainInfoCh 非阻塞清空 meta 通道（首条 prompt 的标题改写也会推 meta，与回退无关）。
func drainInfoCh(infoCh chan Info) {
	for {
		select {
		case <-infoCh:
		default:
			return
		}
	}
}

// 静默回退：running（活动拉回）持续无活动且无在途信号时回 ready，并经 onInfo 推送
// （desktop 层据此 Emit chat:meta 同步前端）。
func TestManagerIdleFallbackMarksReadyAndPushesMeta(t *testing.T) {
	m, b, _, infoCh := newIdleTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"t"}}`))
	waitStatus(t, m, info.ID, StatusRunning)

	got := waitIdleReady(t, m, info.ID)
	// onInfo 必须携带回退后的 ready 状态
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case meta := <-infoCh:
			if meta.ID == info.ID && meta.Status == StatusReady {
				return
			}
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("静默回退未推送 meta; got=%+v lastMeta=%v", got, infoCh)
}

// 在途工具：turn_done（prompt 提前返回）时仍有未终态工具 → 保持 running；
// 工具终态且静默超时后才回 ready。
func TestManagerTurnDoneKeepsRunningWhileToolInFlight(t *testing.T) {
	m, b, c, infoCh := newIdleTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	// 子任务工具在途
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"sub1","title":"Task","status":"in_progress"}`))
	// 放行 prompt（提前返回）
	close(b.conn.promptGate)

	// turn_done 已发但状态不得回 ready
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		done := false
		for _, u := range c.updates {
			if u.Type == "turn_done" {
				done = true
			}
		}
		c.mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if info, ok := m.Get(info.ID); !ok || info.Status != StatusRunning {
		t.Fatalf("在途工具期间 turn_done 不应回 ready: %+v", info)
	}
	// 静默期过去也不得回 ready（在途工具是明确运行信号）
	time.Sleep(200 * time.Millisecond)
	if info, ok := m.Get(info.ID); !ok || info.Status != StatusRunning {
		t.Fatalf("在途工具期间不得静默回退: %+v", info)
	}

	// 工具终态 → 静默超时后回 ready 并推送 meta
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"sub1","status":"completed"}`))
	waitIdleReady(t, m, info.ID)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case meta := <-infoCh:
			if meta.ID == info.ID && meta.Status == StatusReady {
				return
			}
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("工具终态回退未推送 meta")
}

// 取消轮（stop=cancelled）后在途工具不会再有 agent 终态：必须合成 cancelled
// 终态收口（合并保留卡片信息、进时间线推送），在途清空、状态直接回 ready。
// 否则孤儿把状态永久钉在 running，前端本地队列永不自动出队（2026-11-17 排队事故：
// call_4743fecc 残留导致状态卡 running、新消息排队数小时）。
func TestManagerCancelledTurnClosesInFlightTools(t *testing.T) {
	m, b, c, _ := newIdleTestManager(t)
	b.conn.promptGate = make(chan struct{})
	b.conn.stop = "cancelled"
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	// 工具在途后取消轮：prompt 返回 stop=cancelled
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"orphan1","title":"Bash","status":"in_progress"}`))
	close(b.conn.promptGate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		found := false
		for _, u := range c.updates {
			if u.Type == "turn_done" && u.StopReason == "cancelled" {
				found = true
			}
		}
		c.mu.Unlock()
		if found {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 合成终态 tool 更新已推送（Title 由合并保留）
	c.mu.Lock()
	var synthetic *Update
	for i := range c.updates {
		u := &c.updates[i]
		if u.Type == "tool" && u.ToolCallID == "orphan1" && u.Tool != nil && u.Tool.Status == "cancelled" {
			synthetic = u
		}
	}
	c.mu.Unlock()
	if synthetic == nil {
		t.Fatalf("取消轮未合成在途工具终态更新: %+v", c.updates)
	}
	if synthetic.Tool.Title != "Bash" {
		t.Fatalf("合成终态未保留卡片 Title: %+v", synthetic.Tool)
	}
	// 状态必须直接回 ready（不等静默期），且不被再拉回
	waitStatus(t, m, info.ID, StatusReady)
	time.Sleep(100 * time.Millisecond)
	if info, ok := m.Get(info.ID); !ok || info.Status != StatusReady {
		t.Fatalf("取消轮收口后状态应保持 ready: %+v", info)
	}
	// 合成终态必须先于 turn_done 推送（时间线顺序与 history 一致）
	c.mu.Lock()
	synIdx, doneIdx := -1, -1
	for i := range c.updates {
		u := &c.updates[i]
		if u.Type == "tool" && u.ToolCallID == "orphan1" && u.Tool != nil && u.Tool.Status == "cancelled" {
			synIdx = i
		}
		if u.Type == "turn_done" && u.StopReason == "cancelled" {
			doneIdx = i
		}
	}
	c.mu.Unlock()
	if synIdx < 0 || doneIdx < 0 || synIdx > doneIdx {
		t.Fatalf("合成终态应在 turn_done 之前推送: syn=%d done=%d", synIdx, doneIdx)
	}
}

// refusal/max_tokens 等异常提前停止轮与取消轮同族：在途工具不会再有终态，
// 同样合成 failed 终态收口（评审 Important #1：429 常被上游映射成 refusal）。
func TestManagerAbnormalStopTurnClosesInFlightTools(t *testing.T) {
	m, b, c, _ := newIdleTestManager(t)
	b.conn.promptGate = make(chan struct{})
	b.conn.stop = "refusal"
	b.conn.stderr = "429 too many requests"
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"orphan1","title":"Bash","status":"in_progress"}`))
	close(b.conn.promptGate)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		found := false
		for _, u := range c.updates {
			if u.Type == "turn_done" && u.StopReason == "refusal" {
				found = true
			}
		}
		c.mu.Unlock()
		if found {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	c.mu.Lock()
	var synthetic *Update
	for i := range c.updates {
		u := &c.updates[i]
		if u.Type == "tool" && u.ToolCallID == "orphan1" && u.Tool != nil && u.Tool.Status == "failed" {
			synthetic = u
		}
	}
	c.mu.Unlock()
	if synthetic == nil {
		t.Fatalf("refusal 轮未合成在途工具 failed 终态更新: %+v", c.updates)
	}
	waitStatus(t, m, info.ID, StatusReady)
}

// 异常轮（prompt 报错）同理：在途工具合成 failed 终态收口，既有「清在途集合」
// 之外还需补时间线卡片，否则前端该工具卡永远转圈。
func TestManagerErrorTurnClosesInFlightTools(t *testing.T) {
	m, b, c, _ := newIdleTestManager(t)
	b.conn.promptGate = make(chan struct{})
	b.conn.promptErr = errors.New("boom")
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"orphan1","title":"Bash","status":"in_progress"}`))
	close(b.conn.promptGate)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		found := false
		for _, u := range c.updates {
			if u.Type == "error" {
				found = true
			}
		}
		c.mu.Unlock()
		if found {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	c.mu.Lock()
	var synthetic *Update
	for i := range c.updates {
		u := &c.updates[i]
		if u.Type == "tool" && u.ToolCallID == "orphan1" && u.Tool != nil && u.Tool.Status == "failed" {
			synthetic = u
		}
	}
	c.mu.Unlock()
	if synthetic == nil {
		t.Fatalf("异常轮未合成在途工具 failed 终态更新: %+v", c.updates)
	}
	waitStatus(t, m, info.ID, StatusReady)
}

// 投递解耦：活动拉回 running 期间再发消息必须立即投递（agent 已结束当前 turn，
// ACP 层合法），不得因展示状态 running 卡死队列。
func TestManagerPromptDeliversWhileActivityRunning(t *testing.T) {
	m, b, _, _ := newIdleTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"t"}}`))
	waitStatus(t, m, info.ID, StatusRunning)

	if err := m.Prompt(info.ID, "second"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b.conn.promptCount() >= 2 {
			b.conn.mu.Lock()
			got := append([]string(nil), b.conn.prompts...)
			b.conn.mu.Unlock()
			if got[1] != "second" {
				t.Fatalf("second prompt = %q", got[1])
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("活动 running 期间消息未立即投递; prompts=%d", b.conn.promptCount())
}

// Close 后静默回退定时器不得再触发（不推 meta、不复活状态）。
func TestManagerCloseStopsIdleFallback(t *testing.T) {
	m, b, _, infoCh := newIdleTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"t"}}`))
	waitStatus(t, m, info.ID, StatusRunning)
	drainInfoCh(infoCh) // 清掉标题改写等历史 meta，只关注 Close 之后的新推送
	if err := m.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case meta := <-infoCh:
		if meta.ID == info.ID {
			t.Fatalf("Close 后不得再推送 meta: %+v", meta)
		}
	default:
	}
}

// session/load 重放在握手期推来的历史工具更新不得登记为在途：
// 重放的执行态在本进程并不真实在跑，若污染 inFlightTools，
// turn_done 会因「在途非空」永久保持 running。
func TestManagerLoadReplayDoesNotPolluteInFlightTools(t *testing.T) {
	old := activityIdleFallback
	activityIdleFallback = 60 * time.Millisecond
	t.Cleanup(func() { activityIdleFallback = old })
	m, b, _ := newTestManager(t)
	b.conn.initGate = make(chan struct{})
	opened := make(chan Info, 1)
	go func() {
		info, err := m.Open("session:s1", Info{Kind: KindSession, SessionID: "s1", Workspace: "/w"}, Spec{Path: "x"}, "s1")
		if err != nil {
			opened <- Info{}
			return
		}
		opened <- info
	}()
	startID := waitAnyStatus(t, m, StatusStarting)
	// 重放：历史里未终态的工具
	b.last.SessionUpdate("s1", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"old1","title":"Task","status":"in_progress"}`))
	close(b.conn.initGate)
	info := <-opened
	if info.ID == "" {
		t.Fatal("open failed")
	}
	if info.ID != startID {
		t.Fatalf("starting 期会话与 Open 返回会话不一致: %s vs %s", startID, info.ID)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)
	// 静默期后仍应 ready（无幽灵在途把状态钉在 running）
	time.Sleep(150 * time.Millisecond)
	if got, ok := m.Get(info.ID); !ok || got.Status != StatusReady {
		t.Fatalf("重放污染在途工具导致状态异常: %+v", got)
	}
}

// exited 是终态：进程退出后迟到的活动更新不得把状态复活成 running。
func TestManagerActivityDoesNotResurrectExited(t *testing.T) {
	m, b, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	b.conn.crash()
	waitStatus(t, m, info.ID, StatusExited)
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"t"}}`))
	if got, ok := m.Get(info.ID); !ok || got.Status != StatusExited {
		t.Fatalf("exited 被活动更新复活: %+v", got)
	}
}

// 重建（同 key 重开）后新会话必须继承旧会话的 Seq 水位：前端按 Seq 门控去重，
// 旧 ID 的 chatSeq 已被抬到 k，重建后新事件若 Seq 从 1 重新计数会被全部丢弃
// （时间线冻结）。非重放重建（sessionID 为空）agent 不会重推历史，继承旧 history
// 让新事件续在旧时间线之后。
func TestManagerReopenInheritsSeqWatermark(t *testing.T) {
	m, b, c := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	oldID := info.ID
	// 推几条事件把 Seq 水位抬高
	for i := 0; i < 3; i++ {
		b.last.SessionUpdate("sess-new", json.RawMessage(
			`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}`))
	}
	waitForUpdates(t, c, 3)
	// 模拟进程退出后同 key 重开（降级新起，sessionID 为空）
	b.conn.crash()
	waitStatus(t, m, oldID, StatusExited)
	info2, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if info2.ID == oldID {
		t.Fatal("重建应产生新 ID")
	}
	// 重建后继承 history 与 Seq 水位：history 非空、下一事件 Seq > 旧水位
	hist := m.History(info2.ID)
	if len(hist) == 0 {
		t.Fatal("重建会话应继承旧时间线")
	}
	lastSeq := hist[len(hist)-1].Seq
	b.last.SessionUpdate("sess-new", json.RawMessage(
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"after"}}`))
	waitForUpdates(t, c, 4)
	c.mu.Lock()
	last := c.updates[len(c.updates)-1]
	c.mu.Unlock()
	if last.Seq <= lastSeq {
		t.Fatalf("重建后事件 Seq 应续在旧水位之后: last=%d new=%d", lastSeq, last.Seq)
	}
}

// queueEvents 收集队列快照回调（并发安全）。
type queueEvents struct {
	mu     sync.Mutex
	events [][]QueueItem
}

func (q *queueEvents) on(id string, items []QueueItem) {
	q.mu.Lock()
	q.events = append(q.events, append([]QueueItem(nil), items...))
	q.mu.Unlock()
}

func (q *queueEvents) last() ([]QueueItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.events) == 0 {
		return nil, false
	}
	return q.events[len(q.events)-1], true
}

// Queue 返回 FIFO 快照：Hub 条目复用 hubMsgID 作条目标识，普通 Prompt 分配 qN。
func TestManagerQueueSnapshot(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	if _, err := m.PromptHub(info.ID, "second", "h1"); err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "third"); err != nil {
		t.Fatal(err)
	}

	items := m.Queue(info.ID)
	if len(items) != 2 {
		t.Fatalf("queue len = %d: %+v", len(items), items)
	}
	if items[0].ID != "h1" || items[0].HubMsgID != "h1" || items[0].Text != "second" {
		t.Fatalf("Hub 条目快照不符: %+v", items[0])
	}
	if items[1].ID == "" || items[1].ID == "h1" || items[1].HubMsgID != "" || items[1].Text != "third" {
		t.Fatalf("普通条目应分配独立 ID: %+v", items[1])
	}
	if got := m.Queue("nope"); len(got) != 0 {
		t.Fatalf("未知会话应返回空快照: %+v", got)
	}
}

// RemoveQueued 按 ID 原子移除：返回关联 Hub ID，移除的条目不再投递。
func TestManagerRemoveQueuedPreventsDelivery(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitStatus(t, m, info.ID, StatusRunning)
	if _, err := m.PromptHub(info.ID, "second", "h1"); err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "third"); err != nil {
		t.Fatal(err)
	}
	items := m.Queue(info.ID)
	if len(items) != 2 {
		t.Fatalf("queue len = %d", len(items))
	}

	hubID, err := m.RemoveQueued(info.ID, "h1")
	if err != nil || hubID != "h1" {
		t.Fatalf("remove hub item: hubID=%q err=%v", hubID, err)
	}
	if _, err := m.RemoveQueued(info.ID, items[1].ID); err != nil {
		t.Fatalf("remove local item: %v", err)
	}
	if _, err := m.RemoveQueued(info.ID, "missing"); !errors.Is(err, errQueueGone) {
		t.Fatalf("missing item err = %v, want err.chat.queue_gone", err)
	}

	b.conn.mu.Lock()
	gate := b.conn.promptGate
	b.conn.mu.Unlock()
	close(gate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b.conn.promptCount() >= 1 {
			time.Sleep(100 * time.Millisecond) // 给潜在误投递留窗口
			b.conn.mu.Lock()
			got := append([]string(nil), b.conn.prompts...)
			b.conn.mu.Unlock()
			if len(got) != 1 || got[0] != "first" {
				t.Fatalf("移除后不应再投递: %v", got)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("first prompt 未完成")
}

// Close 清空队列时必须推送空快照，前端才能撤掉残留的队列条目。
func TestManagerQueueClearedOnCloseEmitsEmpty(t *testing.T) {
	m, b, _ := newTestManager(t)
	b.conn.promptGate = make(chan struct{})
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitStatus(t, m, info.ID, StatusRunning)
	_ = m.Prompt(info.ID, "second")

	ev := &queueEvents{}
	m.SetOnQueue(ev.on)
	if err := m.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, ok := ev.last(); ok && len(got) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, ok := ev.last(); !ok {
		t.Fatal("Close 未推送任何队列快照")
	} else {
		t.Fatalf("Close 未推送空队列快照: %+v", got)
	}
}

// waitFor 轮询等待条件成立（超时失败）；用于回调在别的 goroutine 里触发的断言。
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待超时")
}

func TestElicitationRoundTrip(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	// 回调在 Elicitation 的调用方 goroutine 里执行，与断言 goroutine 需互斥。
	var mu sync.Mutex
	var got ElicitationRequest
	m.SetOnElicitation(func(_ string, r ElicitationRequest) {
		mu.Lock()
		got = r
		mu.Unlock()
	})
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "42", acp.ElicitationParams{
			SessionID: "sess-new", Mode: "form", Message: "Pick one",
			RequestedSchema: json.RawMessage(`{"type":"object","properties":{"pm":{"type":"string","oneOf":[{"const":"bun","title":"Bun"},{"const":"npm","title":"NPM"}]}},"required":["pm"]}`),
		})
		done <- out
	}()
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return got.Message == "Pick one"
	})
	mu.Lock()
	snap := got
	mu.Unlock()
	if len(snap.Fields) != 1 || snap.Fields[0].Key != "pm" || len(snap.Fields[0].Options) != 2 || !snap.Fields[0].Required {
		t.Fatalf("fields = %+v", snap.Fields)
	}
	if err := m.RespondElicitation(info.ID, "42", "accept", map[string]any{"pm": "bun"}); err != nil {
		t.Fatal(err)
	}
	out := <-done
	if out.Action != "accept" || out.Content["pm"] != "bun" {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestElicitationCancelOnSessionClose(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "43", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	<-got
	_ = m.Close(info.ID)
	if out := <-done; out.Action != "cancel" {
		t.Fatalf("outcome = %+v", out)
	}
}

// 非 accept 应答必须丢弃已填内容，避免放弃/取消时把数据误传给 agent。
func TestElicitationDeclineDropsContent(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "44", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	<-got
	if err := m.RespondElicitation(info.ID, "44", "decline", map[string]any{"pm": "bun"}); err != nil {
		t.Fatal(err)
	}
	if out := <-done; out.Action != "decline" || out.Content != nil {
		t.Fatalf("outcome = %+v", out)
	}
}

// recvElicitationResult 带超时收取表单应答，避免实现回归时测试永久挂住。
func recvElicitationResult(t *testing.T, ch <-chan acp.ElicitationResult) acp.ElicitationResult {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(2 * time.Second):
		t.Fatal("elicitation 未在超时内完成")
		return acp.ElicitationResult{}
	}
}

// 未注册回调（desktop 尚未接线）时不能悬挂 agent：直接回 cancel。
func TestElicitationNoCallbackCancels(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	if _, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "45", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	if out := recvElicitationResult(t, done); out.Action != "cancel" {
		t.Fatalf("outcome = %+v", out)
	}
}

// 缺省 mode 应默认为 form：不能因 agent 省略 mode 字段就直接 cancel。
func TestElicitationEmptyModeDefaultsToForm(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "49", acp.ElicitationParams{SessionID: "sess-new", Message: "Q"})
		done <- out
	}()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("空 mode 应默认为 form 并触发 onElicitation")
	}
	if err := m.RespondElicitation(info.ID, "49", "accept", map[string]any{"pm": "bun"}); err != nil {
		t.Fatal(err)
	}
	if out := recvElicitationResult(t, done); out.Action != "accept" {
		t.Fatalf("outcome = %+v", out)
	}
}

// ctx 取消后必须摘除等待项：否则后续 Respond 会向无接收方的通道投递。
func TestElicitationContextCancelClearsPending(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(ctx, "46", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	<-got
	cancel()
	if out := recvElicitationResult(t, done); out.Action != "cancel" {
		t.Fatalf("outcome = %+v", out)
	}
	if err := m.RespondElicitation(info.ID, "46", "accept", map[string]any{"pm": "bun"}); !errors.Is(err, errNotFound) {
		t.Fatalf("取消后 Respond 应为 errNotFound，实际 %v", err)
	}
}

// 同一请求只能作答一次：重复提交必须报 errNotFound，不能对已摘除项阻塞投递。
func TestElicitationDuplicateRespond(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "47", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	<-got
	if err := m.RespondElicitation(info.ID, "47", "accept", map[string]any{"pm": "bun"}); err != nil {
		t.Fatal(err)
	}
	if out := recvElicitationResult(t, done); out.Action != "accept" {
		t.Fatalf("outcome = %+v", out)
	}
	if err := m.RespondElicitation(info.ID, "47", "accept", map[string]any{"pm": "bun"}); !errors.Is(err, errNotFound) {
		t.Fatalf("重复作答应为 errNotFound，实际 %v", err)
	}
}

func TestElicitationInvalidAction(t *testing.T) {
	conn := &fakeConn{newStart: acp.SessionStart{SessionID: "sess-new"}, waitCh: make(chan struct{})}
	b := &fakeBackend{conn: conn}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	got := make(chan ElicitationRequest, 1)
	m.SetOnElicitation(func(_ string, r ElicitationRequest) { got <- r })
	info, err := m.Open("new:1", Info{Workspace: "/w", ToolID: "opencode"}, Spec{Path: "x", Dir: "/w"}, "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.ElicitationResult, 1)
	go func() {
		out, _ := b.last.(acp.ElicitationHandler).Elicitation(context.Background(), "48", acp.ElicitationParams{SessionID: "sess-new", Mode: "form", Message: "Q"})
		done <- out
	}()
	<-got
	err = m.RespondElicitation(info.ID, "48", "bogus", nil)
	if err == nil || err.Error() != "err.chat.bad_elicitation_action|bogus" {
		t.Fatalf("err = %v", err)
	}
	// 非法 action 不消费等待项：仍可用合法应答收尾（顺带清理 goroutine）。
	if err := m.RespondElicitation(info.ID, "48", "cancel", nil); err != nil {
		t.Fatal(err)
	}
	if out := recvElicitationResult(t, done); out.Action != "cancel" {
		t.Fatalf("outcome = %+v", out)
	}
}

// waitForUpdates 等到 collector 收满 n 条更新（超时失败）。
func waitForUpdates(t *testing.T, c *collector, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := len(c.updates)
		c.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("超时未等到 %d 条更新", n)
}

// cursor 的 session/new 在带 MCP 时需要逐个初始化 MCP 子进程，实测最坏
// 202s（MCP 协议版本未回显时的退避重试）。超时上限必须覆盖这个量级，
// 否则会把合法慢误判成死锁并让上层降级终端。
func TestCursorHandshakeTimeoutCoversSlowMCP(t *testing.T) {
	got := handshakeTimeoutFor("cursor")
	if got < 240*time.Second {
		t.Fatalf("cursor 握手超时 = %v，应 ≥ 240s（覆盖 MCP 初始化最坏 202s）", got)
	}
	if other := handshakeTimeoutFor("claude"); other != handshakeTimeout {
		t.Fatalf("非 cursor 工具应保持默认超时 %v，got %v", handshakeTimeout, other)
	}
}

type slowCloseConn struct {
	*fakeConn
	delay time.Duration
}

func (c *slowCloseConn) Close() error {
	time.Sleep(c.delay)
	return c.fakeConn.Close()
}

type seqBackend struct {
	conns []Conn
	n     int
}

func (b *seqBackend) Start(spec Spec, h acp.Handler) (Conn, error) {
	c := b.conns[b.n]
	b.n++
	return c, nil
}

func TestCloseAllConcurrentClosesInParallel(t *testing.T) {
	const delay = 300 * time.Millisecond
	b := &seqBackend{conns: []Conn{
		&slowCloseConn{fakeConn: &fakeConn{waitCh: make(chan struct{})}, delay: delay},
		&slowCloseConn{fakeConn: &fakeConn{waitCh: make(chan struct{})}, delay: delay},
	}}
	m := NewManager(b, nil, nil, nil)
	for _, key := range []string{"new:1", "new:2"} {
		if _, err := m.Open(key, Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, ""); err != nil {
			t.Fatalf("open %s: %v", key, err)
		}
	}

	start := time.Now()
	m.CloseAllConcurrent()
	elapsed := time.Since(start)
	if elapsed >= 2*delay-100*time.Millisecond {
		t.Fatalf("并发关闭耗时 %v，接近串行（%v）", elapsed, 2*delay)
	}
	if got := len(m.List()); got != 0 {
		t.Fatalf("关闭后仍剩 %d 个会话", got)
	}
}
