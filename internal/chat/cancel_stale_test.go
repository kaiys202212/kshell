package chat

import (
	"sync"
	"testing"
	"time"
)

// 取消（stop="cancelled"）是「连接已中毒」的信号：claude ACP 适配器在
// session/cancel 后会把遗留的 session_state_changed: idle 留在流里，下一条
// prompt 秒回零输出 end_turn。取消收尾必须静默标记 stale，交给宿主在下一次
// 发送前重建，否则消息会喂给失效连接，只能等宽限窗兜底报误导性横幅。
func TestCancelledResponseMarksStale(t *testing.T) {
	// 缩短宽限窗：否则「未进入空回合兜底」的负向断言在默认 6s 内永远为真，
	// 回归（把 cancelled 判成零输出）无法被本用例捕获。
	oldGrace := emptyTurnGrace
	emptyTurnGrace = 30 * time.Millisecond
	t.Cleanup(func() { emptyTurnGrace = oldGrace })

	b := &fakeBackend{conn: &fakeConn{waitCh: make(chan struct{}), stop: "cancelled"}}
	col := &collector{}
	m := NewManager(b, col.onUpdate, col.onPermission, col.onExit)
	t.Cleanup(m.CloseAll)

	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return countTurnDone(col, "cancelled") == 1 })

	st, ok := m.Get(info.ID)
	if !ok {
		t.Fatalf("会话不在册: %s", info.ID)
	}
	if !st.Stale {
		t.Fatalf("取消收尾后应标记 stale，实际=%+v", st)
	}
	// 取消是用户主动操作：不得写错误文案，也不得进入空回合兜底。
	if st.Error != "" {
		t.Fatalf("取消不得写入 Error，实际=%q", st.Error)
	}
	time.Sleep(3 * emptyTurnGrace) // 越过缩短后的宽限窗
	if hasErrorText(col, "err.chat.empty_turn") {
		t.Fatal("cancel 返回后不得再判空回合")
	}
}

// 取消超时（agent 收取消通知后不回包）：看门狗收口同属「用户要求取消」，
// 连接更可疑，必须同样标 stale。
func TestCancelTimeoutMarksStale(t *testing.T) {
	oldCancel := cancelTimeout
	cancelTimeout = 100 * time.Millisecond
	t.Cleanup(func() { cancelTimeout = oldCancel })

	m, b, _ := newTestManager(t)
	t.Cleanup(m.CloseAll)
	gate := make(chan struct{})
	b.conn.promptGate = gate // agent 收取消通知但不回包
	var once sync.Once
	closeGate := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(closeGate) // 断言失败提前返回时也要放行，避免 Prompt goroutine 挂死
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	if err := m.Cancel(info.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusReady)
	if st, ok := m.Get(info.ID); !ok || !st.Stale {
		t.Fatalf("取消超时收口后应标记 stale，实际=%+v", st)
	}
	closeGate() // 放行迟到响应
}

// 边界（记录当前行为，防回归）：用户停止后立刻再发，消息在运行期入队；
// cancelled 收尾会把它投给同一连接。消息本身不得丢失；彻底「投递前先重建」
// 需要宿主钩子，另行评估（见 docs/plans/2026-11-23-acp-cancel-stale-design.md）。
func TestCancelledTurnDoesNotDropQueuedMessage(t *testing.T) {
	m, b, c := newTestManager(t)
	t.Cleanup(m.CloseAll)
	b.conn.stop = "cancelled"
	b.conn.promptGate = make(chan struct{})
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Prompt(info.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, info.ID, StatusRunning)
	if err := m.Prompt(info.ID, "second"); err != nil { // 运行中：入队
		t.Fatal(err)
	}
	close(b.conn.promptGate)
	// Prompt 计数在投递入口即自增，turn_done 收尾更晚：必须等收尾落地再断言，
	// 否则高负载下会读到 1 而偶发失败。
	waitFor(t, func() bool { return countTurnDone(c, "cancelled") == 2 })
	if got := b.conn.prompts; len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("队列消息投递顺序异常: %v", got)
	}
}