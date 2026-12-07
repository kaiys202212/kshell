package providers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 历史会话条目类型。message 是普通对话正文，thinking/tool_use/tool_result
// 是结构化内容，供 AgentHub 管理者按需呈现。
const (
	EntryKindMessage    = "message"
	EntryKindThinking   = "thinking"
	EntryKindToolUse    = "tool_use"
	EntryKindToolResult = "tool_result"
)

var errTranscriptUnsupported = errors.New("err.transcript.unsupported")

// transcriptMaxFileBytes 是单个会话文件的读取上限：JSONL 会话可达数十 MB，
// 在 AgentHub 循环里反复全量解析会拖垮内存与响应，超过直接报错。
const transcriptMaxFileBytes = 16 << 20

// SessionEntry 是历史会话中的一条可见条目（只读）。Time 为零值表示该
// 存储格式没有提供逐条时间戳（如 opencode / cursor store）。
type SessionEntry struct {
	Role string
	Kind string
	Name string
	Text string
	Time time.Time
}

// ReadSessionEntries 解析历史会话的可见条目（时间正序，只读）。覆盖 JSONL
// （Claude/CodeBuddy/Codex/Cursor transcript）、Gemini 单 JSON，以及
// Cursor ACP store / OpenCode SQLite 两种数据库存储；其余格式返回
// errTranscriptUnsupported。
func ReadSessionEntries(s Session) ([]SessionEntry, error) {
	if strings.TrimSpace(s.Path) == "" {
		return nil, errTranscriptNoPath
	}
	if strings.EqualFold(filepath.Ext(s.Path), ".db") {
		return readSessionDBEntries(s)
	}
	if fi, err := os.Stat(s.Path); err == nil && fi.Size() > transcriptMaxFileBytes {
		return nil, fmt.Errorf("err.transcript.too_large: 会话文件 %d MB 超过 %d MB 读取上限", (fi.Size()+(1<<20)-1)>>20, transcriptMaxFileBytes>>20)
	}
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) > 0 && bytes.TrimSpace(raw)[0] == '{' {
		if entries, ok := entriesFromGeminiJSON(raw); ok {
			return entries, nil
		}
	}
	return entriesFromJSONL(raw), nil
}

// readSessionDBEntries 走既有数据库读取路径，不新增另一套 SQL。
func readSessionDBEntries(s Session) ([]SessionEntry, error) {
	if s.ToolID == cursorID || s.ACPOnly {
		if turns, _, err := turnsFromCursorStore(s.Path); err == nil {
			return entriesFromTurns(turns), nil
		}
	}
	if s.ToolID == opencodeID {
		if turns, err := opencodeTranscriptTurns(s); err == nil {
			return entriesFromTurns(turns), nil
		}
	}
	return nil, fmt.Errorf("%w: %s", errTranscriptUnsupported, filepath.Base(s.Path))
}

func entriesFromTurns(turns []previewTurn) []SessionEntry {
	out := make([]SessionEntry, 0, len(turns))
	for _, t := range turns {
		out = append(out, SessionEntry{Role: t.Role, Kind: EntryKindMessage, Text: t.Text})
	}
	return out
}

// entriesFromJSONL 逐行解析记录。坏行与未知类型一律跳过，不让单行脏数据
// 毁掉整段历史。
func entriesFromJSONL(raw []byte) []SessionEntry {
	var out []SessionEntry
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		out = append(out, entriesFromRecord(rec)...)
	}
	return dedupeConsecutiveEntries(out)
}

func entriesFromRecord(rec map[string]any) []SessionEntry {
	typ := strings.ToLower(strings.TrimSpace(stringOr(rec["type"])))
	switch typ {
	case "event_msg":
		return entriesFromCodexEvent(rec)
	case "response_item":
		return entriesFromCodexResponseItem(rec)
	case "function_call", "tool_call":
		// CodeBuddy / Cursor transcript 把工具调用写成独立记录。
		return singleEntry("assistant", EntryKindToolUse, stringOr(rec["name"]), compactJSON(rec["arguments"]), parseEntryTime(rec))
	case "function_call_result", "function_call_output", "tool_result":
		return singleEntry("tool", EntryKindToolResult, stringOr(rec["name"]), toolResultText(rec["output"]), parseEntryTime(rec))
	case "reasoning":
		return singleEntry("assistant", EntryKindThinking, "", reasoningText(rec), parseEntryTime(rec))
	case "", "message", "user", "assistant", "human", "gemini":
		// 继续按消息记录解析。
	default:
		// progress / session_meta / queue-operation / system 等非对话记录。
		return nil
	}
	if truthy(rec["isMeta"]) {
		return nil
	}
	msg, _ := rec["message"].(map[string]any)
	role := previewRole(typ, stringOr(rec["role"]))
	if role == "" && msg != nil {
		role = previewRole("", stringOr(msg["role"]))
	}
	if role == "" {
		return nil
	}
	var content any
	if msg != nil {
		content = msg["content"]
	} else {
		content = rec["content"]
	}
	if content == nil {
		if s, ok := rec["message"].(string); ok {
			content = s
		}
	}
	return entriesFromContent(role, content, parseEntryTime(rec))
}

// entriesFromContent 把 content（字符串或块数组）展开成条目。tool_use /
// tool_result / thinking 单独成条，其余块取其 text。
func entriesFromContent(role string, content any, ts time.Time) []SessionEntry {
	switch c := content.(type) {
	case string:
		return singleEntry(role, EntryKindMessage, "", c, ts)
	case []any:
		var out []SessionEntry
		for _, item := range c {
			block, ok := item.(map[string]any)
			if !ok {
				if s, ok := item.(string); ok {
					out = append(out, singleEntry(role, EntryKindMessage, "", s, ts)...)
				}
				continue
			}
			switch strings.ToLower(stringOr(block["type"])) {
			case "text", "input_text", "output_text":
				out = append(out, singleEntry(role, EntryKindMessage, "", stringOr(block["text"]), ts)...)
			case "thinking", "reasoning":
				text := stringOr(block["thinking"])
				if text == "" {
					text = reasoningText(block)
				}
				out = append(out, singleEntry("assistant", EntryKindThinking, "", text, ts)...)
			case "tool_use", "tool_call", "function_call":
				input := block["input"]
				if input == nil {
					input = block["arguments"]
				}
				out = append(out, singleEntry("assistant", EntryKindToolUse, stringOr(block["name"]), compactJSON(input), ts)...)
			case "tool_result":
				out = append(out, singleEntry("tool", EntryKindToolResult, "", toolResultText(block["content"]), ts)...)
			case "image":
				out = append(out, singleEntry(role, EntryKindMessage, "", "[图片]", ts)...)
			default:
				out = append(out, singleEntry(role, EntryKindMessage, "", stringOr(block["text"]), ts)...)
			}
		}
		return out
	default:
		return nil
	}
}

// entriesFromCodexEvent 解析 rollout 的 event_msg；item_completed 与
// response_item 可能双写同一消息，由 dedupeConsecutiveEntries 收口。
func entriesFromCodexEvent(rec map[string]any) []SessionEntry {
	payload, _ := rec["payload"].(map[string]any)
	if payload == nil {
		return nil
	}
	ts := parseEntryTime(rec)
	if item, _ := payload["item"].(map[string]any); item != nil {
		switch stringOr(item["type"]) {
		case "UserMessage":
			return entriesFromContent("user", item["content"], ts)
		case "AgentMessage", "AssistantMessage":
			return entriesFromContent("assistant", item["content"], ts)
		}
	}
	switch stringOr(payload["type"]) {
	case "user_message":
		return entriesFromContent("user", payload["message"], ts)
	case "agent_message":
		return entriesFromContent("assistant", payload["message"], ts)
	case "agent_reasoning":
		return singleEntry("assistant", EntryKindThinking, "", stringOr(payload["text"]), ts)
	}
	return nil
}

func entriesFromCodexResponseItem(rec map[string]any) []SessionEntry {
	payload, _ := rec["payload"].(map[string]any)
	if payload == nil {
		return nil
	}
	ts := parseEntryTime(rec)
	switch stringOr(payload["type"]) {
	case "message":
		role := previewRole("", stringOr(payload["role"]))
		if role == "" {
			role = "assistant"
		}
		return entriesFromContent(role, payload["content"], ts)
	case "function_call", "custom_tool_call", "local_shell_call":
		name := stringOr(payload["name"])
		if name == "" {
			name = stringOr(payload["type"])
		}
		args := payload["arguments"]
		if args == nil {
			args = payload["input"]
		}
		return singleEntry("assistant", EntryKindToolUse, name, compactJSON(args), ts)
	case "function_call_output", "custom_tool_call_output":
		return singleEntry("tool", EntryKindToolResult, "", toolResultText(payload["output"]), ts)
	case "reasoning":
		return singleEntry("assistant", EntryKindThinking, "", reasoningText(payload), ts)
	}
	return nil
}

// reasoningText 兼容 Codex 的 summary 数组与 content 数组两种推理载荷。
func reasoningText(payload map[string]any) string {
	for _, key := range []string{"rawContent", "summary", "content"} {
		if blocks, ok := payload[key].([]any); ok {
			var parts []string
			for _, bv := range blocks {
				if b, ok := bv.(map[string]any); ok {
					if t := stringOr(b["text"]); t != "" {
						parts = append(parts, t)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	}
	if t := stringOr(payload["text"]); t != "" {
		return t
	}
	return stringOr(payload["thinking"])
}

// entriesFromGeminiJSON 只接受顶层带 messages 的单个 JSON 对象；返回
// ok=false 表示不是 Gemini 形态（继续走 JSONL）。
func entriesFromGeminiJSON(raw []byte) ([]SessionEntry, bool) {
	var rec struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Messages == nil {
		return nil, false
	}
	var out []SessionEntry
	for _, m := range rec.Messages {
		role := previewRole(stringOr(m["type"]), stringOr(m["role"]))
		if role == "" {
			continue
		}
		ts := parseEntryTime(m)
		out = append(out, entriesFromContent(role, m["content"], ts)...)
		if calls, ok := m["toolCalls"].([]any); ok {
			for _, cv := range calls {
				call, _ := cv.(map[string]any)
				if call == nil {
					continue
				}
				out = append(out, singleEntry("assistant", EntryKindToolUse, stringOr(call["name"]), compactJSON(call["args"]), ts)...)
			}
		}
	}
	return dedupeConsecutiveEntries(out), true
}

// singleEntry 构造一条去空白后的条目；空文本不产生条目。
func singleEntry(role, kind, name, text string, ts time.Time) []SessionEntry {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return []SessionEntry{{Role: role, Kind: kind, Name: name, Text: text, Time: ts}}
}

// dedupeConsecutiveEntries 去掉相邻完全相同的条目（Codex 双写），并保留
// 非零时间戳。
func dedupeConsecutiveEntries(in []SessionEntry) []SessionEntry {
	if len(in) == 0 {
		return in
	}
	out := in[:0]
	for _, e := range in {
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.Role == e.Role && prev.Kind == e.Kind && prev.Name == e.Name && prev.Text == e.Text {
				if prev.Time.IsZero() && !e.Time.IsZero() {
					prev.Time = e.Time
				}
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// toolResultText 兼容字符串、文本块数组与嵌套 content 三种工具结果形态。
func toolResultText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			switch v := item.(type) {
			case string:
				parts = append(parts, v)
			case map[string]any:
				if t := stringOr(v["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
		return compactJSON(content)
	case map[string]any:
		if t := stringOr(c["text"]); t != "" {
			return t
		}
		if inner, ok := c["content"]; ok {
			return toolResultText(inner)
		}
		return compactJSON(c)
	default:
		return compactJSON(content)
	}
}

// compactJSON 把工具入参压成一行 JSON；字符串原样返回（可能是 JSON 文本）。
func compactJSON(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// parseEntryTime 兼容顶层 timestamp / payload.timestamp / 数字 ts（毫秒）。
// timestamp 既可能是 RFC3339 字符串（Claude/Codex），也可能是数字毫秒
// （CodeBuddy）。
func parseEntryTime(rec map[string]any) time.Time {
	if t := parseTimeValue(rec["timestamp"]); !t.IsZero() {
		return t
	}
	if payload, ok := rec["payload"].(map[string]any); ok {
		if t := parseTimeValue(payload["timestamp"]); !t.IsZero() {
			return t
		}
	}
	return parseTimeValue(rec["ts"])
}

func parseTimeValue(v any) time.Time {
	switch x := v.(type) {
	case string:
		return parseTimeString(x)
	case float64:
		if x > 0 {
			return time.UnixMilli(int64(x))
		}
	}
	return time.Time{}
}

func parseTimeString(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return time.Time{}
}

func truthy(v any) bool {
	b, _ := v.(bool)
	return b
}
