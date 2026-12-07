package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Claude/CodeBuddy JSONL：正文、思考、工具调用、工具结果、时间戳与 meta 过滤。
func TestReadSessionEntriesClaudeJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ses.jsonl")
	lines := []string{
		`{"type":"progress","timestamp":"2026-05-25T15:58:56.545Z"}`,
		`{"type":"user","timestamp":"2026-05-25T15:59:10.100Z","message":{"role":"user","content":"修复上传白名单"}}`,
		`{"type":"assistant","timestamp":"2026-05-25T16:01:00.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"先看文件"},{"type":"text","text":"我先查一下"},{"type":"tool_use","id":"t1","name":"Read","input":{"path":"main.go"}}]}}`,
		`{"type":"user","timestamp":"2026-05-25T16:01:02.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"package main"}]}}`,
		`{"type":"user","timestamp":"2026-05-25T16:02:00.000Z","isMeta":true,"message":{"role":"user","content":"<local-command-caveat>忽略</local-command-caveat>"}}`,
		`this line is not json`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	entries, err := ReadSessionEntries(Session{ID: "s1", ToolID: "claude", Path: path})
	if err != nil {
		t.Fatalf("ReadSessionEntries: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("entries = %d, want 5: %+v", len(entries), entries)
	}
	if entries[0].Role != "user" || entries[0].Kind != EntryKindMessage || entries[0].Text != "修复上传白名单" {
		t.Fatalf("user entry = %+v", entries[0])
	}
	if got := entries[0].Time.UTC().Format(time.RFC3339); got != "2026-05-25T15:59:10Z" {
		t.Fatalf("time = %q", got)
	}
	if entries[1].Kind != EntryKindThinking || entries[1].Role != "assistant" || entries[1].Text != "先看文件" {
		t.Fatalf("thinking entry = %+v", entries[1])
	}
	if entries[2].Kind != EntryKindMessage || entries[2].Text != "我先查一下" {
		t.Fatalf("text entry = %+v", entries[2])
	}
	if entries[3].Kind != EntryKindToolUse || entries[3].Name != "Read" || !strings.Contains(entries[3].Text, `"path":"main.go"`) {
		t.Fatalf("tool_use entry = %+v", entries[3])
	}
	if entries[4].Kind != EntryKindToolResult || entries[4].Role != "tool" || entries[4].Text != "package main" {
		t.Fatalf("tool_result entry = %+v", entries[4])
	}
	for _, e := range entries {
		if strings.Contains(e.Text, "local-command-caveat") {
			t.Fatalf("isMeta 记录不应出现: %+v", e)
		}
	}
}

// CodeBuddy JSONL：顶层 role/content + 数字毫秒时间戳，思考与工具调用是独立记录类型。
func TestReadSessionEntriesCodeBuddyJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cb.jsonl")
	lines := []string{
		`{"type":"session-meta","timestamp":1796569471694}`,
		`{"type":"message","role":"user","timestamp":1796569471740,"content":[{"type":"input_text","text":"查一下同步问题"}]}`,
		`{"type":"reasoning","timestamp":1796569485721,"content":[],"rawContent":[{"type":"reasoning_text","text":"先读配置"}]}`,
		`{"type":"function_call","timestamp":1796569486041,"name":"Read","arguments":"{\"file_path\":\"a.go\"}"}`,
		`{"type":"function_call_result","timestamp":1796569486074,"name":"Read","output":{"type":"text","text":"package a"}}`,
		`{"type":"message","role":"assistant","timestamp":1796569487000,"content":[{"type":"output_text","text":"看完了"}]}`,
		`{"type":"summary","timestamp":1796569488000,"summary":"查一下同步问题"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadSessionEntries(Session{ID: "cb1", ToolID: "codebuddy", Path: path})
	if err != nil {
		t.Fatalf("ReadSessionEntries: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("entries = %d, want 5: %+v", len(entries), entries)
	}
	if entries[0].Role != "user" || entries[0].Text != "查一下同步问题" {
		t.Fatalf("user entry = %+v", entries[0])
	}
	if got := entries[0].Time.UnixMilli(); got != 1796569471740 {
		t.Fatalf("数字毫秒时间戳未解析: %d", got)
	}
	if entries[1].Kind != EntryKindThinking || entries[1].Text != "先读配置" {
		t.Fatalf("reasoning entry = %+v", entries[1])
	}
	if entries[2].Kind != EntryKindToolUse || entries[2].Name != "Read" || !strings.Contains(entries[2].Text, "a.go") {
		t.Fatalf("function_call entry = %+v", entries[2])
	}
	if entries[3].Kind != EntryKindToolResult || entries[3].Text != "package a" {
		t.Fatalf("function_call_result entry = %+v", entries[3])
	}
	if entries[4].Role != "assistant" || entries[4].Text != "看完了" {
		t.Fatalf("assistant entry = %+v", entries[4])
	}
}

// Codex rollout：response_item 为主，相邻 event_msg 同文去重，function/reasoning 结构化。
func TestReadSessionEntriesCodexJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := []string{
		`{"timestamp":"2026-09-08T09:58:13.982Z","type":"session_meta","payload":{"session_id":"x","cwd":"/w"}}`,
		`{"timestamp":"2026-09-08T09:59:00.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"看一下部署脚本"}]}}`,
		`{"timestamp":"2026-09-08T09:59:00.001Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"看一下部署脚本"}]}}}`,
		`{"timestamp":"2026-09-08T09:59:10.000Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"先确认端口"}]}}`,
		`{"timestamp":"2026-09-08T09:59:11.000Z","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"cmd\":\"cat deploy.sh\"}","call_id":"c1"}}`,
		`{"timestamp":"2026-09-08T09:59:12.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"timeout 30"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadSessionEntries(Session{ID: "c1", ToolID: "codex", Path: path})
	if err != nil {
		t.Fatalf("ReadSessionEntries: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries = %d, want 4: %+v", len(entries), entries)
	}
	if entries[0].Role != "user" || entries[0].Text != "看一下部署脚本" {
		t.Fatalf("user entry = %+v", entries[0])
	}
	if entries[1].Kind != EntryKindThinking || entries[1].Text != "先确认端口" {
		t.Fatalf("reasoning entry = %+v", entries[1])
	}
	if entries[2].Kind != EntryKindToolUse || entries[2].Name != "shell" || !strings.Contains(entries[2].Text, "deploy.sh") {
		t.Fatalf("function_call entry = %+v", entries[2])
	}
	if entries[3].Kind != EntryKindToolResult || entries[3].Text != "timeout 30" {
		t.Fatalf("function_call_output entry = %+v", entries[3])
	}
}

// Gemini 单 JSON：messages 数组按时间正序抽取。
func TestReadSessionEntriesGeminiJSON(t *testing.T) {
	entries, err := ReadSessionEntries(Session{ID: "g1", ToolID: "gemini", Path: "testdata/gemini/session.json"})
	if err != nil {
		t.Fatalf("ReadSessionEntries: %v", err)
	}
	if len(entries) != 2 || entries[0].Role != "user" || entries[1].Role != "assistant" {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Text != "帮我看下这个构建脚本" || entries[1].Text != "好的" {
		t.Fatalf("entries text = %+v", entries)
	}
}

// 超大会话文件直接拒绝，避免在 AgentHub 循环里全量读取数十 MB JSONL。
func TestReadSessionEntriesTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(transcriptMaxFileBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSessionEntries(Session{ID: "b", ToolID: "claude", Path: path}); err == nil || !strings.Contains(err.Error(), "too_large") {
		t.Fatalf("超大文件应报 too_large: %v", err)
	}
}

func TestReadSessionEntriesNoPath(t *testing.T) {
	if _, err := ReadSessionEntries(Session{ID: "x", ToolID: "claude"}); err == nil {
		t.Fatal("缺少 Path 应报错")
	}
}

// 相邻完全相同的条目只保留一条（Codex response_item 与 event_msg 双写）。
func TestReadSessionEntriesDedupConsecutive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dup.jsonl")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"重复"}}`,
		`{"type":"user","message":{"role":"user","content":"重复"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":"回复"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadSessionEntries(Session{ID: "d1", ToolID: "claude", Path: path})
	if err != nil {
		t.Fatalf("ReadSessionEntries: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2", entries)
	}
}
