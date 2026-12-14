package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yangk/kshell/internal/appearance"
	"github.com/yangk/kshell/internal/executil"
)

const (
	opencodeID = "opencode"
	// opencodeQueryTimeout：opencode 是 Node CLI，冷启动约 1s，留足余量但不拖垮扫描。
	opencodeQueryTimeout = 20 * time.Second
	// opencodeSessionsSQL 只取根会话：parent_id 非空的是子代理记录，没法用 --session 恢复。
	//
	// 必须写成**单行**：Windows 上 opencode 是 npm 的 .cmd 包装脚本，命令行最终由 cmd.exe
	// 重新解析一次，参数里夹带换行会被截断（实测多行 SQL 报 `no such column: id`，
	// opencode 的会话因此一条都查不出来）——换行只影响可读性，绝不要为了排版拆行。
	//
	// messages/fallback 两列：opencode 的业务标题由后台 summarize 异步改写，退出快时库里
	// 还是 `New session - <时间>`；fallback 从 part 表取首条用户消息兜底（走
	// message(session_id,time_created) 与 part(message_id) 索引，本机 645MB 库实测约 1s）。
	// 老版本结构差异导致报错时降级 legacyOpencodeSessionsSQL。
	//
	// WHERE 末尾的空会话过滤：打开 TUI/ACP 即建行，没发消息就关会留下 `New session - <时间>`
	// 噪音记录（实测 146 条根会话里占 15 条）。仅排除「零消息且标题仍是懒默认值」的行——
	// 有消息的 New session（summarize 未跑完的真会话）与已改名的零消息会话都保留，避免误伤。
	// SQLite LIKE 对 ASCII 不分大小写，与 isNewSessionTitle 的小写前缀判定同口径；
	// WHERE 引用不到 SELECT 别名，messages 子查询需重复一份。
	opencodeSessionsSQL = `select id, directory as cwd, title, time_created as created, time_updated as updated, (select count(*) from message m where m.session_id=session.id) as messages, case when session.title like 'New session%' then (select json_extract(p.data,'$.text') from message m join part p on p.message_id=m.id where m.session_id=session.id and json_extract(m.data,'$.role')='user' and json_extract(p.data,'$.type')='text' order by m.time_created asc limit 1) else null end as fallback, (select substr(json_extract(p.data,'$.text'),1,400) from message m join part p on p.message_id=m.id where m.session_id=session.id and json_extract(m.data,'$.role')='user' and json_extract(p.data,'$.type')='text' and json_extract(p.data,'$.synthetic') is null order by m.time_created asc limit 1) as preview from session where parent_id is null and time_archived is null and (title not like 'New session%' or (select count(*) from message m where m.session_id=session.id) > 0) order by time_updated desc`

	// legacyOpencodeSessionsSQL 是新列加进来之前的枚举 SQL：结构降级用，列语义不得改动。
	legacyOpencodeSessionsSQL = `select id, directory as cwd, title, time_created as created, time_updated as updated from session where parent_id is null and time_archived is null order by time_updated desc`
)

// isNewSessionTitle 报告库里的标题是否为 opencode 的懒默认值（适合被首条用户消息替代）。
// 忽略大小写：SQL LIKE 对 ASCII 本就不分大小写，parse 判定必须一致。
func isNewSessionTitle(title string) bool {
	return strings.HasPrefix(strings.ToLower(title), "new session")
}

var errOpencodeNotFileBased = errors.New("opencode: 会话存放在 SQLite 库中，请走 EnumerateSessions")

// Opencode 实现 ACPProvider / LoginCmdProvider / AuthProber（编译期断言）。
var (
	_ ACPProvider      = Opencode{}
	_ LoginCmdProvider = Opencode{}
	_ AuthProber       = Opencode{}
)

// ACPAdapter 声明 opencode 的 ACP 入口：CLI 自带 acp 子命令（stdio ndjson）。
func (Opencode) ACPAdapter() ACPAdapter {
	return ACPAdapter{BinNames: []string{"opencode"}, NPMPackage: "opencode-ai", ExtraArgs: []string{"acp"}}
}

// LoginCmd 返回官方交互式登录命令；desktop 登录弹窗复用探测到的可执行入口。
func (Opencode) LoginCmd() []string { return []string{"opencode", "auth", "login"} }

// ProbeAuth 读取 opencode 的 auth.json：至少一个 provider 有非空凭据才算已登录。
// auth.json 只由 `opencode auth login` 写入；用户也可能把凭据直接配在
// ~/.config/opencode/opencode.json 的 provider.*.options.apiKey 里而不生成该文件，
// 所以文件缺失不能判为未登录——一律 AuthUnknown 保守放行，只有明确读到
// 空凭据（文件在、能解析、但没有有效值）才判 Out。
func (Opencode) ProbeAuth() AuthStatus {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return AuthUnknown
	}
	return probeOpencodeAuth(home)
}

// probeOpencodeAuth 抽出 home 参数便于表驱动测试。缺文件、读失败、JSON 损坏、
// 顶层 null 都是 Unknown（错误方向必须偏保守，不能错杀已登录用户）；
// 仅当文件存在且解析成功、却没有任何 provider 带非空凭据时才判 Out。
func probeOpencodeAuth(home string) AuthStatus {
	data, err := os.ReadFile(filepath.Join(opencodeDataDir(home), "auth.json"))
	if err != nil {
		return AuthUnknown
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return AuthUnknown
	}
	if top == nil {
		return AuthUnknown
	}
	for _, raw := range top {
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			continue
		}
		for key, val := range obj {
			// type 只是方式标记（api/oauth），不算凭据本身。
			if key == "type" {
				continue
			}
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				return AuthIn
			}
		}
	}
	return AuthOut
}

// Opencode 对应 opencode CLI。
// 会话发现不走文件：新版 opencode 已把 JSON 会话迁移到 ~/.local/share/opencode/opencode.db，
// 旧的文件目录里只剩 session_diff 垃圾，所以这里实现 SessionEnumerator，
// 由扫描器直接调 `opencode db <sql> --format json` 读库。
type Opencode struct{}

func (Opencode) ID() string          { return opencodeID }
func (Opencode) DisplayName() string { return "OpenCode" }

func (Opencode) DetectSpec(home string) DetectSpec {
	return DetectSpec{
		BinName:    opencodeID,
		ConfigDirs: []string{"~/.local/share/opencode"},
	}
}

// SessionRoots 返回 nil：没有可遍历的会话目录，交给 EnumerateSessions。
func (Opencode) SessionRoots(home string) []string { return nil }

func (Opencode) SessionFilePattern() string { return "" }

func (Opencode) ParseSession(path string, head []byte) (*Session, error) {
	return nil, errOpencodeNotFileBased
}

func (Opencode) NewSessionCmd(ws string, bin string) Launch {
	return Launch{Path: bin, Dir: ws}
}

// ResumeCmd 用 `opencode --session <id>` 恢复（本机 opencode 1.18 实测可用）。
func (Opencode) ResumeCmd(s Session, bin string) Launch {
	return Launch{Path: bin, Args: []string{"--session", s.ID}, Dir: s.Workspace}
}

// RemoteNewArgs / RemoteResumeArgs：OpenCode 无官方远程协议，ssh 远端执行 CLI。
func (Opencode) RemoteNewArgs(string) []string { return nil }
func (Opencode) RemoteResumeArgs(s Session) []string {
	return []string{"--session", s.ID}
}

// ThemeOverrides 指向生成的 tui.json，注入与 kshell 明暗一致的固定主题。
// 不用 system：system 会向终端 OSC 查色，应答经 xterm onData 回写后会被当成首条用户消息，
// 会话标题变成 "4;0;rgb:…" 一类残片（Gemini 同理关掉了 autoThemeSwitching）。
func (Opencode) ThemeOverrides(theme appearance.Theme, cacheDir string) ([]string, map[string]string) {
	if cacheDir == "" {
		return nil, nil
	}
	name := "opencode"
	if theme == appearance.ThemeLight {
		name = "catppuccin-latte"
	}
	path, err := writeThemeJSON(cacheDir, "opencode-"+string(theme)+".json", map[string]any{"theme": name})
	if err != nil {
		return nil, nil
	}
	return nil, map[string]string{"OPENCODE_TUI_CONFIG": path}
}

// OpencodeSessionsSQL 返回枚举根会话的单行 SQL（本地/远端共用，勿拆行）。
func OpencodeSessionsSQL() string { return opencodeSessionsSQL }

// OpencodeSessionsSQLs 返回按兼容顺序的枚举 SQL 列表（远端逐个降级尝试）。
func OpencodeSessionsSQLs() []string {
	return []string{opencodeSessionsSQL, legacyOpencodeSessionsSQL}
}

// ParseOpencodeSessionsJSON 解析 `opencode db … --format json` 的 stdout。
func ParseOpencodeSessionsJSON(raw []byte, dbPath string) ([]Session, error) {
	return parseOpencodeSessions(raw, dbPath)
}

// opencodeEnumCacheEntry 是 opencode 枚举结果的进程内缓存。库文件（含 WAL）没变
// 时直接复用，避免每次扫描都拉一个 node 去跑 5s 级 SQL；opencode 写入后
// mtime/size 变化会自动失效。
type opencodeEnumCacheEntry struct {
	bin         string
	fingerprint string
	cachedAt    time.Time
	sessions    []Session
}

// opencodeEnumCacheMaxAge 是缓存的最大存活时间：Windows 上被其他进程打开的
// WAL 目录项元数据可能滞后，仅靠 mtime/size 极端情况下会长期陈旧，到点必查一次。
const opencodeEnumCacheMaxAge = 60 * time.Second

var (
	opencodeEnumMu    sync.Mutex
	opencodeEnumCache opencodeEnumCacheEntry
)

// opencodeDBFingerprint 取 db + wal 的 mtime/size 指纹；db 不存在时 ok=false
// （测试/未安装场景不启用缓存，保证每次都走真实查询路径）。
func opencodeDBFingerprint(dbPath string) (string, bool) {
	st, err := os.Stat(dbPath)
	if err != nil || st.IsDir() {
		return "", false
	}
	fp := fmt.Sprintf("%s|%d|%d", dbPath, st.ModTime().UnixNano(), st.Size())
	if wi, err := os.Stat(dbPath + "-wal"); err == nil && !wi.IsDir() {
		fp += fmt.Sprintf("|%d|%d", wi.ModTime().UnixNano(), wi.Size())
	}
	return fp, true
}

// resetOpencodeEnumCache 清空缓存（测试用；生产无需调用）。
func resetOpencodeEnumCache() {
	opencodeEnumMu.Lock()
	opencodeEnumCache = opencodeEnumCacheEntry{}
	opencodeEnumMu.Unlock()
}

// EnumerateSessions 查询 opencode 的 SQLite 会话表。
// bin 为空（只检测到配置目录、CLI 不在 PATH）时静默跳过：这不算扫描失败。
func (Opencode) EnumerateSessions(home, bin string) ([]Session, error) {
	if strings.TrimSpace(bin) == "" {
		return nil, nil
	}
	dbPath := opencodeDBPath(home)
	fp, cacheable := opencodeDBFingerprint(dbPath)
	if cacheable {
		opencodeEnumMu.Lock()
		if e := opencodeEnumCache; e.fingerprint == fp && e.bin == bin &&
			time.Since(e.cachedAt) < opencodeEnumCacheMaxAge {
			out := append([]Session(nil), e.sessions...)
			opencodeEnumMu.Unlock()
			return out, nil
		}
		opencodeEnumMu.Unlock()
	}
	raw, err := runOpencodeQuery(bin, opencodeSessionsSQL)
	if err != nil {
		// 超时说明库大概率本就查询不过来，再跑 legacy SQL 只会让 node 多活
		// 一轮；直接上抛，交给扫描按失败处理。
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		// 新列在老版本 db 上可能报结构错误：降级到 legacy SQL 保住枚举能力。
		raw, err = runOpencodeQuery(bin, legacyOpencodeSessionsSQL)
		if err != nil {
			return nil, err
		}
	}
	sessions, err := parseOpencodeSessions(raw, dbPath)
	if err != nil {
		return nil, err
	}
	if cacheable {
		opencodeEnumMu.Lock()
		opencodeEnumCache = opencodeEnumCacheEntry{
			bin:         bin,
			fingerprint: fp,
			cachedAt:    time.Now(),
			sessions:    append([]Session(nil), sessions...),
		}
		opencodeEnumMu.Unlock()
	}
	return sessions, nil
}

// runOpencodeQuery 执行查询并返回 stdout（抽成变量便于测试注入）。
var runOpencodeQuery = func(bin, query string) ([]byte, error) {
	// 统一树杀入口：opencode 是 npm .cmd → cmd.exe → node，超时必须连 node
	// 一起清掉；exec.CommandContext 只杀 cmd.exe 会留下孤儿 node。
	out, stderr, err := executil.RunCLI(bin, []string{"db", query, "--format", "json"}, opencodeQueryTimeout)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("opencode db 查询超时（%s）: %w", opencodeQueryTimeout, err)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail := strings.TrimSpace(string(stderr))
			if idx := strings.IndexByte(detail, '\n'); idx >= 0 {
				detail = detail[:idx]
			}
			return nil, fmt.Errorf("opencode db 退出码 %d: %s", exitErr.ExitCode(), detail)
		}
		return nil, err
	}
	return out, nil
}

// opencodeRow 对应 `--format json` 的一行，键名即 SQL 列名（时间字段是毫秒 epoch）。
// Messages/Fallback/Preview 由新 SQL 产出；老版本（或 legacy 降级路径）不给键，保持零值。
type opencodeRow struct {
	ID       string `json:"id"`
	CWD      string `json:"cwd"`
	Title    string `json:"title"`
	Created  int64  `json:"created"`
	Updated  int64  `json:"updated"`
	Messages int    `json:"messages"`
	Fallback string `json:"fallback"`
	Preview  string `json:"preview"`
}

func parseOpencodeSessions(raw []byte, dbPath string) ([]Session, error) {
	var rows []opencodeRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("解析 opencode 会话 JSON 失败: %w", err)
	}

	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		// 没有工作区的会话无处可去（无法恢复、也无法归入某个项目），直接跳过。
		if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.CWD) == "" {
			continue
		}
		createdAt := time.UnixMilli(r.Created)
		updatedAt := time.UnixMilli(r.Updated)
		if r.Updated == 0 {
			updatedAt = createdAt
		}
		title := oneLine(cleanTitle(r.Title), 80) // 丢弃 OSC 查色残片等不适合展示的标题
		// 标题兜底：库里还是懒默认值时用首条用户消息替代（与 Cursor 首条提问取名同一模式）。
		if s := strings.TrimSpace(r.Fallback); s != "" && isNewSessionTitle(r.Title) {
			if t := ClipPromptTitle(s); t != "" {
				title = t
			}
		}
		out = append(out, Session{
			ID:        r.ID,
			ToolID:    opencodeID,
			Workspace: canonicalCWD(r.CWD),
			Title:     title,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Messages:  r.Messages,
			Preview:   oneLine(strings.TrimSpace(r.Preview), 160),
			Path:      dbPath,
		})
	}
	return out, nil
}

// canonicalCWD 把 opencode 库里的目录归一到平台写法。
// opencode 在 Windows 上存的是 `D:/data/ws`（前斜杠），而其它工具的会话里是 `D:\data\ws`：
// 同一目录出现两种写法时，工作区聚合键相同但 Path 不同，
// 按原样比较的界面（会话列表）就会漏掉 opencode 的会话。
func canonicalCWD(cwd string) string {
	return filepath.Clean(strings.TrimSpace(cwd))
}

// opencodeDataDir 是 opencode 的数据目录（会话库与 auth.json 同放此处）。
func opencodeDataDir(home string) string {
	return filepath.Join(home, ".local", "share", "opencode")
}

func opencodeDBPath(home string) string {
	return filepath.Join(opencodeDataDir(home), "opencode.db")
}

func (Opencode) InstallRecipe() InstallRecipe {
	r := npmInstall("opencode-ai")
	r.PurgeDirs = []string{"~/.config/opencode", "~/.local/share/opencode"}
	return r
}

// opencodeTranscriptSQLFmt 是抽取单个会话全文对话的 SQL 模板。%s 处填单引号双写
// 转义后的会话 ID。只取 user/assistant 的 text part，合成消息（$.synthetic：
// 上下文注入、步骤播报等）一律排除，避免非用户内容混进对话。排序只用 message
// 的 time_created + part 的 id（同会话内 part 按写入序递增），避免多押一张列存在性的牌。
// 单行硬约束同枚举 SQL。
const opencodeTranscriptSQLFmt = `select json_extract(m.data, '$.role') as role, json_extract(p.data, '$.text') as text from message m join part p on p.message_id = m.id where m.session_id = '%s' and json_extract(p.data, '$.type') = 'text' and json_extract(m.data, '$.role') in ('user', 'assistant') and json_extract(p.data, '$.synthetic') is null order by m.time_created asc, p.id asc`

// opencodeDetectBin 抽出 bin 解析便于测试注入（探不到 CLI 时返回空串 → 预览不可用）。
// 有意不走枚举传入的 bin：全文预览宁可保守——探测不到与默认口径差一层的 CLI
// 就不给预览，也不拿「可能不是这份库」的入口去查。
var opencodeDetectBin = func(home string) string {
	return Detect(Opencode{}.DetectSpec(home), home).BinPath
}

// errOpencodeTranscriptUnavailable 是全文预览的统一不可用哨兵：远端会话、库口径
// 不符、CLI 缺失、查询/解析失败、零行（会话 ID 不在本地库=远端或已清库）。
// 调用方以此回退占位文案；这条「宁可没有」的口径是为了绝不把别的会话查回来张冠李戴。
var errOpencodeTranscriptUnavailable = errors.New("opencode: 对话全文预览不可用")

// opencodeTranscriptTurns 从 opencode.db 抽取该会话的 user/assistant 轮次（时间正序），
// 所有失败路径都 errors.Is errOpencodeTranscriptUnavailable。
func opencodeTranscriptTurns(s Session) ([]previewTurn, error) {
	if strings.HasPrefix(s.Workspace, "ssh:") {
		return nil, errOpencodeTranscriptUnavailable
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || s.Path != opencodeDBPath(home) {
		return nil, errOpencodeTranscriptUnavailable
	}
	bin := opencodeDetectBin(home)
	if bin == "" {
		return nil, errOpencodeTranscriptUnavailable
	}
	sql := fmt.Sprintf(opencodeTranscriptSQLFmt, strings.ReplaceAll(s.ID, "'", "''"))
	raw, err := runOpencodeQuery(bin, sql)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errOpencodeTranscriptUnavailable, err)
	}
	var rows []opencodeTranscriptRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("%w: 解析对话 JSON 失败: %v", errOpencodeTranscriptUnavailable, err)
	}
	turns := make([]previewTurn, 0, len(rows))
	for _, r := range rows {
		text := strings.TrimSpace(r.Text)
		if (r.Role != "user" && r.Role != "assistant") || text == "" {
			continue
		}
		turns = append(turns, previewTurn{Role: r.Role, Text: text})
	}
	if len(turns) == 0 {
		return nil, errOpencodeTranscriptUnavailable
	}
	return turns, nil
}

// opencodeTranscriptRow 对应 `--format json` 的一行。
type opencodeTranscriptRow struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
