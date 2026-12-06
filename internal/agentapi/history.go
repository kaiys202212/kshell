package agentapi

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// history.go：AgentHub 历史会话读取（list_sessions 的项目过滤 + read_session）。
// 只读：所有数据来自已扫描的会话索引，不接收文件路径，不写任何文件。

const (
	// historyDefaultLimit 是 read_session 默认返回的最近条目数。
	historyDefaultLimit = 40
	// historyMaxLimit 是 read_session 单次返回条目上限。
	historyMaxLimit = 200
	// historyListCap 是 list_sessions(workspace=...) 列出的项目会话上限。
	historyListCap = 50
	// historyEntryRuneMax 是单条正文的截断长度（rune）。
	historyEntryRuneMax = 1000
	// historyOutputRuneMax 是单次工具输出的总长度上限（rune），防止把模型上下文撑爆。
	historyOutputRuneMax = 16000
)

// sessionIDPattern 限定 session_id 字符集：只允许 UUID / ses_xxx 这类标识，
// 杜绝路径分隔符与 .. 进入文件访问链路。
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// historyQuery 是 read_session 的过滤与分页参数。
type historyQuery struct {
	limit     int
	before    time.Time
	since     time.Time
	until     time.Time
	hasSince  bool
	hasUntil  bool
	hasBefore bool
}

func validateSessionID(id string) error {
	if !sessionIDPattern.MatchString(id) {
		return fmt.Errorf("session_id 非法：只允许字母、数字、下划线和短横线（1-128 位），收到 %q", id)
	}
	return nil
}

// resolveWorkspaceRef 在项目候选里按路径或名称定位工作区：路径精确优先，
// 名称唯一匹配次之；重名报歧义并列出候选，绝不猜。
func (a *API) resolveWorkspaceRef(ref string) (Option, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Option{}, errors.New("缺少 workspace（项目路径或项目名）")
	}
	opts := a.b.Workspaces()
	for _, o := range opts {
		if sameWorkspacePath(o.ID, ref) {
			return o, nil
		}
	}
	var byName []Option
	for _, o := range opts {
		if strings.TrimSpace(o.Label) != "" && strings.EqualFold(strings.TrimSpace(o.Label), ref) {
			byName = append(byName, o)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return Option{}, fmt.Errorf("找不到项目 %q（可用项目：%s）", ref, workspaceCandidatesText(opts))
	default:
		return Option{}, fmt.Errorf("项目名 %q 不唯一，请改用路径：%s", ref, workspaceCandidatesText(byName))
	}
}

// sameWorkspacePath 比较两个项目路径：Windows 大小写不敏感，统一 Clean 归一。
func sameWorkspacePath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(ca, cb)
}

func workspaceCandidatesText(opts []Option) string {
	if len(opts) == 0 {
		return "（无）"
	}
	parts := make([]string, 0, len(opts))
	for _, o := range opts {
		if o.Label != "" {
			parts = append(parts, fmt.Sprintf("%s → %s", o.Label, o.ID))
		} else {
			parts = append(parts, o.ID)
		}
	}
	return strings.Join(parts, "；")
}

// workspaceDisplay 返回项目展示名：名称优先，缺省用路径最后一段。
func workspaceDisplay(o Option) string {
	if strings.TrimSpace(o.Label) != "" {
		return o.Label
	}
	if base := filepath.Base(filepath.Clean(o.ID)); base != "" && base != "." {
		return base
	}
	return o.ID
}

// parseHistoryQuery 解析 limit / before / since / until。limit 超限钳制，
// 时间格式非法直接报错，避免模型以为筛选生效却拿到未过滤结果。
func parseHistoryQuery(m map[string]any) (historyQuery, error) {
	q := historyQuery{limit: historyDefaultLimit}
	if n := argInt(m, "limit"); n > 0 {
		q.limit = n
	}
	if q.limit > historyMaxLimit {
		q.limit = historyMaxLimit
	}
	var err error
	if s := argStr(m, "before"); s != "" {
		if q.before, err = parseHistoryTime(s, false); err != nil {
			return q, fmt.Errorf("before 时间格式非法：%w", err)
		}
		q.hasBefore = true
	}
	if s := argStr(m, "since"); s != "" {
		if q.since, err = parseHistoryTime(s, false); err != nil {
			return q, fmt.Errorf("since 时间格式非法：%w", err)
		}
		q.hasSince = true
	}
	if s := argStr(m, "until"); s != "" {
		if q.until, err = parseHistoryTime(s, true); err != nil {
			return q, fmt.Errorf("until 时间格式非法：%w", err)
		}
		q.hasUntil = true
	}
	return q, nil
}

// parseHistoryTime 兼容 RFC3339 与 YYYY-MM-DD[ HH:MM[:SS]]（本地时区）。
// endOfDay 为 true 且只给日期时，取当天 23:59:59.999999999。
func parseHistoryTime(s string, endOfDay bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	layouts := []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			if endOfDay && layout == "2006-01-02" {
				t = t.Add(24*time.Hour - time.Nanosecond)
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("支持 RFC3339 或 YYYY-MM-DD，收到 %q", s)
}

// renderSessionHistory 把历史条目渲染成模型可读文本：时间正序、带角色与
// 结构化标注；单条截断并标注原长度，整体输出封顶。
func renderSessionHistory(h SessionHistory, ws Option, q historyQuery) string {
	title := strings.TrimSpace(h.Session.Title)
	if title == "" {
		title = h.Session.SessionID
	}
	tool := strings.TrimSpace(h.Session.Tool)
	if tool == "" {
		tool = "未知"
	}
	project := ws.ID
	if project == "" {
		project = h.Session.Workspace
	}
	head := fmt.Sprintf("会话「%s」 session_id=%s 工具=%s 项目=%s\n", title, h.Session.SessionID, tool, project)

	filtered := make([]SessionEntry, 0, len(h.Entries))
	for _, e := range h.Entries {
		if !historyEntryMatches(e, q) {
			continue
		}
		filtered = append(filtered, e)
	}
	timeFiltered := q.hasSince || q.hasUntil || q.hasBefore
	if len(filtered) == 0 {
		if timeFiltered {
			if len(h.Entries) > 0 && !hasEntryTime(h.Entries) {
				return head + "该会话的存储格式没有逐条时间戳，无法按时间范围筛选；请去掉 since/until/before 后重试。"
			}
			return head + "该会话在指定时间范围内没有可见条目。"
		}
		return head + "该会话没有可读取的可见消息。"
	}

	total := len(filtered)
	start := 0
	if q.limit > 0 && q.limit < total {
		start = total - q.limit
	}
	selected := filtered[start:]

	var b strings.Builder
	b.WriteString(head)
	if timeFiltered {
		fmt.Fprintf(&b, "时间范围筛选后 %d 条（时间正序）；本次返回第 %d–%d 条。\n", total, start+1, total)
	} else {
		fmt.Fprintf(&b, "共 %d 条可见条目（时间正序）；本次返回第 %d–%d 条。\n", total, start+1, total)
	}

	used := len([]rune(b.String()))
	budgetCut := false
	for i, e := range selected {
		line := renderHistoryEntry(start+i+1, e)
		lineLen := len([]rune(line))
		if used+lineLen > historyOutputRuneMax {
			remain := len(selected) - i
			fmt.Fprintf(&b, "（输出已达长度上限，剩余 %d 条未展示；可用 before 继续读取更早条目。）\n", remain)
			budgetCut = true
			break
		}
		b.WriteString(line)
		used += lineLen
	}

	if start > 0 && !budgetCut {
		oldest := selected[0]
		if ts := entryTime(oldest); !ts.IsZero() {
			fmt.Fprintf(&b, "更早还有 %d 条，可用 before=%q 继续读取。\n", start, ts.Format(time.RFC3339))
		} else {
			fmt.Fprintf(&b, "更早还有 %d 条；该会话没有逐条时间戳，可增大 limit 读取。\n", start)
		}
	}
	return b.String()
}

// historyEntryMatches 按 before（排他）/ since / until 过滤。无时间戳的
// 条目只在不做时间过滤时保留——无法判断归属时宁可明说，不做模糊猜测。
func historyEntryMatches(e SessionEntry, q historyQuery) bool {
	if !q.hasBefore && !q.hasSince && !q.hasUntil {
		return true
	}
	ts := entryTime(e)
	if ts.IsZero() {
		return false
	}
	if q.hasBefore && !ts.Before(q.before) {
		return false
	}
	if q.hasSince && ts.Before(q.since) {
		return false
	}
	if q.hasUntil && ts.After(q.until) {
		return false
	}
	return true
}

// hasEntryTime 判断是否存在可用的逐条时间戳（区分「时间范围外」与
// 「存储格式根本没有时间」两种空结果）。
func hasEntryTime(entries []SessionEntry) bool {
	for _, e := range entries {
		if e.Ts > 0 {
			return true
		}
	}
	return false
}

func entryTime(e SessionEntry) time.Time {
	if e.Ts <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(e.Ts)
}

// renderHistoryEntry 渲染单条；超长正文截断并标注原始长度。
func renderHistoryEntry(n int, e SessionEntry) string {
	label := historyRoleLabel(e)
	text, cut, orig := truncateRunes(e.Text, historyEntryRuneMax)
	var b strings.Builder
	fmt.Fprintf(&b, "[%d] ", n)
	if ts := entryTime(e); !ts.IsZero() {
		b.WriteString(ts.Local().Format("2006-01-02 15:04:05"))
		b.WriteString(" ")
	}
	b.WriteString(label)
	b.WriteString(": ")
	b.WriteString(text)
	if cut {
		fmt.Fprintf(&b, " …[截断，原 %d 字]", orig)
	}
	b.WriteString("\n")
	return b.String()
}

func historyRoleLabel(e SessionEntry) string {
	switch e.Kind {
	case EntryKindThinking:
		return "助手(思考)"
	case EntryKindToolUse:
		if e.Name != "" {
			return "助手(工具调用 " + e.Name + ")"
		}
		return "助手(工具调用)"
	case EntryKindToolResult:
		if e.Name != "" {
			return "工具结果(" + e.Name + ")"
		}
		return "工具结果"
	}
	switch e.Role {
	case "user":
		return "用户"
	case "assistant":
		return "助手"
	case "tool":
		return "工具"
	}
	if e.Role == "" {
		return "未知"
	}
	return e.Role
}

func truncateRunes(s string, limit int) (string, bool, int) {
	r := []rune(s)
	if len(r) <= limit {
		return s, false, len(r)
	}
	return string(r[:limit]), true, len(r)
}

// renderProjectSessions 渲染某个项目的磁盘会话列表（新→旧）。session_id
// 可直接用于 read_session / open_session。
func (a *API) renderProjectSessions(ws Option) string {
	sessions := a.b.WorkspaceSessions(ws.ID, historyListCap)
	name := workspaceDisplay(ws)
	if len(sessions) == 0 {
		return fmt.Sprintf("项目 %s（%s）没有可读取的磁盘会话。", name, ws.ID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "项目 %s（%s）的磁盘会话（新→旧，最多 %d 条；session_id 可用于 read_session / open_session）：\n", name, ws.ID, historyListCap)
	for _, s := range sessions {
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = s.SessionID
		}
		line := fmt.Sprintf("- 「%s」 session_id=%s 工具=%s", title, s.SessionID, s.Tool)
		if s.LastTs > 0 {
			line += " 最后活跃=" + time.Unix(0, s.LastTs).Local().Format("2006-01-02 15:04")
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}
