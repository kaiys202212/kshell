package agentapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// findTool 从 buildLoopTools 结果里按名字取工具。
func findTool(t *testing.T, tools []loopTool, name string) loopTool {
	t.Helper()
	for _, tl := range tools {
		if tl.def.Name == name {
			return tl
		}
	}
	t.Fatalf("工具 %s 未注册", name)
	return loopTool{}
}

func TestResolveWorkspaceRef(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{
		{ID: `D:\ws\alpha`, Label: "alpha"},
		{ID: `D:\ws\beta`, Label: "beta"},
		{ID: `D:\other\dup`, Label: "dup"},
		{ID: `D:\another\dup`, Label: "dup"},
	}
	if got, err := api.resolveWorkspaceRef(`d:\ws\alpha`); err != nil || got.ID != `D:\ws\alpha` {
		t.Fatalf("路径解析 = %+v, %v", got, err)
	}
	if got, err := api.resolveWorkspaceRef("beta"); err != nil || got.Label != "beta" {
		t.Fatalf("名称解析 = %+v, %v", got, err)
	}
	if _, err := api.resolveWorkspaceRef("dup"); err == nil || !strings.Contains(err.Error(), "不唯一") {
		t.Fatalf("重名应报歧义: %v", err)
	}
	if _, err := api.resolveWorkspaceRef("missing"); err == nil || !strings.Contains(err.Error(), "找不到项目") {
		t.Fatalf("未知项目应报错: %v", err)
	}
}

func TestValidateSessionID(t *testing.T) {
	for _, ok := range []string{"abc-123_X", strings.Repeat("a", 128)} {
		if err := validateSessionID(ok); err != nil {
			t.Fatalf("%q 应合法: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../x", "a/b", `a\b`, "a b", strings.Repeat("a", 129)} {
		if err := validateSessionID(bad); err == nil {
			t.Fatalf("%q 应非法", bad)
		}
	}
}

func TestReadSessionToolRendersEntries(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	base := time.Date(2026, 5, 25, 15, 59, 10, 0, time.UTC)
	long := strings.Repeat("长", 1200)
	f.history = map[string]SessionHistory{
		"d:/ws/a|sess-1": {
			Session: Session{SessionID: "sess-1", Title: "修复登录", Tool: "claude", Workspace: "d:/ws/a"},
			Entries: []SessionEntry{
				{Role: "user", Kind: EntryKindMessage, Text: "修复上传白名单", Ts: base.UnixMilli()},
				{Role: "assistant", Kind: EntryKindThinking, Text: "先看文件", Ts: base.Add(time.Second).UnixMilli()},
				{Role: "assistant", Kind: EntryKindToolUse, Name: "Read", Text: `{"path":"main.go"}`, Ts: base.Add(2 * time.Second).UnixMilli()},
				{Role: "tool", Kind: EntryKindToolResult, Text: "package main", Ts: base.Add(3 * time.Second).UnixMilli()},
				{Role: "assistant", Kind: EntryKindMessage, Text: long, Ts: base.Add(4 * time.Second).UnixMilli()},
			},
		},
	}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	tl := findTool(t, tools, "read_session")
	out, err := tl.run(`{"workspace":"alpha","session_id":"sess-1","limit":5}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	for _, want := range []string{
		"会话「修复登录」", "session_id=sess-1", "工具=claude", "共 5 条",
		"用户: 修复上传白名单", "助手(思考): 先看文件", "助手(工具调用 Read)", `{"path":"main.go"}`,
		"工具结果: package main", "截断，原 1200 字",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q:\n%s", want, out)
		}
	}
}

func TestReadSessionToolPaginationAndTimeFilter(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	base := time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC)
	var entries []SessionEntry
	for i := 0; i < 6; i++ {
		entries = append(entries, SessionEntry{
			Role: "user", Kind: EntryKindMessage, Text: string(rune('A' + i)),
			Ts: base.Add(time.Duration(i) * time.Hour).UnixMilli(),
		})
	}
	f.history = map[string]SessionHistory{
		"d:/ws/a|s": {Session: Session{SessionID: "s", Title: "分页"}, Entries: entries},
	}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	tl := findTool(t, tools, "read_session")

	out, err := tl.run(`{"workspace":"d:/ws/a","session_id":"s","limit":2}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	if !strings.Contains(out, "第 5–6 条") || !strings.Contains(out, "更早还有 4 条") {
		t.Fatalf("应返回最后两条并提示翻页:\n%s", out)
	}
	if strings.Contains(out, "\n[1]") {
		t.Fatalf("分页后编号应从 5 开始:\n%s", out)
	}
	before := base.Add(3 * time.Hour).Format(time.RFC3339)
	out, err = tl.run(`{"workspace":"d:/ws/a","session_id":"s","limit":2,"before":"` + before + `"}`)
	if err != nil {
		t.Fatalf("read_session before: %v", err)
	}
	if !strings.Contains(out, "用户: B") || !strings.Contains(out, "用户: C") || strings.Contains(out, "用户: D") {
		t.Fatalf("before 应排他截到 10:00/11:00:\n%s", out)
	}

	out, err = tl.run(`{"workspace":"d:/ws/a","session_id":"s","limit":10,"since":"2026-05-25","until":"2026-05-25T11:30:00Z"}`)
	if err != nil {
		t.Fatalf("read_session since/until: %v", err)
	}
	if !strings.Contains(out, "时间范围筛选后 2 条") {
		t.Fatalf("时间过滤条数不符:\n%s", out)
	}

	// offset 按条数向更早翻页：同时间戳条目不会因为 before 排他而丢失。
	out, err = tl.run(`{"workspace":"d:/ws/a","session_id":"s","limit":2,"offset":2}`)
	if err != nil {
		t.Fatalf("read_session offset: %v", err)
	}
	if !strings.Contains(out, "第 3–4 条") || !strings.Contains(out, "用户: C") || !strings.Contains(out, "用户: D") {
		t.Fatalf("offset 翻页结果不符:\n%s", out)
	}
	if !strings.Contains(out, "offset=2") || !strings.Contains(out, "更早还有 2 条") {
		t.Fatalf("offset 提示不符:\n%s", out)
	}

	// 非字符串时间参数必须报错，不能静默忽略。
	if _, err := tl.run(`{"workspace":"d:/ws/a","session_id":"s","since":123}`); err == nil || !strings.Contains(err.Error(), "必须是字符串") {
		t.Fatalf("非字符串 since 应报错: %v", err)
	}
}

func TestReadSessionToolErrors(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	tl := findTool(t, tools, "read_session")

	if _, err := tl.run(`{"workspace":"alpha","session_id":"../x"}`); err == nil || !strings.Contains(err.Error(), "session_id") {
		t.Fatalf("非法 session_id 应报错: %v", err)
	}
	if _, err := tl.run(`{"workspace":"nope","session_id":"s"}`); err == nil || !strings.Contains(err.Error(), "找不到项目") {
		t.Fatalf("未知项目应报错: %v", err)
	}
	f.historyErr = map[string]error{"d:/ws/a|missing": ErrNotFound}
	if _, err := tl.run(`{"workspace":"alpha","session_id":"missing"}`); err == nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("后端不存在应透传 ErrNotFound: %v", err)
	}
}

func TestListSessionsWorkspaceFilter(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	ts := time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC).UnixNano()
	f.wsSessions = map[string][]Session{
		"d:/ws/a": {
			{SessionID: "sess-2", Tool: "claude", Title: "新任务", Status: StatusDisk, LastTs: ts},
			{SessionID: "sess-1", Tool: "codex", Title: "旧任务", Status: StatusDisk},
		},
	}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	tl := findTool(t, tools, "list_sessions")
	out, err := tl.run(`{"workspace":"alpha"}`)
	if err != nil {
		t.Fatalf("list_sessions: %v", err)
	}
	for _, want := range []string{"项目 alpha（d:/ws/a）", "session_id=sess-2", "「新任务」", "session_id=sess-1", "2026-05-25"} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "活跃会话") {
		t.Fatalf("按项目过滤时不应混入活跃会话:\n%s", out)
	}
	// 不带参数仍走全量快照，不报错。
	if _, err := tl.run(`{}`); err != nil {
		t.Fatalf("空参数 list_sessions 应可用: %v", err)
	}
}

// 单次输出总长封顶：超限时明确标注剩余条数，仍保留可继续读取的提示。
func TestReadSessionToolOutputCap(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	var entries []SessionEntry
	for i := 0; i < 40; i++ {
		entries = append(entries, SessionEntry{Role: "user", Kind: EntryKindMessage, Text: strings.Repeat("长", 1000)})
	}
	f.history = map[string]SessionHistory{"d:/ws/a|big": {Session: Session{SessionID: "big"}, Entries: entries}}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	out, err := findTool(t, tools, "read_session").run(`{"workspace":"alpha","session_id":"big","limit":40}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	if len([]rune(out)) > historyOutputRuneMax+500 {
		t.Fatalf("输出超上限: %d runes", len([]rune(out)))
	}
	if !strings.Contains(out, "输出已达长度上限") {
		t.Fatalf("缺少封顶提示:\n%s", out[:200])
	}
}

// 预算不足时保留最新条目（先丢最旧），并给出 offset 翻页提示。
func TestReadSessionToolOutputCapKeepsNewest(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	var entries []SessionEntry
	for i := 1; i <= 40; i++ {
		entries = append(entries, SessionEntry{
			Role: "user", Kind: EntryKindMessage,
			Text: fmt.Sprintf("%02d ", i) + strings.Repeat("长", 980),
		})
	}
	f.history = map[string]SessionHistory{"d:/ws/a|big": {Session: Session{SessionID: "big"}, Entries: entries}}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	out, err := findTool(t, tools, "read_session").run(`{"workspace":"alpha","session_id":"big","limit":40}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	if !strings.Contains(out, "[40] 用户: 40 ") {
		t.Fatalf("最新条目应保留:\n%s", out)
	}
	if strings.Contains(out, "[1] 用户: 01 ") {
		t.Fatalf("最旧条目应被预算裁掉:\n%s", out)
	}
	if !strings.Contains(out, "条未展示；可用 offset=") {
		t.Fatalf("缺少 offset 翻页提示:\n%s", out)
	}
}

// 无逐条时间戳的会话：分页只能提示增大 limit；时间过滤不得混入无时间条目。
func TestReadSessionHistoryNoTimestamp(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	f.history = map[string]SessionHistory{"d:/ws/a|n": {
		Session: Session{SessionID: "n"},
		Entries: []SessionEntry{
			{Role: "user", Kind: EntryKindMessage, Text: "一"},
			{Role: "user", Kind: EntryKindMessage, Text: "二"},
			{Role: "user", Kind: EntryKindMessage, Text: "三"},
		},
	}}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	tl := findTool(t, tools, "read_session")

	out, err := tl.run(`{"workspace":"alpha","session_id":"n","limit":2}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	if !strings.Contains(out, "更早还有 1 条，可用 offset=2 继续读取") {
		t.Fatalf("无时间戳分页提示不符:\n%s", out)
	}
	out, err = tl.run(`{"workspace":"alpha","session_id":"n","since":"2026-01-01"}`)
	if err != nil {
		t.Fatalf("read_session since: %v", err)
	}
	if !strings.Contains(out, "没有逐条时间戳，无法按时间范围筛选") {
		t.Fatalf("无时间戳条目不应通过时间过滤，且应提示原因:\n%s", out)
	}
}

// 有时间戳但落在范围外：报「范围内没有」，不要误报存储格式不支持时间。
func TestReadSessionHistoryTimeFilterEmpty(t *testing.T) {
	api, f := newLoopAPI(t)
	f.workspaces = []Option{{ID: "d:/ws/a", Label: "alpha"}}
	f.history = map[string]SessionHistory{"d:/ws/a|t": {
		Session: Session{SessionID: "t"},
		Entries: []SessionEntry{
			{Role: "user", Kind: EntryKindMessage, Text: "一", Ts: time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local).UnixMilli()},
		},
	}}
	tools := api.buildLoopTools(context.Background(), &loopState{})
	out, err := findTool(t, tools, "read_session").run(`{"workspace":"alpha","session_id":"t","since":"2026-02-01"}`)
	if err != nil {
		t.Fatalf("read_session: %v", err)
	}
	if !strings.Contains(out, "指定时间范围内没有可见条目") {
		t.Fatalf("范围外应为空结果提示:\n%s", out)
	}
}
