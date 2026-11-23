package chat

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
)

// 成功结束（end_turn）但整轮零活动：宽限窗后必须补一条可见 error 并打 stale，
// 否则「自动续跑/重发后 agent 静默」在时间线上完全无痕（2026-11-21 真机事故）。
func TestZeroOutputTurnFlagsErrorAndStale(t *testing.T) {
	old := emptyTurnGrace
	emptyTurnGrace = 30 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = old })

	m, _, c := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return hasErrorText(c, "err.chat.empty_turn") })
	if st, ok := m.Get(info.ID); !ok || !st.Stale {
		t.Fatalf("空回合后应标记 stale，实际=%+v", st)
	}
}

// 宽限窗内迟到的真实输出（如 11-22 案：空 done 先到、400 晚 1.4s）不得被误报空回合。
func TestZeroOutputTurnGraceCancelledByLateActivity(t *testing.T) {
	old := emptyTurnGrace
	emptyTurnGrace = 80 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = old })

	m, b, c := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	// 先确认宽限定时器已武装，再注入迟到活动——否则活动可能在收尾前到达，
	// 走的不是 finalizeEmptyTurn 的守卫分支，用例会变成假绿。
	waitFor(t, func() bool {
		m.mu.Lock()
		s := m.byID[info.ID]
		armed := s != nil && s.emptyTurnTimer != nil
		m.mu.Unlock()
		return armed
	})
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"late"}}`))
	time.Sleep(150 * time.Millisecond)
	if hasErrorText(c, "err.chat.empty_turn") {
		t.Fatal("宽限窗内有活动，不得报空回合")
	}
	if st, _ := m.Get(info.ID); st.Stale {
		t.Fatalf("有活动的回合不得标 stale: %+v", st)
	}
}

// 自动续跑轮零输出：用独立 key 告知用户「自动续跑未产生任何输出」，并标 stale
// 供下一次发送触发重建。
func TestAutoResumeZeroOutputFlagsNoop(t *testing.T) {
	old := emptyTurnGrace
	emptyTurnGrace = 30 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = old })

	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests"), nil}}
	col := &collector{}
	m := NewManager(&fakeBackend{conn: c}, col.onUpdate, col.onPermission, col.onExit)
	m.SetAutoResume(true, 0, func() string { return autoResumeTextForTest })
	t.Cleanup(m.CloseAll)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return c.promptCount() >= 2 })
	waitFor(t, func() bool { return hasErrorText(col, "err.chat.auto_resume_noop") })
	if st, ok := m.Get(info.ID); !ok || !st.Stale {
		t.Fatalf("自动续跑空回合后应标记 stale，实际=%+v", st)
	}
}

// 活动更新（assistant/thought/tool/plan）到达即清除 stale：会话恢复输出后
// 下一次发送不应再触发重建。
func TestActivityClearsStale(t *testing.T) {
	old := emptyTurnGrace
	emptyTurnGrace = 30 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = old })

	m, b, _ := newTestManager(t)
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		st, ok := m.Get(info.ID)
		return ok && st.Stale
	})
	b.last.SessionUpdate("sess-new", json.RawMessage(`{"sessionUpdate":"agent_thought_chunk","messageId":"t1","content":{"type":"text","text":"back"}}`))
	waitFor(t, func() bool {
		st, ok := m.Get(info.ID)
		return ok && !st.Stale
	})
}

// freshConnBackend 每次 Start 返回独立 fakeConn（模拟真实每次重建起新进程）。
type freshConnBackend struct {
	mu    sync.Mutex
	conns []*fakeConn
}

func (b *freshConnBackend) Start(spec Spec, h acp.Handler) (Conn, error) {
	c := &fakeConn{waitCh: make(chan struct{})}
	b.mu.Lock()
	b.conns = append(b.conns, c)
	b.mu.Unlock()
	return c, nil
}

func (b *freshConnBackend) latest() *fakeConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conns[len(b.conns)-1]
}

func hasErrorText(c *collector, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, u := range c.updates {
		if u.Type == "error" && u.Text == text {
			return true
		}
	}
	return false
}


// stale 会话同 key 重建由 Open 自己完成：必须继承旧时间线的 Seq 水位
// （不重放分支从 Seq=1 起重计会被前端「Seq<=last」门控全部丢弃，时间线冻结）。
func TestOpenStaleRebuildsAndKeepsSeq(t *testing.T) {
	old := emptyTurnGrace
	emptyTurnGrace = 20 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = old })

	// 每次 Start 返回全新 fakeConn：重建时 Open 会异步 Close 旧连接，若新旧
	// 共用同一实例（fakeBackend 的默认形态），新会话的 watchExit 会被旧连接
	// 的关闭唤醒，用例随机拿到 err.chat.gone（实测 -count=100 有 7~15% 红）。
	b := &freshConnBackend{}
	col := &collector{}
	m := NewManager(b, col.onUpdate, col.onPermission, col.onExit)
	c := col
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return hasErrorText(c, "err.chat.empty_turn") })
	hist := m.History(info.ID)
	oldSeq := hist[len(hist)-1].Seq

	out, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("stale 重建: %v", err)
	}
	if out.ID == info.ID {
		t.Fatalf("stale 会话必须重建, 仍返回旧 ID %s", out.ID)
	}
	if _, ok := m.Get(info.ID); ok {
		t.Fatal("旧会话应已摘除")
	}
	m.mu.Lock()
	got := m.byID[out.ID].seq
	m.mu.Unlock()
	if got != oldSeq {
		t.Fatalf("重建后 Seq 水位应继承 %d, got %d", oldSeq, got)
	}
	// 新事件必须越过旧水位，否则前端门控会继续丢弃。
	if err := m.Prompt(out.ID, "again"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		h := m.History(out.ID)
		return len(h) > 0 && h[len(h)-1].Seq > oldSeq
	})
}
