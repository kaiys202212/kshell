package chat

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const autoResumeTextForTest = "继续未完成的任务"

func newAutoResumeTestManager(t *testing.T, c *fakeConn) *Manager {
	t.Helper()
	b := &fakeBackend{conn: c}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	m.SetAutoResume(true, 0, func() string { return autoResumeTextForTest })
	return m
}

func promptAt(c *fakeConn, i int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i < 0 || i >= len(c.prompts) {
		return ""
	}
	return c.prompts[i]
}

func TestAutoResumeIgnoresPreviousTurnStderr(t *testing.T) {
	c := &fakeConn{
		waitCh:         make(chan struct{}),
		stderrOnPrompt: []string{"old error: 429 too many requests", ""},
		promptErrs:     []error{errors.New("invalid params"), errors.New("Internal error")},
	}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool {
		cur, ok := m.Get(info.ID)
		return ok && cur.Status == StatusReady
	})
	_ = m.Prompt(info.ID, "用户再次输入")
	waitFor(t, func() bool { return c.promptCount() >= 2 })
	time.Sleep(50 * time.Millisecond)
	if n := c.promptCount(); n != 2 {
		t.Fatalf("prompt count = %d, want 2（旧轮 stderr 不得触发续跑）", n)
	}
}

func TestAutoResumeCanceledDuringTurn(t *testing.T) {
	gate := make(chan struct{})
	c := &fakeConn{waitCh: make(chan struct{}), promptGate: gate, promptErrs: []error{errors.New("stream error")}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 1 })
	if err := m.Cancel(info.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	close(gate)
	time.Sleep(100 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("prompt count = %d, want 1（用户取消后不得自动续跑）", n)
	}
}

func TestAutoResumeSkipsDeadConn(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), deadOnPromptErr: true, promptErrs: []error{errors.New("429 too many requests")}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	time.Sleep(100 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("prompt count = %d, want 1（连接已死不得续跑）", n)
	}
}

func TestAutoResumeTimelineOrder(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests"), nil}}
	b := &fakeBackend{conn: c}
	col := &collector{}
	m := NewManager(b, col.onUpdate, col.onPermission, col.onExit)
	m.SetAutoResume(true, 100*time.Millisecond, func() string { return autoResumeTextForTest })
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool {
		col.mu.Lock()
		defer col.mu.Unlock()
		var seenError, seenAuto bool
		for _, u := range col.updates {
			if u.Type == "error" {
				seenError = true
			}
			if seenError && u.Type == "user" && u.Text == autoResumeTextForTest {
				seenAuto = true
			}
		}
		return seenAuto
	})
	col.mu.Lock()
	defer col.mu.Unlock()
	errIdx, autoIdx := -1, -1
	for i, u := range col.updates {
		if u.Type == "error" && errIdx < 0 {
			errIdx = i
		}
		if u.Type == "user" && u.Text == autoResumeTextForTest && autoIdx < 0 {
			autoIdx = i
		}
	}
	if errIdx < 0 || autoIdx < 0 || errIdx > autoIdx {
		t.Fatalf("时间线顺序错误: error=%d auto=%d updates=%+v", errIdx, autoIdx, col.updates)
	}
}

func TestAutoResumeResetsOnNewUserTurn(t *testing.T) {
	c := &fakeConn{
		waitCh: make(chan struct{}),
		promptErrs: []error{
			errors.New("429 too many requests"),
			errors.New("429 too many requests"),
			errors.New("429 too many requests"),
			errors.New("429 too many requests"),
		},
	}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	// 每轮最多两次自动续跑；零延迟下计数可能跳过 2，故用 >= 判定。
	waitFor(t, func() bool { return c.promptCount() >= 2 })
	waitFor(t, func() bool {
		cur, ok := m.Get(info.ID)
		return ok && cur.Status == StatusReady
	})
	// 等首轮两次自动续跑全部落稳（计数到上限后短暂不变），再取基线。
	waitFor(t, func() bool { return c.promptCount() >= 3 })
	time.Sleep(40 * time.Millisecond)
	before := c.promptCount()
	_ = m.Prompt(info.ID, "second")
	// 用户新轮次重置预算：失败后必须再出现一条自动续跑（而不只是用户消息本身）。
	waitFor(t, func() bool { return c.promptCount() >= before+2 })
	if got := promptAt(c, before+1); got != autoResumeTextForTest {
		t.Fatalf("用户新轮后应再自动续跑, prompts=%v", c.prompts)
	}
}

func TestAutoResumeOnTransientError(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests"), nil}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, err := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := m.Prompt(info.ID, "hi"); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	waitFor(t, func() bool { return c.promptCount() == 2 })
	if got := promptAt(c, 1); got != autoResumeTextForTest {
		t.Fatalf("second prompt = %q, want %q", got, autoResumeTextForTest)
	}
}

func TestAutoResumeStopsAfterTwoAttempts(t *testing.T) {
	// 两次自动续跑后仍失败：不再续跑（上限 2，避免把确定性故障拖成循环）。
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{
		errors.New("429 too many requests"),
		errors.New("503 unavailable"),
		errors.New("429 too many requests"),
	}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 3 })
	time.Sleep(80 * time.Millisecond)
	if n := c.promptCount(); n != 3 {
		t.Fatalf("prompt count = %d, want 3（首次 + 两次自动续跑）", n)
	}
}

// 本轮失败前已耗时超过长回合阈值（CLI 内部已自行长退避重试，如 504 连发 10 分钟），
// 再自动续跑一轮多半仍在同一失败窗口：放弃自动续跑，让用户看到错误自行决定。
func TestAutoResumeSkippedForLongTurn(t *testing.T) {
	gate := make(chan struct{})
	c := &fakeConn{waitCh: make(chan struct{}), promptGate: gate, promptErrs: []error{errors.New("429 too many requests")}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 1 })
	m.mu.Lock()
	s := m.byID[info.ID]
	s.turnStart = time.Now().Add(-autoResumeLongTurnSkip - time.Minute)
	m.mu.Unlock()
	close(gate)
	waitFor(t, func() bool {
		cur, ok := m.Get(info.ID)
		return ok && cur.Status == StatusReady
	})
	time.Sleep(80 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("长回合失败不得自动续跑, prompt count = %d, want 1", n)
	}
}

func TestAutoResumeSkipsDeterministicError(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("invalid params: model not found")}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("prompt count = %d, want 1", n)
	}
}

func TestAutoResumeCanceledByNewUserPrompt(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests"), nil}}
	b := &fakeBackend{conn: c}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	m.SetAutoResume(true, 100*time.Millisecond, func() string { return autoResumeTextForTest })
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool {
		cur, ok := m.Get(info.ID)
		return ok && cur.Status == StatusReady
	})
	_ = m.Prompt(info.ID, "用户新输入")
	waitFor(t, func() bool { return c.promptCount() == 2 })
	time.Sleep(150 * time.Millisecond)
	if n := c.promptCount(); n != 2 {
		t.Fatalf("prompt count = %d, want 2", n)
	}
	if got := promptAt(c, 1); !strings.Contains(got, "用户新输入") {
		t.Fatalf("second prompt = %q, want user input", got)
	}
}

func TestAutoResumeSkipsPendingPermission(t *testing.T) {
	m := NewManager(&fakeBackend{}, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	m.SetAutoResume(true, 0, func() string { return autoResumeTextForTest })
	s := &session{
		id:            "c1",
		info:          Info{Status: StatusReady},
		conn:          &fakeConn{},
		pending:       map[string]chan permissionResult{"r1": make(chan permissionResult, 1)},
		pendingElicit: map[string]chan elicitationResult{},
	}
	m.byID[s.id] = s
	m.mu.Lock()
	m.scheduleAutoResumeLocked(s, s.autoResumeToken, errors.New("429 too many requests"), "", "")
	m.mu.Unlock()
	if s.autoResumeTimer != nil {
		t.Fatal("有等待中的权限请求时不得安排自动续跑")
	}
}

func TestAutoResumeCanceledByClose(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests")}}
	b := &fakeBackend{conn: c}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	m.SetAutoResume(true, 100*time.Millisecond, func() string { return autoResumeTextForTest })
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 1 })
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("prompt count = %d, want 1（关闭后不得续跑）", n)
	}
}

func TestAutoResumeSkipsWhenUserQueued(t *testing.T) {
	gate := make(chan struct{})
	c := &fakeConn{waitCh: make(chan struct{}), promptGate: gate, promptErrs: []error{errors.New("429 too many requests"), nil}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "first")
	waitFor(t, func() bool { return c.promptCount() == 1 })
	_ = m.Prompt(info.ID, "用户排队消息")
	close(gate)
	waitFor(t, func() bool { return c.promptCount() == 2 })
	if got := promptAt(c, 1); !strings.Contains(got, "用户排队消息") {
		t.Fatalf("second prompt = %q, want queued user message", got)
	}
	time.Sleep(50 * time.Millisecond)
	if n := c.promptCount(); n != 2 {
		t.Fatalf("prompt count = %d, want 2", n)
	}
}

func TestAutoResumeOnRefusalWithTransientStderr(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), stop: "refusal", stderrOnPrompt: []string{"error: 429 too many requests"}}
	m := newAutoResumeTestManager(t, c)
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	waitFor(t, func() bool { return c.promptCount() == 2 })
}

func TestAutoResumeDisabledByDefault(t *testing.T) {
	c := &fakeConn{waitCh: make(chan struct{}), promptErrs: []error{errors.New("429 too many requests")}}
	b := &fakeBackend{conn: c}
	m := NewManager(b, func(string, Update) {}, func(string, PermissionRequest) {}, func(string, int, string) {})
	defer m.CloseAll()
	info, _ := m.Open("new:1", Info{Kind: KindNew, Workspace: "/w"}, Spec{Path: "x"}, "")
	_ = m.Prompt(info.ID, "hi")
	time.Sleep(100 * time.Millisecond)
	if n := c.promptCount(); n != 1 {
		t.Fatalf("prompt count = %d, want 1", n)
	}
}
