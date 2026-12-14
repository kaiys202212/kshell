package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/providers"
)

// attachCreatedGrace 打开新建聊天后，仍可能绑上稍早落盘的新会话（agent 写盘略早于 Open）。
const attachCreatedGrace = 2 * time.Minute

var (
	errNoBackend = errors.New("err.chat.not_ready")
	errNotFound  = errors.New("err.chat.gone")
	// errQueueGone 表示待撤销的条目已不在队列（已投递/已被撤回）。
	errQueueGone = errors.New("err.chat.queue_gone")
)

// maxHistory 限制每会话保留的时间线事件数，防止长会话内存无限增长。
const maxHistory = 500

// Logf 是宿主注入的日志钩子（desktop 侧重定向到 ~/.kshell/logs/desktop.log）。
// 用于诊断「状态卡 running」问题：turn 起止、在途工具登记/摘除、静默回退
// 定时排布与放弃原因。nil（默认，含测试）时静默。
var Logf func(format string, args ...any)

func logf(format string, args ...any) {
	if Logf != nil {
		Logf(format, args...)
	}
}

// stderrTailLimit 限制异常停止时附加的 stderr 尾部字节数：足以容纳限流等
// 错误文本，又不至于把长调试日志整段灌进时间线。
const stderrTailLimit = 4096

type session struct {
	id        string
	key       string
	m         *Manager // 反向引用：静默回退定时器回调需要
	info      Info
	conn      Conn
	sessionID string
	handler   *sessionHandler

	ctx    context.Context
	cancel context.CancelFunc

	seq     int64
	history []Update
	tools   map[string]*ToolCall
	// turnText 累计当前回合 assistant 正文（起轮清零）：done 摘要取它，
	// 不随 maxHistory 窗口驱逐截断（长回合把回合开头挤出窗口曾致摘要缺头）。
	turnText []string

	autoSeq  int    // 合成 messageId 的轮次计数（分片缺 messageId 时用）
	lastType string // 上一事件类型；用于判断连续同类分片

	pending       map[string]chan permissionResult
	pendingElicit map[string]chan elicitationResult
	exited        bool

	openedAt       time.Time
	knownIDs       map[string]bool // 打开时扫描结果里已有的磁盘会话，禁止绑到本新建聊天
	promptTitleSet bool

	queue    []queuedMsg // 忙时排队的用户消息（按 blocks 整体投递），turn_done 后按序送出
	queueSeq int         // 非 Hub 队列条目的会话内自增 ID（qN），撤销时定位

	modelState  *acp.SessionModelState   // agent 以 v1 models 形态报告的可用模型
	modelConfig *acp.SessionConfigOption // agent 以 configOptions(id=model) 形态报告的模型选项
	// configOptions 是 agent 报告的全部配置项（model / mode 等）全量快照，
	// 支撑通用选择器；modelConfig 是其中 id=model 的派生视图。
	configOptions []acp.SessionConfigOption
	commands      []Command // 最近一次 available_commands_update 的技能列表

	// 状态活动跟随：提前返回 prompt 的 agent（codebuddy 等）随后仍推工具/思考
	// 流水，Info.Status 必须跟随实际活动，否则 ListChats/chat:meta 携带的 ready
	// 会在前端镜像同步时冲掉已拉回的 running（任务在跑却显示「空闲」）。
	promptInFlight bool                 // 是否有在途 session/prompt（投递忙闲唯一依据）
	inFlightTools  map[string]bool      // 未到终态的工具调用（子任务长静默期的运行信号）
	inFlightSince  map[string]time.Time // 各在途工具首次登记时刻（最大存活期判定）
	lastActivity   time.Time            // 最近一次活动类更新时刻
	// statusSeq 是 Info.Status 的单调版本号：随 chat:status 下发，前端按号
	// 丢弃乱序到达的旧状态（收尾线程与并发的活动更新会在锁外乱序发出）。
	statusSeq int64
	// turnOpen 记录历史尾部是否存在未收尾的旧轮内容：会话重建后重放的历史
	// 分片与崩溃继承的半轮正文都不带 turn_done，若不补回合边界，desktop 的
	// done 摘要会把旧轮正文拼进本轮。正常 turn 收尾时清零；下次投递前按位补哨兵。
	turnOpen  bool
	idleTimer *time.Timer // 静默回退定时器（持锁操作）
	// promptEpoch 标识当前在途 prompt 轮次：看门狗/取消超时收口时递增，让随后
	// 迟到的真实响应失效（不得重复追加 turn_done 或把状态拉回 running）。
	promptEpoch int64
	turnTimer   *time.Timer // turn 看门狗（prompt 无回包的硬超时）
	cancelTimer *time.Timer // 取消闭环超时（agent 收 cancel 通知后仍不回包）

	// 自动续跑：turnSeq 标识轮次，token 让过期定时器失效，count 限制每轮次数。
	turnSeq         int64
	autoResumeCount int
	autoResumeToken int64
	autoResumeTimer *time.Timer

	// 空回合判定：记录本轮起点与是否出现过真实活动（assistant/thought/tool/plan）。
	// 成功结束却零活动时先等 emptyTurnGrace，给迟到输出留窗口；仍为空才补 error
	// 并打 stale（agent 静默时时间线不能毫无痕迹，2026-11-21 真机事故）。
	turnStart       time.Time
	turnHadActivity bool
	emptyTurnTimer  *time.Timer
	// idleSkipLogged 让「idle 定时不排」诊断日志每轮只记首条：此前每个流式分片
	// 都打一条，25MB 日志里 99.5% 是它，真正有用的轮次日志全被淹没。
	idleSkipLogged bool
}

type permissionResult struct {
	outcome string
	option  string
}

// queuedMsg 是忙时排队的用户消息：blocks 为投递内容，hubMsgID 为关联的
// AgentHub 消息 ID（供撤回定位与投递回调；普通 Prompt 为空串）。
// attachments 是入队前预计算的附件元数据（含落盘 Path），时间线与队列快照共用。
type queuedMsg struct {
	id          string // Hub 条目复用 hubMsgID，其余为 qN
	blocks      []acp.ContentBlock
	hubMsgID    string
	viaHub      bool // 调用方显式标记 AgentHub 代发（与 hubMsgID 解耦），时间线据此打标
	attachments []AttachmentMeta
	auto        bool  // 自动续跑生成的「继续」消息：不计入用户新输入、不重置续跑上限
	autoToken   int64 // 自动续跑的调度 token：投递前再校验，防止用户轮次已在间隙完成
	autoTurn    int64 // 调度时的 turnSeq：同上
}

// enqueueLocked 把条目追加到队尾并补齐稳定 ID（调用方持锁）。
// 带 hubMsgID 的条目统一以 hubMsgID 作条目标识（撤回按 hub ID 定位，
// 竞态回退等未预置 id 的路径也不例外）；普通 Prompt 分配 qN。
func (s *session) enqueueLocked(q queuedMsg) queuedMsg {
	if q.id == "" {
		if q.hubMsgID != "" {
			q.id = q.hubMsgID
		} else {
			s.queueSeq++
			q.id = "q" + strconv.Itoa(s.queueSeq)
		}
	}
	s.queue = append(s.queue, q)
	return q
}

// queueItemsLocked 生成队列全量快照（调用方持锁）；空队列返回空切片而非 nil。
func (s *session) queueItemsLocked() []QueueItem {
	out := make([]QueueItem, 0, len(s.queue))
	for _, q := range s.queue {
		out = append(out, QueueItem{
			ID:          q.id,
			HubMsgID:    q.hubMsgID,
			Text:        flattenBlocks(q.blocks),
			Attachments: q.attachments,
		})
	}
	return out
}

type sessionHandler struct {
	m  *Manager
	id string
}

type Manager struct {
	backend         Backend
	onUpdate        func(id string, u Update)
	onPermission    func(id string, r PermissionRequest)
	onExit          func(id string, code int, errMsg string)
	onInfo          func(Info)                            // 锁外；首条用户消息改写标题时
	onStatus        func(id, status string, seq int64)    // 锁外；状态真变化时（seq 用于前端丢弃乱序旧值）
	onCommands      func(id string, cmds []Command)       // 锁外；技能列表推送
	onModels        func(id string)                       // 锁外；握手完成后模型视图推送
	onConfig        func(id string)                       // 锁外；配置项变化推送
	onElicitation   func(id string, r ElicitationRequest) // 锁外；表单请求推送
	settingsMetaFor func(chatID string) string            // 锁外；_meta 载荷工厂（claude settings 注入）
	autoAllow       func() bool                           // bypass：自动选 allow 类 option，不弹窗
	mcpFor          func(chatID string) []acp.McpServerStdio
	// Hub 状态回调（锁外执行）：onHubQueued 在投递竞态兜底改入队时触发，
	// onHubDelivered 在带 hubMsgID 的条目真正发起 conn.Prompt 前触发。
	onHubQueued    func(hubMsgID string)
	onHubDelivered func(hubMsgID string)
	// onQueue 在队列变化时推送全量快照（锁外执行），供前端展示/撤销。
	onQueue func(id string, items []QueueItem)

	// 自动续跑配置（SetAutoResume）：默认关闭，desktop 装配时开启。
	autoResume      bool
	autoResumeDelay time.Duration
	autoResumeText  func() string

	// onUpdateTap / onPermissionTap / onExitTap 是旁路多播监听（agentapi Feed
	// 转发用）：在对应单回调之前触发，不影响既有链路。经 mu 读写。
	onUpdateTap     func(id string, u Update)
	onPermissionTap func(id string, r PermissionRequest)
	onExitTap       func(id string, code int, errMsg string)

	// attachmentsRoot 是附件落盘缓存的根目录（desktop 装配时注入；空串=不落盘，
	// 仅保留元数据）。装配发生在任何会话打开之前，读取不持锁（见 PromptBlocksHub）。
	attachmentsRoot string

	// bootID 是本 Manager 实例的唯一标识，参与会话 ID 生成。纯递增序列
	// c1/c2/... 在进程重启后归零，落盘的 chatId（需求绑定、hub 归因）会撞上
	// 新一轮同名 ID，造成假绑定。组成：纳秒时间戳 + PID + 包级实例计数，
	// 后两者兜底同刻度多实例（Windows 计时器精度粗）与多进程并发。
	bootID  string
	mu      sync.Mutex
	byKey   map[string]*session
	byID    map[string]*session
	order   []*session
	nextSeq int
}

func NewManager(b Backend,
	onUpdate func(id string, u Update),
	onPermission func(id string, r PermissionRequest),
	onExit func(id string, code int, errMsg string)) *Manager {
	m := &Manager{
		backend: b, byKey: make(map[string]*session), byID: make(map[string]*session),
		bootID: fmt.Sprintf("%s%x_%x", strconv.FormatInt(time.Now().UnixNano(), 36), os.Getpid(), managerSeq.Add(1)),
	}
	// 包装基础回调：旁路 tap（SetOnUpdateTap 等，agentapi Feed 转发用）在原
	// 单回调之前执行。包装后字段恒非空，既有「判 nil 再调」的调用点行为不变
	//（tap 与基础回调都为空时闭包是空操作）。
	m.onUpdate = func(id string, u Update) {
		if fn := m.takeUpdateTap(); fn != nil {
			fn(id, u)
		}
		if onUpdate != nil {
			onUpdate(id, u)
		}
	}
	m.onPermission = func(id string, r PermissionRequest) {
		if fn := m.takePermissionTap(); fn != nil {
			fn(id, r)
		}
		if onPermission != nil {
			onPermission(id, r)
		}
	}
	m.onExit = func(id string, code int, errMsg string) {
		if fn := m.takeExitTap(); fn != nil {
			fn(id, code, errMsg)
		}
		if onExit != nil {
			onExit(id, code, errMsg)
		}
	}
	return m
}

// —— 旁路 tap：在既有单回调链之外提供多播观察点（装配后注册）——

func (m *Manager) takeUpdateTap() func(id string, u Update) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onUpdateTap
}

func (m *Manager) takePermissionTap() func(id string, r PermissionRequest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onPermissionTap
}

func (m *Manager) takeExitTap() func(id string, code int, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onExitTap
}

// SetOnUpdateTap 注册更新旁路监听：每帧 update 在既有 onUpdate 之外触发一次
// （agentapi Feed 转发用，nil 取消）。
func (m *Manager) SetOnUpdateTap(fn func(id string, u Update)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdateTap = fn
}

// SetOnPermissionTap 注册权限请求旁路监听（同上）。
func (m *Manager) SetOnPermissionTap(fn func(id string, r PermissionRequest)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onPermissionTap = fn
}

// SetOnExitTap 注册进程退出旁路监听（同上）。
func (m *Manager) SetOnExitTap(fn func(id string, code int, errMsg string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onExitTap = fn
}

// SetAutoResume 配置瞬时失败自动续跑。默认关闭；text 为 nil 时用英文兜底。
// delay<=0 时立即调度（测试用；生产传 2s）。
func (m *Manager) SetAutoResume(enabled bool, delay time.Duration, text func() string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.autoResume = enabled
	m.autoResumeDelay = delay
	m.autoResumeText = text
}

// managerSeq 是包级 Manager 实例计数，混入 bootID 防同一计时器刻度内
// 创建的多个实例拿到相同 bootID（Windows 纳秒计时器实际精度粗）。
var managerSeq atomic.Int64

// SetAutoAllowPermission 设置权限自动放行回调（nil=不自动放行）。
func (m *Manager) SetAutoAllowPermission(fn func() bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.autoAllow = fn
}

// SetAttachmentsRoot 设置附件落盘缓存根目录。空串=不落盘（仅元数据，旧兼容
// 形态）；desktop 装配时注入实际目录，测试注入 t.TempDir()。照 SetOnInfo 的
// 锁模式赋值；目录应在会话打开前设置，之后不承诺并发可见性。
func (m *Manager) SetAttachmentsRoot(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.attachmentsRoot = dir
}

// SetOnInfo 注册标题变化回调（锁外执行）。
func (m *Manager) SetOnInfo(fn func(Info)) {
	m.mu.Lock()
	m.onInfo = fn
	m.mu.Unlock()
}

// SetOnStatus 注册状态变化回调（锁外执行）：running/ready 切换经此轻量通道
// 推给前端，不触发 title/扫描等 onInfo 副作用。前端据此在丢失 turn_done
// 事件时也能把状态回落，避免永久「运行中」。
func (m *Manager) SetOnStatus(fn func(id, status string, seq int64)) {
	m.mu.Lock()
	m.onStatus = fn
	m.mu.Unlock()
}

// SetOnCommands 注册技能列表推送回调（锁外执行）。
func (m *Manager) SetOnCommands(fn func(id string, cmds []Command)) {
	m.mu.Lock()
	m.onCommands = fn
	m.mu.Unlock()
}

// SetOnModels 注册模型视图推送回调（锁外执行）。Open 完成 new/load 并
// 赋值 modelState/modelConfig 后触发一次；agent 未报告模型时不触发。
func (m *Manager) SetOnModels(fn func(id string)) {
	m.mu.Lock()
	m.onModels = fn
	m.mu.Unlock()
}

// SetOnConfig 注册配置项变化回调（锁外执行）：config_option_update 推送或
// SetConfigOption 成功后触发，desktop 层据此 emit chat:config。
func (m *Manager) SetOnConfig(fn func(id string)) {
	m.mu.Lock()
	m.onConfig = fn
	m.mu.Unlock()
}

// SetOnElicitation 注册 elicitation 表单请求回调（锁外执行）。
func (m *Manager) SetOnElicitation(fn func(id string, r ElicitationRequest)) {
	m.mu.Lock()
	m.onElicitation = fn
	m.mu.Unlock()
}

// SetOnHubCallbacks 注册 Hub 队列状态回调（锁外执行；任一可为 nil）。
// queued：deliverTurn 竞态兜底入队时触发（PromptBlocksHub 的忙分支由返回值表达，不触发）；
// delivered：带 hubMsgID 的条目真正发起 conn.Prompt 前触发。
func (m *Manager) SetOnHubCallbacks(queued, delivered func(hubMsgID string)) {
	m.mu.Lock()
	m.onHubQueued = queued
	m.onHubDelivered = delivered
	m.mu.Unlock()
}

// SetOnQueue 注册队列快照回调（锁外执行；nil 表示不推送）。
func (m *Manager) SetOnQueue(fn func(id string, items []QueueItem)) {
	m.mu.Lock()
	m.onQueue = fn
	m.mu.Unlock()
}

// SetMCPFactory 在 session/new 与 session/load 前把 MCP 服务器交给连接。
func (m *Manager) SetMCPFactory(fn func(chatID string) []acp.McpServerStdio) {
	m.mu.Lock()
	m.mcpFor = fn
	m.mu.Unlock()
}

// SetSettingsMetaFactory 注册 _meta 载荷工厂（备用通路）。生产路径走
// chat.Spec.ACPSettingsJSON 直通（launch 层单一来源）；本工厂供无 launch
// 层的调用方（如测试或未来 TUI 直连场景）注入，spec 载荷非空时被优先。
func (m *Manager) SetSettingsMetaFactory(fn func(chatID string) string) {
	m.mu.Lock()
	m.settingsMetaFor = fn
	m.mu.Unlock()
}

// applySettingsMeta 把 _meta 载荷交给连接：spec 直通载荷优先（单一来源，
// 来自 launch 层组装的 ACPSettingsJSON），为空时回退 factory。
func (m *Manager) applySettingsMeta(conn Conn, id, specPayload string) {
	payload := specPayload
	if payload == "" {
		m.mu.Lock()
		factory := m.settingsMetaFor
		m.mu.Unlock()
		if factory == nil {
			return
		}
		payload = factory(id)
	}
	if payload == "" {
		return
	}
	setter, ok := conn.(interface{ SetSettingsMeta(string) })
	if !ok {
		return
	}
	setter.SetSettingsMeta(payload)
}

func (m *Manager) applyMCP(conn Conn, id string) {
	m.mu.Lock()
	factory := m.mcpFor
	m.mu.Unlock()
	if factory == nil {
		return
	}
	setter, ok := conn.(interface{ SetMCP([]acp.McpServerStdio) })
	if !ok {
		return
	}
	setter.SetMCP(factory(id))
}

// notePromptTitle 用新建会话的第一条用户消息替换占位标题。调用方持锁。
func (s *session) notePromptTitle(text string) (Info, bool) {
	if s.promptTitleSet || s.info.Kind != KindNew {
		return Info{}, false
	}
	s.promptTitleSet = true
	s.info.Prompted = true
	if title := providers.ClipPromptTitle(text); title != "" {
		s.info.Title = title
	}
	return s.info, true
}

// setStatusLocked 更新会话状态并返回（是否变化, 状态版本号）；调用方持锁。
// 只在变化时递增版本并外推，高频活动分片不会造成状态事件刷屏。版本号随
// chat:status 下发，前端据此丢弃在锁外乱序发出的旧状态。
func (s *session) setStatusLocked(st string) (bool, int64) {
	if s.info.Status == st {
		return false, s.statusSeq
	}
	s.info.Status = st
	s.statusSeq++
	return true, s.statusSeq
}

// stopTurnWatchdogLocked 停掉 turn 看门狗（调用方持锁）。
func (s *session) stopTurnWatchdogLocked() {
	if s.turnTimer != nil {
		s.turnTimer.Stop()
		s.turnTimer = nil
	}
}

// stopCancelTimerLocked 停掉取消超时定时器（调用方持锁）。
func (s *session) stopCancelTimerLocked() {
	if s.cancelTimer != nil {
		s.cancelTimer.Stop()
		s.cancelTimer = nil
	}
}

// stopEmptyTurnTimerLocked 停掉空回合宽限定时器（调用方持锁）。新轮次/看门狗
// 收口/关闭都必须停：否则上一轮的定时器到点后会拿上一轮的 turnSeq 与当前
// 活动位误判。
func (s *session) stopEmptyTurnTimerLocked() {
	if s.emptyTurnTimer != nil {
		s.emptyTurnTimer.Stop()
		s.emptyTurnTimer = nil
	}
}

// clearStaleLocked 在有真实输出/新轮尝试时解除半死标记；顺带清掉空回合类
// 错误文案，避免自愈后前端退出横幅长期显示一条已经过时的「空回合」。调用方持锁。
func (s *session) clearStaleLocked() {
	if !s.info.Stale {
		return
	}
	s.info.Stale = false
	if s.info.Error == "err.chat.empty_turn" || s.info.Error == "err.chat.auto_resume_noop" {
		s.info.Error = ""
	}
}

// armTurnWatchdogLocked 为当前在途 prompt 排硬超时（调用方持锁）。
func (s *session) armTurnWatchdogLocked() {
	s.stopTurnWatchdogLocked()
	if !s.promptInFlight {
		return
	}
	sess := s
	epoch := s.promptEpoch
	s.turnTimer = time.AfterFunc(turnWatchdogTimeout, func() { sess.m.expireTurn(sess, epoch, "turn_timeout", true) })
}

// expireTurn 是看门狗/取消超时的统一收口入口：只有会话在册、未退出、仍在途且
// epoch 一致时才动作。rearmOnActivity 为真（看门狗）时，近期有活动则按剩余时长
// 重排，避免打断合法长任务；取消超时传 false——用户已要求取消，不应因活动续命。
// 收口时递增 epoch，随后到达的真实 prompt 响应被 deliverTurn 的守卫丢弃。
func (m *Manager) expireTurn(s *session, epoch int64, stopReason string, rearmOnActivity bool) {
	m.mu.Lock()
	if m.byID[s.id] != s || s.exited || !s.promptInFlight || s.promptEpoch != epoch {
		// 本回调已过期（新一轮已接手 / 已由其他路径收口）：绝不能动
		// turnTimer/cancelTimer 字段——它们可能指向新轮的定时器，停掉会让
		// 新一轮彻底失去出口。定时器已触发即自行结束，无需清理。
		// 诊断值必须在锁内取齐再打日志：解锁后读 m.byID/s 字段与并发写竞争。
		logf("chat: 看门狗放弃 id=%s 在册=%v 已退出=%v 状态=%s 在途=%v epoch=%d/%d",
			s.id, m.byID[s.id] == s, s.exited, s.info.Status, s.promptInFlight, s.promptEpoch, epoch)
		m.mu.Unlock()
		return
	}
	if rearmOnActivity {
		if since := time.Since(s.lastActivity); since < turnWatchdogTimeout {
			remain := turnWatchdogTimeout - since
			sess := s
			s.turnTimer = time.AfterFunc(remain, func() { m.expireTurn(sess, epoch, stopReason, true) })
			m.mu.Unlock()
			return
		}
	}
	logf("chat: turn 超时收口 id=%s stop=%s 静默=%v", s.id, stopReason, time.Since(s.lastActivity))
	if stopReason == "cancelled" {
		// 取消超时（用户已要求取消、agent 不回包）：与正常取消收尾同判——连接
		// 已进入一次性状态，静默标 stale 交给下一次发送重建。
		s.info.Stale = true
	}
	s.promptEpoch++ // 迟到响应失效
	s.promptInFlight = false
	s.stopTurnWatchdogLocked()
	s.stopCancelTimerLocked()
	s.stopEmptyTurnTimerLocked() // 上一轮已由看门狗收口，不得再判空回合
	s.idleSkipLogged = false
	closed := s.closeOrphanToolsLocked("failed")
	s.seq++
	u := Update{Seq: s.seq, Type: "turn_done", StopReason: stopReason}
	s.turnOpen = false // 本轮已由兜底收尾
	s.history = append(s.history, u)
	if len(s.history) > maxHistory {
		s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
	}
	statusChanged, statusSeq := s.setStatusLocked(StatusReady)
	var next queuedMsg
	hasNext := false
	if !s.exited && len(s.queue) > 0 {
		next = s.queue[0]
		s.queue = s.queue[1:]
		hasNext = true
	}
	items := s.queueItemsLocked()
	onStatus := m.onStatus
	onUpdate := m.onUpdate
	onQueue := m.onQueue
	m.mu.Unlock()

	if statusChanged && onStatus != nil {
		onStatus(s.id, StatusReady, statusSeq)
	}
	if onUpdate != nil {
		for _, cu := range closed {
			onUpdate(s.id, cu)
		}
		onUpdate(s.id, u)
	}
	if hasNext {
		if onQueue != nil {
			onQueue(s.id, items)
		}
		_ = m.deliverTurn(s.id, s, next, false)
	}
}

// stopIdleLocked 停掉静默回退定时器（调用方持锁）。
func (s *session) stopIdleLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

// scheduleIdleFallbackLocked 重排静默回退定时器（调用方持锁）。
// 在途 prompt 期间不排：由 turn 看门狗负责收口。有在途工具仍要排——
// idleFallback 到点后按工具存活期决定「重排等超龄」还是「按孤儿收口」。
func (s *session) scheduleIdleFallbackLocked() {
	s.stopIdleLocked()
	if s.promptInFlight {
		// 诊断：不排定时器的原因必须留痕，否则「在途信号永久悬挂 → 兜底失效」不可见。
		// 每轮只记首条：活动分片高频调用，逐条记录会淹没轮次日志（实测占 99.5%）。
		if !s.idleSkipLogged {
			s.idleSkipLogged = true
			logf("chat: idle 定时不排 id=%s promptInFlight=%v inFlightTools=%d %v",
				s.id, s.promptInFlight, len(s.inFlightTools), s.inFlightTools)
		}
		return
	}
	s.idleSkipLogged = false
	sess := s
	s.idleTimer = time.AfterFunc(activityIdleFallback, func() { sess.m.idleFallback(sess) })
}

// pruneExpiredToolsLocked 收口已超过最大存活期的在途工具：合成 failed 终态
// 并写回时间线，未超龄的保留。返回本次收口的更新、最早到期工具的剩余时长。
// 缺 inFlightSince 记录的工具按「刚登记」补齐，避免失配项永不超龄。
func (s *session) pruneExpiredToolsLocked(now time.Time) ([]Update, time.Duration, bool) {
	var out []Update
	ids := make([]string, 0, len(s.inFlightTools))
	for id := range s.inFlightTools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	remaining := time.Duration(0)
	hasRemaining := false
	for _, id := range ids {
		at, ok := s.inFlightSince[id]
		if !ok {
			at = now
			s.inFlightSince[id] = at
		}
		age := now.Sub(at)
		if age < orphanToolTimeout {
			if remain := orphanToolTimeout - age; !hasRemaining || remain < remaining {
				remaining = remain
				hasRemaining = true
			}
			continue
		}
		merged := mergeToolCall(s.tools[id], &ToolCall{ToolCallID: id, Status: "failed"})
		s.tools[id] = merged
		s.seq++
		u := Update{Seq: s.seq, Type: "tool", ToolCallID: merged.ToolCallID, Tool: merged}
		s.history = append(s.history, u)
		out = append(out, u)
		delete(s.inFlightTools, id)
		delete(s.inFlightSince, id)
	}
	if len(s.history) > maxHistory {
		s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
	}
	return out, remaining, hasRemaining
}

// idleFallback 静默回退：running 会话持续无活动时回 ready。在途工具有最大存活期：
// 未超龄的保留并重排定时器继续等（不放弃兜底），超龄的按 failed 合成终态收口；
// 仍有未超龄工具时保持 running。
func (m *Manager) idleFallback(s *session) {
	m.mu.Lock()
	if m.byID[s.id] != s || s.exited || s.info.Status != StatusRunning ||
		s.promptInFlight || time.Since(s.lastActivity) < activityIdleFallback {
		// 诊断：定时器到点却放弃回退，原因必须留痕（哪个守卫没过）
		logf("chat: 静默回退放弃 id=%s 在册=%v 已退出=%v 状态=%s promptInFlight=%v inFlightTools=%d 近期活动=%v",
			s.id, m.byID[s.id] == s, s.exited, s.info.Status, s.promptInFlight, len(s.inFlightTools), time.Since(s.lastActivity))
		m.mu.Unlock()
		return
	}
	closed, remaining, hasRemaining := s.pruneExpiredToolsLocked(time.Now())
	if hasRemaining {
		// 还有未超龄工具：按最早到期工具的剩余时长重排，届时再判定。
		// lastActivity 静默已由上面的守卫保证，无需再叠加 activityIdleFallback。
		d := remaining
		sess := s
		s.idleTimer = time.AfterFunc(d, func() { m.idleFallback(sess) })
		onUpdate := m.onUpdate
		m.mu.Unlock()
		if len(closed) > 0 && onUpdate != nil {
			for _, cu := range closed {
				onUpdate(s.id, cu)
			}
		}
		return
	}
	statusChanged, statusSeq := s.setStatusLocked(StatusReady)
	s.stopIdleLocked()
	onInfo := m.onInfo
	onStatus := m.onStatus
	onUpdate := m.onUpdate
	out := s.info
	m.mu.Unlock()
	logf("chat: 静默回退生效 id=%s 状态回 ready 收口工具=%d", s.id, len(closed))
	if statusChanged && onStatus != nil {
		onStatus(s.id, StatusReady, statusSeq)
	}
	if onInfo != nil {
		onInfo(out)
	}
	if onUpdate != nil {
		for _, cu := range closed {
			onUpdate(s.id, cu)
		}
	}
}

// handshakeTimeout 限制 initialize + session/new|load 的总耗时。
// 已知 codebuddy --acp 的 session/new 可能死锁（kshell 侧无解），不设超时会让
// Wails 绑定 goroutine 永久挂起、前端「打开会话」永远 pending。
// var 仅为测试可缩短；生产代码不得修改。
var handshakeTimeout = 30 * time.Second

// handshakeTimeoutSlow 是「合法慢」工具的握手超时上限。cursor 官方 ACP 的
// session/new 返回前要串行完成一串云端请求（auth 校验 → 模型列表/配置拉取），
// 并且会在 session/new 阶段初始化每个注入的 stdio MCP 子进程；实测无 MCP 时
// 14~20s，带 MCP 且服务端回包版本不被认可时可达 156~202s（2026-11-22 排查）。
// 这不是死锁，不该被默认超时误杀，故取 240s 留出余量。
// var 仅为测试可缩短；生产代码不得修改。
var handshakeTimeoutSlow = 240 * time.Second

// handshakeTimeoutFor 按工具选握手超时：已知「合法慢」的工具（cursor）用
// slow 上限，其余（含空/未知工具）用默认值。
func handshakeTimeoutFor(toolID string) time.Duration {
	if toolID == "cursor" {
		return handshakeTimeoutSlow
	}
	return handshakeTimeout
}

// turnWatchdogTimeout 是「session/prompt 在途」的硬超时：agent 长时间无任何
// 活动（字面意义上的无回包）时收口，保证 running 必有出口。有持续活动时
// 看门狗按剩余时间重排，不会打断合法长任务。var 仅为测试可缩短。
var turnWatchdogTimeout = 20 * time.Minute

// cancelTimeout 是取消闭环的等待上限：session/cancel 是通知语义，agent 可能
// 忽略或不回包；超时后本地按 cancelled 收口，避免取消后永远停在运行中。
var cancelTimeout = 20 * time.Second

// orphanToolTimeout 是在途工具的最大存活期：turn 已收尾、agent 却再也不推该
// 工具终态时，超过此期限按 failed 合成收口，防状态永久卡 running。
// 必须显著大于最长合法工具耗时，避免误杀真正在跑的子任务。
var orphanToolTimeout = 30 * time.Minute

// activityIdleFallback 是「活动拉回 running 后」的静默回退阈值：turn_done 后
// agent 仍推流水使状态保持 running，若持续无活动且无在途信号（在途 prompt /
// 在途工具），状态回 ready 并经 onInfo 推送。var 仅为测试可缩短。
var activityIdleFallback = 2 * time.Minute

// emptyTurnGrace 是「成功结束但本轮零活动」的宽限窗：真实输出可能晚于空结束
// 到达（实测 claude 空 done 先行、真实 400 晚 1.4s），窗口内有任何活动就不算
// 空回合。窗口过后仍为空才补 error 并标 stale。var 仅为测试可缩短。
var emptyTurnGrace = 6 * time.Second

// isTerminalToolStatus 报告工具调用是否已到终态（不再算在途）。
// ACP 规范取值 pending/in_progress/completed/failed；防御性把 error 也当终态。
func isTerminalToolStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "error"
}

// wrapHandshakeErr 把握手超时与 agent 进程死亡映射成前端可翻译的 wire key；
// 其他错误原样返回。
func wrapHandshakeErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("err.chat.handshake_timeout")
	}
	if isAgentDiedErr(err) {
		return errors.New("err.chat.agent_died")
	}
	return err
}

// isAgentDiedErr 判断握手错误是否源于 agent 进程死亡：连接层 failPending 把
// 退出码/EOF 以 -32603 上抛（message 为 "exit status N" 或 "EOF"），
// call 在已关闭连接上返回 err.acp.closed。业务性 -32603（如 agent 内部错误）
// 的 message 不带这些特征，不受影响。
func isAgentDiedErr(err error) bool {
	var rpcErr *acp.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32603 {
		if rpcErr.Message == "EOF" || strings.HasPrefix(rpcErr.Message, "exit status") {
			return true
		}
	}
	return strings.Contains(err.Error(), "err.acp.closed")
}

// authTimeout 限制 authenticate（浏览器登录）的等待时长：用户要在浏览器完成
// 官方登录流程，超时视为放弃，错误归一成 err.chat.auth_required。var 仅为测试
// 可缩短；生产代码不得修改。
var authTimeout = 5 * time.Minute

// errAuthRequired 是 agent 报告未登录且认证未完成的稳定错误 key：
// 前端据此翻译提示（登录页是否打开、如何重试由具体场景决定）。
var errAuthRequired = errors.New("err.chat.auth_required")

// isAuthRequired 判断 session/new|load 的错误是否为 ACP 规范的 authRequired。
func isAuthRequired(err error) bool {
	var rpcErr *acp.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == acp.ErrCodeAuthRequired
}

// pushAuthenticating 把会话置为等待登录态并经 onInfo 推送（锁外执行），
// 前端借此把页签渲染成忙态（不可关闭）。
func (m *Manager) pushAuthenticating(s *session) {
	m.mu.Lock()
	if s.info.Status != StatusExited {
		s.info.Status = StatusAuthenticating
	}
	onInfo := m.onInfo
	out := s.info
	m.mu.Unlock()
	if onInfo != nil {
		onInfo(out)
	}
}

// failAuthMeta 在已外发 authenticating 的会话握手失败时补发终态 meta。
// m.fail 有意静默摘除（其前提是「失败会话的 id 从未返回前端」），但
// authenticating 状态已经过 onInfo 外发、前端 upsert 会保留该行；不补终态
// 会留下无关闭按钮的幽灵 chip，用户每次重试还会多一枚。
func (m *Manager) failAuthMeta(s *session, errMsg string) {
	m.mu.Lock()
	if s.info.Status != StatusAuthenticating || m.byID[s.id] != s {
		m.mu.Unlock()
		return
	}
	s.info.Status = StatusExited
	s.info.Error = errMsg
	onInfo := m.onInfo
	out := s.info
	m.mu.Unlock()
	if onInfo != nil {
		onInfo(out)
	}
}

// startSession 执行 session/new|load；收到 authRequired（-32000）时置等待登录态、
// 调 authenticate 走浏览器登录，成功后用全新超时上下文重试一次——authenticate
// 可长达数分钟，原握手上下文早超时，重试绝不能复用。返回未包装的原始错误，
// 由调用方统一走 wrapHandshakeErr + m.fail 收尾。
func (m *Manager) startSession(conn Conn, init acp.InitializeResult, s *session, sessionID string) (acp.SessionStart, error) {
	do := func(ctx context.Context) (acp.SessionStart, error) {
		if sessionID != "" {
			return conn.LoadSession(ctx, sessionID, s.info.Workspace)
		}
		return conn.NewSession(ctx, s.info.Workspace)
	}
	hsTimeout := handshakeTimeoutFor(s.info.ToolID)
	hsCtx, hsCancel := context.WithTimeout(s.ctx, hsTimeout)
	defer hsCancel()
	start, err := do(hsCtx)
	if !isAuthRequired(err) {
		return start, err
	}
	m.pushAuthenticating(s)
	if len(init.AuthMethods) == 0 {
		// agent 报告需要登录却不提供任何登录方式：无从认证，直接给稳定 key。
		return acp.SessionStart{}, errAuthRequired
	}
	authCtx, authCancel := context.WithTimeout(s.ctx, authTimeout)
	defer authCancel()
	if err := conn.Authenticate(authCtx, init.AuthMethods[0].ID); err != nil {
		// 登录超时 / agent 再次报未登录：归一成稳定 key（前者若透传会被
		// 调用方误译成 handshake_timeout，语义完全不同）。
		if errors.Is(err, context.DeadlineExceeded) || isAuthRequired(err) {
			return acp.SessionStart{}, errAuthRequired
		}
		return acp.SessionStart{}, err
	}
	// 登录成功：重试原请求，换全新握手超时上下文。
	retryCtx, retryCancel := context.WithTimeout(s.ctx, hsTimeout)
	defer retryCancel()
	start, err = do(retryCtx)
	if err != nil {
		// 登录后仍报未登录：归一成稳定 key，不透传裸 RPCError 给前端。
		if isAuthRequired(err) {
			return acp.SessionStart{}, errAuthRequired
		}
		return acp.SessionStart{}, wrapHandshakeErr(err)
	}
	return start, nil
}

// Open 起进程并完成 initialize + session/new|load；sessionID 非空则 load。
func (m *Manager) Open(key string, info Info, spec Spec, sessionID string) (Info, error) {
	if m.backend == nil {
		return Info{}, errNoBackend
	}
	if key == "" {
		return Info{}, errors.New("err.chat.empty_key")
	}

	// 已退出的旧会话：先整体摘除再重建，避免 byID/order 泄漏。
	// 连接已死（进程没了但 watchExit 尚未标记 exited）同样按退出处理：
	// 否则调用方会拿到陈旧的 running 快照，界面永远停在运行中。
	// stale（最近一轮成功却零输出，或本轮以取消收尾、连接半死）同样必须重建：
	// 进程虽还活着、connAlive 为真，但继续复用只会把新消息喂给失效会话。由 Open 自己走
	// 摘除+继承路径（不让调用方先 Close），seq/history 才不会被重置——否则
	// 不重放分支的新事件从 Seq=1 起重计，会被前端「Seq<=last」门控全部丢弃。
	m.mu.Lock()
	old, ok := m.byKey[key]
	if ok && !old.exited && !old.info.Stale && (old.conn == nil || connAlive(old.conn)) {
		out := old.info
		m.mu.Unlock()
		return out, nil
	}
	if ok {
		// 先标记退出再摘除：下面的 Close 会唤醒 watchExit，若不先置位，
		// watchExit 会把「正在重建的旧会话」当成异常退出回调 onExit，
		// 前端按别名链头收到 chat:exit 会把重建后的同一行打成 exited。
		old.exited = true
	}
	m.mu.Unlock()
	if ok {
		m.remove(old)
		if old.cancel != nil {
			old.cancel()
		}
		if old.conn != nil {
			go old.conn.Close()
		}
	}

	m.mu.Lock()
	m.nextSeq++
	// ID 含 bootID：进程内单调递增，跨进程重启不重复（bootID 取创建时刻，
	// 纳秒级精度足以区分两次启动），防落盘 chatId 跨重启碰撞造成假绑定。
	s := &session{
		id:            fmt.Sprintf("c%s_%d", m.bootID, m.nextSeq),
		key:           key,
		m:             m,
		info:          info,
		pending:       make(map[string]chan permissionResult),
		pendingElicit: make(map[string]chan elicitationResult),
		tools:         make(map[string]*ToolCall),
		inFlightTools: make(map[string]bool),
		inFlightSince: make(map[string]time.Time),
		openedAt:      time.Now(),
		knownIDs:      map[string]bool{},
	}
	// 重建场景（同 key 的旧会话已退出被摘除）按「新会话是否重放历史」分流：
	//  - 不重放（sessionID 为空：KindNew 新起 / KindSession 降级按工作区新起）：
	//    agent 不会重推历史，前端时间线里的旧事件就是全部上下文，继承旧 history
	//    与 Seq 水位让新事件续在旧时间线之后（Seq 从 0 重启会被前端
	//    「Seq <= last 丢弃」门控吞掉，时间线冻结）。
	//  - 重放（session/load）：agent 会重推历史分片，继承旧时间线会导致整段
	//    重复——此时 fresh 起步，由重建方 emit chat:meta(Rebuilt) 通知前端重置
	//    Seq 门控并重拉 ChatHistory。
	if ok && sessionID == "" {
		s.seq = old.seq
		s.history = old.history
		s.autoSeq = old.autoSeq
		s.lastType = old.lastType
		s.turnOpen = old.turnOpen
	}
	// 状态版本号跨重建继承：前端按别名链头沿用旧水位，新会话若从 0 起算，
	// 前若干次状态推送会被当作旧值丢弃，chat:status 兜底失效。
	if ok {
		s.statusSeq = old.statusSeq
	}
	if sessionID != "" {
		// 重放路径：agent 将重推的历史分片不带 turn_done，视为存在未收尾旧轮。
		s.turnOpen = true
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.handler = &sessionHandler{m: m, id: s.id}
	s.info.ID = s.id
	s.info.Key = key
	s.info.Status = StatusStarting
	// 新会话不继承半死/重建标记：调用方若误把 m.Get() 快照传回来，也不会
	// 让新会话一开局被判 stale（每次发送都重建）或再次触发前端重置。
	s.info.Stale = false
	s.info.Rebuilt = false
	s.knownIDs = map[string]bool{}
	for _, sid := range info.KnownSessionIDs {
		if sid != "" {
			s.knownIDs[sid] = true
		}
	}
	s.info.KnownSessionIDs = nil
	m.byKey[key] = s
	m.byID[s.id] = s
	m.order = append(m.order, s)
	m.mu.Unlock()

	// 退出日志归属：acp 层进程退出按「聊天ID/工具ID」落盘，便于 desktop.log 归因。
	spec.Label = s.id + "/" + info.ToolID
	conn, err := m.backend.Start(spec, s.handler)
	if err != nil {
		m.fail(s.id, 0, err.Error())
		return Info{}, err
	}

	// conn/sessionID 在锁内发布，避免 watchExit 等 goroutine 读取到未同步的值。
	m.mu.Lock()
	if cur := m.byID[s.id]; cur != s {
		m.mu.Unlock()
		_ = conn.Close()
		return Info{}, errNotFound
	}
	s.conn = conn
	m.mu.Unlock()

	// 握手阶段包独立超时：Initialize 用下方 hsCtx，session/new|load 的超时在
	// startSession 内自管（登录重试需换全新上下文）。agent 挂死时 Open 能返回
	// 错误，Prompt 仍用长命 s.ctx（轮次可持续任意久）。合法慢的工具（cursor）按工具放宽。
	hsCtx, hsCancel := context.WithTimeout(s.ctx, handshakeTimeoutFor(info.ToolID))
	defer hsCancel()

	init, err := conn.Initialize(hsCtx)
	if err != nil {
		_ = conn.Close()
		err = wrapHandshakeErr(err)
		m.fail(s.id, 0, err.Error())
		return Info{}, err
	}
	// 协议版本不符时拒绝继续，避免按错误语义解读消息。
	if init.ProtocolVersion != 1 {
		msg := fmt.Sprintf("err.chat.unsupported_protocol|%d", init.ProtocolVersion)
		_ = conn.Close()
		m.fail(s.id, 0, msg)
		return Info{}, errors.New(msg)
	}
	m.applyMCP(conn, s.id)
	m.applySettingsMeta(conn, s.id, spec.ACPSettingsJSON)

	if sessionID != "" {
		// load 前先确认对方声明了该能力，否则会拿到无意义的 RPC 错误。
		if !init.AgentCapabilities.LoadSession {
			msg := "err.chat.no_session_load"
			_ = conn.Close()
			m.fail(s.id, 0, msg)
			return Info{}, errors.New(msg)
		}
	}
	start, err := m.startSession(conn, init, s, sessionID)
	if err != nil {
		_ = conn.Close()
		err = wrapHandshakeErr(err)
		m.failAuthMeta(s, err.Error())
		m.fail(s.id, 0, err.Error())
		return Info{}, err
	}
	if sessionID == "" {
		sessionID = start.SessionID
	}

	m.mu.Lock()
	// 配置/模型状态在锁内发布：session/load 重放可能在握手期就推来
	// config_option_update，handler 同样持锁写入这些字段，裸写会竞争。
	s.modelState = start.Models
	s.modelConfig = start.ModelConfig
	s.configOptions = start.ConfigOptions
	if s.modelConfig == nil {
		s.modelConfig = modelConfigFrom(s.configOptions)
	}
	s.sessionID = sessionID
	// Info.SessionID 统一表示「绑定的磁盘会话 ID」：恢复型聊天传入的就是磁盘 ID，保持不变；
	// 新建聊天协议层拿到的通常是 ACP 内部 ID（与磁盘会话 ID 不同体系），Info 留空等扫描回填。
	// Cursor / CodeBuddy 例外：session/new 返回的 ID 与磁盘会话文件同一体系
	//（~/.cursor/acp-sessions/<id>；~/.codebuddy/projects/<工作区>/<id>.jsonl，
	// 后者经 CLI 源码与本机 2.17x 实测），立刻写入才能让欢迎词/hub 快照带上
	// SessionID、关闭后快捷回复可精确 resume，并避免扫描期把会话抢绑给
	// 同工作区更早打开的无主聊天（2026-11-11 错绑事故根因）。
	if info.SessionID == "" && info.Kind == KindSession {
		s.info.SessionID = sessionID
	}
	if info.SessionID == "" && info.Kind == KindNew && sessionID != "" &&
		(info.ToolID == "cursor" || info.ToolID == "codebuddy") {
		s.info.SessionID = sessionID
	}
	s.info.Status = StatusReady
	// session/load 重放可能在握手期推来历史工具更新并登记进 inFlightTools；
	// 重放的执行态在本进程并不真实在跑，清空防 turn_done 因「在途非空」永久保持 running
	s.inFlightTools = make(map[string]bool)
	s.inFlightSince = make(map[string]time.Time)
	out := s.info
	// starting 期间入队的消息没有 turn_done 可等，必须在此主动投递首条，
	// 否则会静默永不投递（队列里已补过时间线，投递时不再补）。
	var next queuedMsg
	hasNext := false
	if len(s.queue) > 0 {
		next = s.queue[0]
		s.queue = s.queue[1:]
		hasNext = true
	}
	items := s.queueItemsLocked()
	onQueue := m.onQueue
	onModels := m.onModels
	// 模型/配置状态可能被 config_option_update 的 handler goroutine 并发改写，
	// 是否推送要在锁内定好，锁外只读快照布尔值。
	hasModels := s.modelState != nil || s.modelConfig != nil
	m.mu.Unlock()

	if onQueue != nil {
		onQueue(s.id, items)
	}

	// Open 完成后补偿推送一次模型视图：握手期前端拉 ListChatModels 可能拿空
	// （starting 状态下 modelState/modelConfig 尚未赋值），靠此回调让 desktop
	// 层 emit chat:models。
	if onModels != nil && hasModels {
		onModels(s.id)
	}

	go m.watchExit(s)
	if hasNext {
		_ = m.deliverTurn(s.id, s, next, false)
	}
	return out, nil
}

// remove 从三张表中摘除会话并取消其挂起权限；连接由调用方在锁外关闭。
func (m *Manager) remove(s *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byKey, s.key)
	delete(m.byID, s.id)
	for i, cur := range m.order {
		if cur == s {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	pending := s.pending
	s.pending = make(map[string]chan permissionResult)
	pendingElicit := s.pendingElicit
	s.pendingElicit = make(map[string]chan elicitationResult)
	cancelPending(pending)
	cancelPendingElicitations(pendingElicit)
	s.stopIdleLocked() // 摘除后定时器不得再触发（防泄漏与悬垂）
	s.stopTurnWatchdogLocked()
	s.stopCancelTimerLocked()
	s.stopEmptyTurnTimerLocked()
	s.cancelAutoResumeLocked()
	// 尽力清理该会话的附件落盘缓存：本地小目录，RemoveAll 在锁内执行可接受
	// （毫秒级，避免引入第二把锁或泄漏 goroutine）；错误忽略（缓存目录非关键数据）。
	if m.attachmentsRoot != "" {
		_ = os.RemoveAll(filepath.Join(m.attachmentsRoot, s.id))
	}
}

// cancelPending 非阻塞地让所有等待中的权限请求以 cancelled 结束。
func cancelPending(pending map[string]chan permissionResult) {
	for _, ch := range pending {
		select {
		case ch <- permissionResult{outcome: "cancelled"}:
		default:
		}
	}
}

// watchExit 等进程退出：若未主动关闭则标记退出、取消 ctx 与挂起权限，并回调 onExit。
func (m *Manager) watchExit(s *session) {
	code, err := s.conn.Wait()
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	m.mu.Lock()
	if s.exited {
		m.mu.Unlock()
		return
	}
	logf("chat: 进程退出 id=%s code=%d err=%s inFlightTools=%d promptInFlight=%v",
		s.id, code, errMsg, len(s.inFlightTools), s.promptInFlight)
	s.exited = true
	s.info.Status = StatusExited
	s.info.ExitCode = code
	hadQueue := len(s.queue) > 0
	s.queue = nil // 进程已退出，排队的消息不再有投递机会
	onQueue := m.onQueue
	s.stopIdleLocked()
	s.stopTurnWatchdogLocked()
	s.stopCancelTimerLocked()
	s.stopEmptyTurnTimerLocked()
	s.cancelAutoResumeLocked()
	pending := s.pending
	s.pending = make(map[string]chan permissionResult)
	pendingElicit := s.pendingElicit
	s.pendingElicit = make(map[string]chan elicitationResult)
	m.mu.Unlock()

	if hadQueue && onQueue != nil {
		onQueue(s.id, []QueueItem{})
	}
	// 进程已消失，等待中的权限请求不可能再被回答，全部以 cancelled 收尾。
	cancelPending(pending)
	cancelPendingElicitations(pendingElicit)
	if s.cancel != nil {
		s.cancel()
	}
	if m.onExit != nil {
		m.onExit(s.id, code, errMsg)
	}
}

func (m *Manager) fail(id string, code int, msg string) {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return
	}
	s.exited = true
	s.info.Status = StatusExited
	s.info.ExitCode = code
	s.info.Error = msg
	hadQueue := len(s.queue) > 0
	s.queue = nil // 失败会话不再投递排队消息
	onQueue := m.onQueue
	s.stopEmptyTurnTimerLocked()
	s.cancelAutoResumeLocked()
	m.mu.Unlock()

	if hadQueue && onQueue != nil {
		onQueue(id, []QueueItem{})
	}
	// 握手/启动失败不留下幽灵会话。这里不回调 onExit：失败会话的 id 从未返回给
	// 前端（Open 直接报错），推 chat:exit 前端也无从对应，属无效事件。
	m.remove(s)
	if s.cancel != nil {
		s.cancel()
	}
}

// flattenBlocks 把内容块展开成时间线用文本：text 块按序拼接，非文本块忽略
// （附件另有 AttachmentMeta 展示）。
func flattenBlocks(blocks []acp.ContentBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Prompt 向会话发起一轮纯文本输入；忙时入队，当前轮结束后自动投递。
func (m *Manager) Prompt(id, text string) error {
	_, err := m.PromptBlocksHub(id, []acp.ContentBlock{{Type: "text", Text: text}}, "", false)
	return err
}

// PromptBlocks 向会话发起一轮多形态内容块输入（文本 + 附件）；忙时入队。
func (m *Manager) PromptBlocks(id string, blocks []acp.ContentBlock) error {
	_, err := m.PromptBlocksHub(id, blocks, "", false)
	return err
}

// PromptHub 向会话发起一轮纯文本输入并携带 AgentHub 消息 ID，时间线打代发
// 标记：返回 queued=true 表示忙时已入队（false 为立即投递）。
func (m *Manager) PromptHub(id, text, hubMsgID string) (bool, error) {
	return m.PromptBlocksHub(id, []acp.ContentBlock{{Type: "text", Text: text}}, hubMsgID, true)
}

// PromptBlocksHub 同 PromptBlocks，但队列条目携带 hubMsgID；返回是否入队。
// viaHub 显式标记是否 AgentHub 代发，与 hubMsgID 解耦：聊天页普通发送也预留
// hubMsgID（队列撤回与 hub 镜像用），但不是代发，不得打标记。
func (m *Manager) PromptBlocksHub(id string, blocks []acp.ContentBlock, hubMsgID string, viaHub bool) (bool, error) {
	if len(blocks) == 0 {
		return false, nil
	}
	// attachmentsRoot 由 SetAttachmentsRoot 经锁写入，读它也须在锁内快照拿到
	// happens-before；快照后立即解锁，persistBlocks 的磁盘 IO 不持锁，不拖住
	// 管理器锁阻塞其他会话的事件推送。
	m.mu.Lock()
	root := m.attachmentsRoot
	m.mu.Unlock()
	metas := persistBlocks(root, id, blocks)
	qm := queuedMsg{id: hubMsgID, blocks: blocks, hubMsgID: hubMsgID, viaHub: viaHub, attachments: metas}
	m.mu.Lock()
	s := m.byID[id]
	if s == nil || s.exited {
		m.mu.Unlock()
		return false, errNotFound
	}
	// 忙时入队：消息不丢，且照常补进时间线，界面立刻可见。
	// 忙闲只看在途 prompt 与握手期，不看展示状态——活动跟随会让状态在 turn_done
	// 后仍为 running，此时 agent 已结束当前 turn，新消息必须立即投递而非卡队。
	if s.info.Status == StatusStarting || s.promptInFlight {
		s.enqueueLocked(qm)
		userUpdate := s.appendUserBlocksLocked(blocks, qm.attachments, qm.viaHub)
		items := s.queueItemsLocked()
		onUpdate := m.onUpdate
		onQueue := m.onQueue
		m.mu.Unlock()
		if onUpdate != nil {
			onUpdate(id, userUpdate)
		}
		if onQueue != nil {
			onQueue(id, items)
		}
		return true, nil
	}
	m.mu.Unlock()
	return false, m.deliverTurn(id, s, qm, true)
}

// Queue 返回指定会话当前排队消息的 FIFO 快照；会话不存在返回空切片。
func (m *Manager) Queue(id string) []QueueItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return []QueueItem{}
	}
	return s.queueItemsLocked()
}

// RemoveQueued 按条目标识从队列原子移除，返回关联的 Hub 消息 ID。
// 会话不存在返回 err.chat.gone；条目已投递/已撤回返回 err.chat.queue_gone。
func (m *Manager) RemoveQueued(id, itemID string) (string, error) {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return "", errNotFound
	}
	for i, q := range s.queue {
		if q.id != itemID {
			continue
		}
		s.queue = append(s.queue[:i], s.queue[i+1:]...)
		items := s.queueItemsLocked()
		onQueue := m.onQueue
		m.mu.Unlock()
		if onQueue != nil {
			onQueue(id, items)
		}
		return q.hubMsgID, nil
	}
	m.mu.Unlock()
	return "", errQueueGone
}

// RecallQueued 从指定会话的队列中移除 hubMsgID 对应的条目（真移除，agent 收不到）；
// 未找到（不存在或已投递）返回 false。
func (m *Manager) RecallQueued(id, hubMsgID string) bool {
	if hubMsgID == "" {
		return false
	}
	_, err := m.RemoveQueued(id, hubMsgID)
	return err == nil
}

// deliverTurn 发起一轮；record 为 true 时补 user 时间线并 emit。
// 队列里的消息在入队时已补过时间线（见 PromptBlocksHub 忙分支），投递时必须 record=false，
// 否则同一条用户消息会在时间线里出现两次。
func (m *Manager) deliverTurn(id string, s *session, qm queuedMsg, record bool) error {
	blocks := qm.blocks
	m.mu.Lock()
	if cur := m.byID[id]; cur != s || s.exited {
		m.mu.Unlock()
		return errNotFound
	}
	if qm.auto {
		// 自动续跑只在完全空闲时落地：期间用户已发新消息/排队/等权限，或 token/turn
		// 已变（用户轮次已在 fire 与本次加锁之间完成），就放弃，避免插到用户意图前面。
		if s.info.Status != StatusReady || s.promptInFlight || len(s.queue) > 0 ||
			len(s.pending) > 0 || len(s.pendingElicit) > 0 ||
			s.autoResumeToken != qm.autoToken || s.turnSeq != qm.autoTurn {
			m.mu.Unlock()
			return nil
		}
	} else {
		// 用户新输入开启新轮次：重置自动续跑预算并让过期定时器失效。
		s.autoResumeCount = 0
		s.cancelAutoResumeLocked()
	}
	if s.info.Status == StatusStarting || s.promptInFlight {
		// 竞态兜底：期间又有轮次启动，改入队；补时间线与 emit 与 PromptBlocksHub 忙分支一致，
		// 否则该消息要等下一轮收尾才可见。
		s.enqueueLocked(qm)
		var userUpdate Update
		onUpdate := m.onUpdate
		if record {
			userUpdate = s.appendUserBlocksLocked(blocks, qm.attachments, qm.viaHub)
		}
		items := s.queueItemsLocked()
		onQueue := m.onQueue
		onQueued := m.onHubQueued
		m.mu.Unlock()
		if record && onUpdate != nil {
			onUpdate(id, userUpdate)
		}
		if onQueue != nil {
			onQueue(id, items)
		}
		if qm.hubMsgID != "" && onQueued != nil {
			onQueued(qm.hubMsgID)
		}
		return nil
	}
	statusChanged, statusSeq := s.setStatusLocked(StatusRunning)
	// 在途 prompt 是投递忙闲依据；置位时停掉静默回退定时器（turn_done 会收尾）
	s.promptInFlight = true
	// 新轮次：递增 epoch 并起看门狗。lastActivity 从起轮算起，看门狗到点时
	// 若期间无任何活动即收口，有活动则重排剩余时长。
	s.promptEpoch++
	s.lastActivity = time.Now()
	s.armTurnWatchdogLocked()
	s.turnSeq++
	s.stopIdleLocked()
	s.stopEmptyTurnTimerLocked() // 上一轮的空回合宽限作废
	s.closeStaleTurnLocked()
	s.turnText = nil // 新回合起轮清零正文累计
	// 空回合判定起点：本轮是否出现真实活动、以及失败耗时是否过长（P1 放弃条件）。
	// auto 轮同样重置：长回合跳过按「最近一段」计，累计时长由 autoResumeCount
	// 上限 2 兜底，不会成环。
	s.turnStart = time.Now()
	s.turnHadActivity = false
	s.idleSkipLogged = false
	s.clearStaleLocked() // 新一轮尝试即清除半死标记（失败会再次标回）
	// 标题改写与 record 无关：即使是队列投递（record=false），这也是该新建会话的第一条用户消息。
	infoSnap, titleChanged := s.notePromptTitle(flattenBlocks(blocks))
	var userUpdate Update
	if record {
		userUpdate = s.appendUserBlocksLocked(blocks, qm.attachments, qm.viaHub)
	}
	sid := s.sessionID
	conn := s.conn
	ctx := s.ctx
	turnToken := s.autoResumeToken
	epoch := s.promptEpoch
	inFlightAtStart := len(s.inFlightTools)
	onInfo := m.onInfo
	onStatus := m.onStatus
	onUpdate := m.onUpdate
	m.mu.Unlock()

	if titleChanged && onInfo != nil {
		onInfo(infoSnap)
	}
	if statusChanged && onStatus != nil {
		onStatus(id, StatusRunning, statusSeq)
	}
	if record && onUpdate != nil {
		onUpdate(id, userUpdate)
	}

	go func() {
		// 带 hubMsgID 的条目在此刻真正开始投递：先回调再发（回调做状态修正，锁外执行）。
		if qm.hubMsgID != "" {
			m.mu.Lock()
			onDelivered := m.onHubDelivered
			m.mu.Unlock()
			if onDelivered != nil {
				onDelivered(qm.hubMsgID)
			}
		}
		logf("chat: turn 发起 id=%s auto=%v inFlightTools=%d", id, qm.auto, inFlightAtStart)
		stderrMark := connStderrLen(conn)
		stop, err := conn.Prompt(ctx, sid, blocks)
		m.mu.Lock()
		if cur := m.byID[id]; cur != s || s.exited {
			// 会话已被关闭/替换/退出：这一轮的错误同样必须留痕——静默丢弃是
			// 「重试发出去了但什么都没发生」现场无据可查的主因之一。诊断值锁内取齐。
			logf("chat: 回合响应丢弃 id=%s auto=%v 在册=%v 已退出=%v err=%v stop=%q",
				id, qm.auto, cur == s, s.exited, err, stop)
			m.mu.Unlock()
			return
		}
		// 看门狗/取消超时已收口：这轮响应迟到，丢弃即可。不追加 turn_done、
		// 不改状态，避免「收口后迟到回包把状态打回 running / 摘要重复」。
		if s.promptEpoch != epoch || !s.promptInFlight {
			m.mu.Unlock()
			logf("chat: 迟到 prompt 响应丢弃 id=%s auto=%v epoch=%d/%d 在途=%v err=%v stop=%q",
				id, qm.auto, s.promptEpoch, epoch, s.promptInFlight, err, stop)
			return
		}
		s.promptInFlight = false
		s.stopTurnWatchdogLocked()
		s.stopCancelTimerLocked()
		stderr := ""
		if err != nil || (stop != "" && stop != "end_turn" && stop != "cancelled") || m.autoResume {
			raw, _ := connStderrDelta(conn, stderrMark)
			stderr = strings.TrimSpace(acp.StderrTail(raw, stderrTailLimit))
		}
		logf("chat: turn 结束 id=%s auto=%v err=%v stop=%q inFlightTools=%d 本轮有活动=%v %v",
			id, qm.auto, err, stop, len(s.inFlightTools), s.turnHadActivity, s.inFlightTools)
		// 轮次以取消或异常终结时，agent 不会再给在途工具推终态：合成终态收口
		// （时间线卡片 + 在途清空），防孤儿把状态永久钉在 running。refusal/
		// max_tokens 等提前停止与取消同族（上游常把 429 映射成 refusal）。
		// end_turn 且有在途工具是 codebuddy 子任务的合法形态，保持现状等真实
		// 终态 + 静默回退。
		var closed []Update
		if err != nil {
			closed = s.closeOrphanToolsLocked("failed")
		} else if stop == "cancelled" {
			closed = s.closeOrphanToolsLocked("cancelled")
		} else if stop != "" && stop != "end_turn" {
			closed = s.closeOrphanToolsLocked("failed")
		}
		// 提前返回 prompt 的 agent（codebuddy 等）可能仍有在途工具（子任务）：
		// 保持 running，等工具终态后的静默回退收尾；否则照旧回 ready。
		// turn_done 事件两种情况都照发，前端由后续活动更新拉回（5474856 规则）。
		statusNowChanged := false
		var statusNowSeq int64
		if len(s.inFlightTools) > 0 {
			s.scheduleIdleFallbackLocked()
		} else {
			statusNowChanged, statusNowSeq = s.setStatusLocked(StatusReady)
		}
		s.seq++
		u := Update{Seq: s.seq, Type: "turn_done", StopReason: stop}
		s.turnOpen = false // 本轮（含 error 轮）已收尾
		if err != nil {
			u.Type = "error"
			u.Text = err.Error()
			s.info.Error = err.Error()
		} else if stop != "" && stop != "end_turn" && stop != "cancelled" {
			// 异常提前停止（refusal/max_tokens 等）：上游 CLI 常把 429 等 API 错误
			// 映射成 refusal，具体原因只在 stderr 里，附尾部供前端归因展示。
			u.Text = stderr
		}
		s.history = append(s.history, u)
		if len(s.history) > maxHistory {
			s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
		}
		// 取消完成：claude ACP 适配器在 session/cancel 后会把遗留的
		// session_state_changed(idle) 留在流里，下一条 prompt 会秒回零输出
		// end_turn。连接由此进入一次性状态，静默标记 stale（不写 error，
		// 取消是用户的主动操作），下一次发送经 ensureChatAlive 重建并恢复上下文。
		// 以 agent 返回的 stopReason 判定：cancel 已发出但本轮恰好以 end_turn
		// 收尾的窄边界无法与自然完成区分，不在此列。
		if err == nil && stop == "cancelled" {
			s.info.Stale = true
			logf("chat: 取消收尾标记 stale id=%s", id)
		}
		// 成功结束却整轮零活动：agent 可能只回了一个空结束（适配器半死）。
		// 先留宽限窗吸收迟到输出，仍为空再由 finalizeEmptyTurn 补 error 并标 stale。
		zeroOutput := err == nil && (stop == "" || stop == "end_turn") && !s.turnHadActivity &&
			len(s.inFlightTools) == 0
		if zeroOutput {
			turn := s.turnSeq
			auto := qm.auto
			s.stopEmptyTurnTimerLocked()
			s.emptyTurnTimer = time.AfterFunc(emptyTurnGrace, func() { m.finalizeEmptyTurn(s, turn, auto) })
		}
		// 取出队列下一条（若有），在锁内决定，锁外发起；入队时已补时间线，投递不再补
		var next queuedMsg
		hasNext := false
		if !s.exited && len(s.queue) > 0 {
			next = s.queue[0]
			s.queue = s.queue[1:]
			hasNext = true
		}
		items := s.queueItemsLocked()
		onQueue := m.onQueue
		onStatus := m.onStatus
		if !hasNext {
			m.scheduleAutoResumeLocked(s, turnToken, err, stop, stderr)
		}
		m.mu.Unlock()
		if statusNowChanged && onStatus != nil {
			onStatus(id, StatusReady, statusNowSeq)
		}
		if m.onUpdate != nil {
			// 合成终态先于 turn_done/error 推送：时间线顺序与 history 一致
			for _, cu := range closed {
				m.onUpdate(id, cu)
			}
			m.onUpdate(id, u)
		}
		if hasNext && onQueue != nil {
			onQueue(id, items)
		}
		if hasNext {
			_ = m.deliverTurn(id, s, next, false)
		}
	}()
	return nil
}

// finalizeEmptyTurn 是空回合宽限窗到期回调：仍是「同轮 + 空闲 + 零活动」才收口，
// 追加一条稳定 key 的 error 并标记 stale。任何一项不满足即静默放弃（用户已发新
// 消息、活动已到达、会话已关闭/退出、看门狗先收口）。
func (m *Manager) finalizeEmptyTurn(s *session, turn int64, auto bool) {
	m.mu.Lock()
	s.emptyTurnTimer = nil
	if m.byID[s.id] != s || s.exited || s.promptInFlight || s.turnSeq != turn ||
		s.turnHadActivity || len(s.inFlightTools) > 0 || s.info.Status != StatusReady {
		// 诊断值在锁内取齐：解锁后再读 s 字段会与事件线程竞争。
		logf("chat: 空回合判定放弃 id=%s auto=%v 在册=%v 已退出=%v 在途=%v 轮次=%d/%d 有活动=%v 状态=%s",
			s.id, auto, m.byID[s.id] == s, s.exited, s.promptInFlight, s.turnSeq, turn,
			s.turnHadActivity, s.info.Status)
		m.mu.Unlock()
		return
	}
	key := "err.chat.empty_turn"
	if auto {
		key = "err.chat.auto_resume_noop"
	}
	s.info.Stale = true
	s.info.Error = key
	s.seq++
	u := Update{Seq: s.seq, Type: "error", Text: key}
	s.history = append(s.history, u)
	if len(s.history) > maxHistory {
		s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
	}
	onUpdate := m.onUpdate
	m.mu.Unlock()
	logf("chat: 空回合收口 id=%s auto=%v key=%s", s.id, auto, key)
	if onUpdate != nil {
		onUpdate(s.id, u)
	}
}

// closeOrphanToolsLocked 轮次以取消或异常终结时，agent 不会再给在途工具推终态：
// 对每个在途工具合成终态更新（经 mergeToolCall 合并保留卡片信息），追加时间线
// 并返回待推送更新，同时清空在途集合。status 取 cancelled/failed 区分收口原因。
// 调用方持锁；无孤儿时返回 nil。孤儿不收口会让状态永久卡 running（前端本地队列
// 等 ready 沿出队，永不出现——2026-11-17 排队事故根因）。
func (s *session) closeOrphanToolsLocked(status string) []Update {
	if len(s.inFlightTools) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.inFlightTools))
	for id := range s.inFlightTools {
		ids = append(ids, id)
	}
	sort.Strings(ids) // 固定顺序，时间线与测试可复现
	out := make([]Update, 0, len(ids))
	for _, id := range ids {
		merged := mergeToolCall(s.tools[id], &ToolCall{ToolCallID: id, Status: status})
		s.tools[id] = merged
		s.seq++
		u := Update{Seq: s.seq, Type: "tool", ToolCallID: merged.ToolCallID, Tool: merged}
		s.history = append(s.history, u)
		if len(s.history) > maxHistory {
			s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
		}
		out = append(out, u)
	}
	s.inFlightTools = make(map[string]bool)
	s.inFlightSince = make(map[string]time.Time)
	return out
}

// closeStaleTurnLocked 收口未完结的上一轮（调用方持锁，投递新输入前调用）：
// 重放历史分片、崩溃继承的半轮正文都缺 turn_done，按 turnOpen 位补回合边界
// 哨兵，否则 desktop 侧 lastAssistantText 会把旧轮正文拼进本轮 done 摘要。
// 哨兵只进 history 不出站推送（无内容的重复 done 会让 desktop 触发空气泡
// 通知；前端 Seq 门控只丢小于值，跳号无碍）。
func (s *session) closeStaleTurnLocked() {
	if !s.turnOpen {
		return
	}
	if len(s.history) == 0 {
		// 空会话也判 open（load 未重放任何分片）：没有正文可隔离，哨兵只会
		// 成为无上文的孤立行，直接清位。
		s.turnOpen = false
		return
	}
	if s.history[len(s.history)-1].Type == "turn_done" {
		s.turnOpen = false // 已有真实收尾，位残缺来自继承链，就地修正
		return
	}
	s.seq++
	s.history = append(s.history, Update{Seq: s.seq, Type: "turn_done", StopReason: "replay_boundary"})
	s.turnOpen = false
}

// appendUserBlocksLocked 追加一条 user 消息进时间线并返回该事件（调用方持锁）。
// 文本取 text 块拼接；非文本块记入 Attachments（预计算的 metas，含落盘 Path）。
// viaHub 时事件带 ViaHub 标记（AgentHub 代发）。超过 maxHistory 时截断保留尾部，
// 避免长会话内存无限增长。
func (s *session) appendUserBlocksLocked(blocks []acp.ContentBlock, metas []AttachmentMeta, viaHub bool) Update {
	s.seq++
	u := Update{
		Seq:         s.seq,
		Type:        "user",
		MessageID:   fmt.Sprintf("user:%d", s.seq),
		Text:        flattenBlocks(blocks),
		Attachments: metas,
		ViaHub:      viaHub,
	}
	s.history = append(s.history, u)
	if len(s.history) > maxHistory {
		s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
	}
	return u
}

func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return errNotFound
	}
	sid := s.sessionID
	conn := s.conn
	s.cancelAutoResumeLocked()
	// 取消闭环：agent 收通知后可能不回包，排超时按 cancelled 本地收口。
	// epoch 一致才允许收口，正常返回的响应路径会停表。
	if s.promptInFlight {
		epoch := s.promptEpoch
		sess := s
		s.stopCancelTimerLocked()
		s.cancelTimer = time.AfterFunc(cancelTimeout, func() { m.expireTurn(sess, epoch, "cancelled", false) })
	}
	pending := s.pending
	s.pending = make(map[string]chan permissionResult)
	pendingElicit := s.pendingElicit
	s.pendingElicit = make(map[string]chan elicitationResult)
	m.mu.Unlock()

	cancelPending(pending)
	cancelPendingElicitations(pendingElicit)
	if sid != "" && conn != nil {
		_ = conn.Cancel(sid)
	}
	return nil
}

func (m *Manager) RespondPermission(id, requestID, optionID string) error {
	return m.resolvePermission(id, requestID, permissionResult{outcome: "selected", option: optionID})
}

func (m *Manager) CancelPermission(id, requestID string) error {
	return m.resolvePermission(id, requestID, permissionResult{outcome: "cancelled"})
}

func (m *Manager) resolvePermission(id, requestID string, r permissionResult) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return errNotFound
	}
	ch := s.pending[requestID]
	delete(s.pending, requestID)
	m.mu.Unlock()
	if ch == nil {
		return errNotFound
	}
	ch <- r
	return nil
}

// Close 结束聊天并从 List 摘除。幂等。
// 必须摘除：前端关闭页签后会在 scan:done 时用 ListChats 整表重建镜像，
// 若只标 exited 仍留在 List，已关页签会被「复活」。自然退出仍保留在 List
// （供前端显示退出态），直到用户点关闭才走本方法。
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return nil
	}
	s.exited = true
	s.info.Status = StatusExited
	hadQueue := len(s.queue) > 0
	s.queue = nil // 关闭后不再投递已排队的消息
	onQueue := m.onQueue
	s.stopEmptyTurnTimerLocked()
	s.cancelAutoResumeLocked()
	if s.cancel != nil {
		s.cancel()
	}
	pending := s.pending
	s.pending = make(map[string]chan permissionResult)
	pendingElicit := s.pendingElicit
	s.pendingElicit = make(map[string]chan elicitationResult)
	conn := s.conn
	m.mu.Unlock()

	if hadQueue && onQueue != nil {
		onQueue(id, []QueueItem{})
	}
	cancelPending(pending)
	cancelPendingElicitations(pendingElicit)
	// 先关连接再摘除：watchExit 看到 exited 后直接返回，不会误推 onExit
	var closeErr error
	if conn != nil {
		closeErr = conn.Close()
	}
	m.remove(s)
	return closeErr
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*session, len(m.order))
	copy(all, m.order)
	m.mu.Unlock()
	for _, s := range all {
		_ = m.Close(s.id)
	}
}

// CloseAllConcurrent 并行关闭全部会话（退出清理专用）：单个 agent 的树杀
// 卡住时不能拖住其它会话；Close 各自加锁，并发安全。外层仍有 Shutdown 超时保护。
func (m *Manager) CloseAllConcurrent() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.order))
	for _, s := range m.order {
		ids = append(ids, s.id)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = m.Close(id)
		}(id)
	}
	wg.Wait()
}

func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.order))
	for _, s := range m.order {
		out = append(out, s.info)
	}
	return out
}

// Get 返回指定聊天的 Info 快照（含打开 Key）；不存在时 ok=false。
// 供 desktop 层在 update 回调里反查 payload 归因字段（Key/ToolID/Workspace）。
func (m *Manager) Get(id string) (Info, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.byID[id]; s != nil {
		return s.info, true
	}
	return Info{}, false
}

// RememberKnownIDs 记下打开本聊天时已存在的磁盘会话 ID，扫描回填时不得把它们绑上来。
func (m *Manager) RememberKnownIDs(id string, ids []string) {
	if id == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return
	}
	known := make(map[string]bool, len(ids))
	for _, sid := range ids {
		if sid != "" {
			known[sid] = true
		}
	}
	s.knownIDs = known
}

// AttachSession 把扫描发现的磁盘会话绑定到匹配的新建聊天上：
// 新建（KindNew）聊天启动时磁盘上还没有会话记录，Info.SessionID 为空、标题是占位文案；
// 扫描发现新会话后由 desktop 层调用本方法回填，页签标题与前端「恢复/切换」判断都依赖它。
// 只绑未退出、未绑定（Info.SessionID 为空）的新建聊天；工作区路径归一化后比较，
// toolID 与聊天 ToolID 不一致时不绑（ToolID 为空表示由 launch 选首选，允许绑定）。
// 打开时已知的会话 ID、以及 CreatedAt 明显早于打开时刻的旧对话一律跳过，避免页签套用左侧列表标题。
// 绑定 SessionID 后，仅当 messages>0 且 title 非空才改页签标题（用户已发言）。
// 只改 Info：协议层继续用 agent 返回的内部 sessionID，Prompt/Cancel 不受影响。
// 候选不止一个时，绑给「会话 CreatedAt 与聊天 openedAt 距离最小」的聊天
// （CreatedAt 零值距离记 0），避免同工作区更早打开的无主聊天按 m.order
// 抢走新会话（2026-11-11 错绑事故）；距离并列时保持先出现者优先。
func (m *Manager) AttachSession(sessionID, workspace, toolID, title string, messages int, createdAt time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ws := discovery.NormalizePath(workspace)
	var best *session
	var bestDist time.Duration
	for _, s := range m.order {
		info := &s.info
		if s.exited || info.Kind != KindNew || info.SessionID != "" {
			continue
		}
		if s.knownIDs[sessionID] {
			continue
		}
		if !createdAt.IsZero() && createdAt.Before(s.openedAt.Add(-attachCreatedGrace)) {
			continue
		}
		if discovery.NormalizePath(info.Workspace) != ws {
			continue
		}
		if info.ToolID != "" && toolID != "" && info.ToolID != toolID {
			continue
		}
		dist := time.Duration(0)
		if !createdAt.IsZero() {
			dist = createdAt.Sub(s.openedAt)
			if dist < 0 {
				dist = -dist
			}
		}
		if best == nil || dist < bestDist {
			best = s
			bestDist = dist
		}
	}
	if best == nil {
		return false
	}
	info := &best.info
	info.SessionID = sessionID
	if messages > 0 && title != "" {
		info.Title = title
	}
	return true
}

// UpdateSessionTitle 按磁盘会话 ID 更新已绑定聊天的标题。
// 必须已有用户消息（messages>0）且标题非空；用于扫描后把后来落盘的真实标题刷到页签。
// 命中时经 onInfo 推送更新后的 Info（锁外；desktop 层 Emit chat:meta 并回填
// 需求的会话标题快照）。
func (m *Manager) UpdateSessionTitle(sessionID, title string, messages int) bool {
	if sessionID == "" || title == "" || messages <= 0 {
		return false
	}
	m.mu.Lock()
	var out Info
	updated := false
	for _, s := range m.order {
		if s.info.SessionID != sessionID || s.info.Title == title {
			continue
		}
		s.info.Title = title
		out = s.info
		updated = true
		break
	}
	onInfo := m.onInfo
	m.mu.Unlock()
	if updated && onInfo != nil {
		onInfo(out)
	}
	return updated
}

func (m *Manager) History(id string) []Update {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return nil
	}
	out := make([]Update, len(s.history))
	copy(out, s.history)
	return out
}

// TurnText 返回当前回合 assistant 正文的拼接（起轮清零，窗口驱逐不影响）。
// 供 desktop 的 done/stopped 摘要取用；会话不存在返回空串。
func (m *Manager) TurnText(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return ""
	}
	return strings.TrimSpace(strings.Join(s.turnText, ""))
}

// modelConfigFrom 从配置项中挑出 id=model 的项（新式模型切换路径）；
// 未报告模型选项时返回 nil。
func modelConfigFrom(opts []acp.SessionConfigOption) *acp.SessionConfigOption {
	for i := range opts {
		if opts[i].ID == "model" {
			out := opts[i]
			return &out
		}
	}
	return nil
}

// configView 把协议层配置项转成前端视图；Current 取 currentValue 的字符串值
// （agent 可能用非字符串 JSON，解不出来就留空，不阻塞其它项渲染）。
func configView(opts []acp.SessionConfigOption) ConfigOptionsView {
	out := ConfigOptionsView{Options: make([]ConfigOptionView, 0, len(opts))}
	for _, o := range opts {
		var current string
		_ = json.Unmarshal(o.CurrentValue, &current)
		v := ConfigOptionView{
			ID: o.ID, Name: o.Name, Description: o.Description,
			Category: o.Category, Type: o.Type, Current: current,
			Options: make([]ConfigOptionValueView, 0, len(o.Options)),
		}
		for _, ov := range o.Options {
			v.Options = append(v.Options, ConfigOptionValueView{Value: ov.Value, Name: ov.Name, Description: ov.Description})
		}
		out.Options = append(out.Options, v)
	}
	return out
}

// configCurrentString 取配置项的字符串当前值；非字符串 JSON 或缺失时返回空串。
func configCurrentString(opt *acp.SessionConfigOption) string {
	if opt == nil {
		return ""
	}
	var current string
	_ = json.Unmarshal(opt.CurrentValue, &current)
	return current
}

// ConfigOptions 返回会话的通用配置项视图；会话不存在或 agent 未报告时返回空视图。
func (m *Manager) ConfigOptions(id string) ConfigOptionsView {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return ConfigOptionsView{Options: []ConfigOptionView{}}
	}
	return configView(s.configOptions)
}

// SetConfigOption 运行时设置会话配置项（model / mode 等）；成功后乐观更新
// 本地快照供前端即时反映，并推送配置/模型视图。configID=="model" 时额外
// 沿用 onModels 通路，保持既有模型选择器行为。
func (m *Manager) SetConfigOption(id, configID, value string) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil || s.exited {
		m.mu.Unlock()
		return errNotFound
	}
	conn := s.conn
	sid := s.sessionID
	ctx := s.ctx
	m.mu.Unlock()
	if conn == nil || sid == "" {
		return errNoBackend
	}
	rpcCtx, cancel := context.WithTimeout(ctx, modelSetTimeout)
	defer cancel()
	opts, err := conn.SetConfigOption(rpcCtx, sid, configID, value)
	if err != nil {
		return wrapModelTimeout(err)
	}

	m.mu.Lock()
	// RPC 期间会话可能已退出/重建：只更新仍在册的会话，避免写悬垂指针。
	if cur := m.byID[id]; cur != s || s.exited {
		m.mu.Unlock()
		return nil
	}
	if len(opts) > 0 {
		// agent 返回了权威全量状态：原样采用，不能再把请求值盖回去（agent 可能
		// 规范化或拒绝该值，本地乐观覆盖会与真实状态不一致）。
		s.configOptions = opts
	} else {
		// 应答为空（部分 agent 不回状态）：才用请求值做本地乐观更新，避免
		// 选择器回弹。
		applyConfigValue(s.configOptions, configID, value)
		if configID == "model" && modelConfigFrom(s.configOptions) == nil {
			applyConfigValuePtr(s.modelConfig, configID, value)
		}
	}
	if configID == "model" {
		if mc := modelConfigFrom(s.configOptions); mc != nil {
			s.modelConfig = mc
		}
	}
	onConfig := m.onConfig
	onModels := m.onModels
	m.mu.Unlock()

	if onConfig != nil {
		onConfig(id)
	}
	if configID == "model" && onModels != nil {
		onModels(id)
	}
	return nil
}

// applyConfigValue 就地改写配置项当前值（调用方持锁）。
func applyConfigValue(opts []acp.SessionConfigOption, configID, value string) {
	raw, _ := json.Marshal(value)
	for i := range opts {
		if opts[i].ID == configID {
			opts[i].CurrentValue = raw
		}
	}
}

// applyConfigValuePtr 在无法从全量列表重建 modelConfig 时直接改其当前值。
func applyConfigValuePtr(opt *acp.SessionConfigOption, configID, value string) {
	if opt == nil || opt.ID != configID {
		return
	}
	raw, _ := json.Marshal(value)
	opt.CurrentValue = raw
}

// Models 返回会话的模型切换视图；agent 未报告任何模型信息时 ok=false。
func (m *Manager) Models(id string) (ModelsView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return ModelsView{}, false
	}
	// configOptions(id=model) 是首选 ACP 表面；v1 models 只在 agent 未报告
	// configOptions 时作为回退，避免两者并存时展示已被 config update 覆盖的旧值。
	if mc := s.modelConfig; mc != nil {
		out := ModelsView{Models: make([]ModelView, 0, len(mc.Options))}
		var current string
		_ = json.Unmarshal(mc.CurrentValue, &current)
		out.Current = current
		for _, o := range mc.Options {
			out.Models = append(out.Models, ModelView{ID: o.Value, Name: o.Name, Description: o.Description})
		}
		return out, true
	}
	if ms := s.modelState; ms != nil {
		out := ModelsView{Current: ms.CurrentModelID, Models: make([]ModelView, 0, len(ms.AvailableModels))}
		for _, mo := range ms.AvailableModels {
			out.Models = append(out.Models, ModelView{ID: mo.ModelID, Name: mo.Name, Description: mo.Description})
		}
		return out, true
	}
	return ModelsView{}, false
}

// modelSetTimeout 限制 SetModel 单次 RPC 的耗时。agent（codebuddy 有 RPC 死锁
// 前科）在 turn 流式输出中可能不应答 set_model，无超时会让前端 runAgentCreate
// 永挂、创建窗体关不上；超时错误上抛后前端走「切模型失败只提示不回滚」分支。
// var 仅为测试可缩短；生产代码不得修改。
var modelSetTimeout = 30 * time.Second

// wrapModelTimeout 把 SetModel 超时映射成前端可翻译的 wire key；其他错误原样返回。
func wrapModelTimeout(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("err.chat.model_timeout")
	}
	return err
}

// SetModel 运行时切换会话模型；成功后乐观更新缓存视图供前端即时反映。
func (m *Manager) SetModel(id, modelID string) error {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil || s.exited {
		m.mu.Unlock()
		return errNotFound
	}
	conn := s.conn
	sid := s.sessionID
	ctx := s.ctx
	m.mu.Unlock()
	if conn == nil || sid == "" {
		return errNoBackend
	}
	rpcCtx, cancel := context.WithTimeout(ctx, modelSetTimeout)
	defer cancel()
	if err := wrapModelTimeout(conn.SetModel(rpcCtx, sid, modelID)); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// RPC 期间会话可能已退出/重建：只更新仍在册的会话，避免写悬垂指针。
	if cur := m.byID[id]; cur != s || s.exited {
		return nil
	}
	if s.modelState != nil {
		s.modelState.CurrentModelID = modelID
	}
	if s.modelConfig != nil {
		v, _ := json.Marshal(modelID)
		s.modelConfig.CurrentValue = v
	}
	// 通用配置快照里的 model 项也要同步，否则两个选择器显示不一致。
	applyConfigValue(s.configOptions, "model", modelID)
	return nil
}

// Commands 返回会话最近的技能/命令列表；未收到过推送时为空。
func (m *Manager) Commands(id string) []Command {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return nil
	}
	return append([]Command(nil), s.commands...)
}

func (h *sessionHandler) SessionUpdate(sessionID string, raw json.RawMessage) {
	h.m.onSessionUpdate(h.id, sessionID, raw)
}

func (h *sessionHandler) RequestPermission(ctx context.Context, sessionID, requestID string, p acp.RequestPermissionParams) (acp.PermissionOutcome, error) {
	return h.m.awaitPermission(ctx, h.id, sessionID, requestID, p)
}

// Elicitation 实现 acp.ElicitationHandler（可选能力）：把表单请求转给宿主。
func (h *sessionHandler) Elicitation(ctx context.Context, requestID string, p acp.ElicitationParams) (acp.ElicitationResult, error) {
	return h.m.awaitElicitation(ctx, h.id, requestID, p)
}

// acpUpdate 按 ACP 规范的小写字段解码 session/update（前端模型是 PascalCase，故单独解码再转换）。
type acpUpdate struct {
	SessionUpdate     string                    `json:"sessionUpdate"`
	MessageID         string                    `json:"messageId"`
	Content           json.RawMessage           `json:"content"`
	ToolCallID        string                    `json:"toolCallId"`
	Title             string                    `json:"title"`
	Name              string                    `json:"name"`
	Kind              string                    `json:"kind"`
	Status            string                    `json:"status"`
	RawInput          json.RawMessage           `json:"rawInput"`
	RawOutput         json.RawMessage           `json:"rawOutput"`
	Entries           []acpPlanEntry            `json:"entries"`
	AvailableCommands []acpCommand              `json:"availableCommands"`
	ConfigOptions     []acp.SessionConfigOption `json:"configOptions"`
}

type acpPlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

type acpCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input"`
}

// blockDesc 是消息分片 content 单块的描述形态（按 ACP 小写字段解码；前端模型
// 是 PascalCase，故与 acpUpdate 分开）。content 为纯字符串时无块描述。
type blockDesc struct {
	Type     string `json:"type"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
	URI      string `json:"uri"`
	Name     string `json:"name"`
	// resource 内嵌形态
	Resource *struct {
		MimeType string `json:"mimeType"`
		Text     string `json:"text"`
		Blob     string `json:"blob"`
	} `json:"resource"`
}

// parseBlockDesc 把 content 单块 JSON 解析为 blockDesc；纯字符串或解析失败返回 nil。
func parseBlockDesc(raw json.RawMessage) *blockDesc {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return nil
	}
	var bd blockDesc
	if err := json.Unmarshal(raw, &bd); err != nil {
		return nil
	}
	return &bd
}

// blockFromDesc 把块描述还原成 acp.ContentBlock，供 persistBlocks 复用落盘逻辑。
func blockFromDesc(bd *blockDesc) acp.ContentBlock {
	b := acp.ContentBlock{Type: bd.Type, Data: bd.Data, MimeType: bd.MimeType, URI: bd.URI, Name: bd.Name}
	if bd.Resource != nil {
		b.Resource = &acp.ResourceContents{
			MimeType: bd.Resource.MimeType,
			Text:     bd.Resource.Text,
			Blob:     bd.Resource.Blob,
		}
	}
	return b
}

// normalizeUpdate 把 ACP session/update 转成前端时间线事件；不支持的变体返回 ok=false。
// 三种消息分片额外返回 content 单块的块描述（纯字符串 content 为 nil），供调用方
// 把 agent 推送流里的图片/文件引用捞回时间线。
func normalizeUpdate(raw json.RawMessage) (Update, *blockDesc, bool) {
	var u acpUpdate
	if err := json.Unmarshal(raw, &u); err != nil {
		return Update{}, nil, false
	}
	switch u.SessionUpdate {
	case "user_message_chunk":
		return Update{Type: "user", MessageID: u.MessageID, Text: contentText(u.Content)}, parseBlockDesc(u.Content), true
	case "agent_message_chunk":
		return Update{Type: "assistant", MessageID: u.MessageID, Text: contentText(u.Content)}, parseBlockDesc(u.Content), true
	case "agent_thought_chunk":
		return Update{Type: "thought", MessageID: u.MessageID, Text: contentText(u.Content)}, parseBlockDesc(u.Content), true
	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return Update{}, nil, false
		}
		var probe struct {
			Content []json.RawMessage `json:"content"`
		}
		var content []json.RawMessage
		if err := json.Unmarshal(raw, &probe); err == nil {
			content = probe.Content
		}
		tc := ToolCall{
			ToolCallID: u.ToolCallID, Name: u.Name, Title: u.Title,
			Kind: u.Kind, Status: u.Status, Content: content,
			RawInput: u.RawInput, RawOutput: u.RawOutput,
		}
		return Update{Type: "tool", ToolCallID: tc.ToolCallID, Tool: &tc}, nil, true
	case "plan":
		plan := make([]PlanEntry, 0, len(u.Entries))
		for _, e := range u.Entries {
			plan = append(plan, PlanEntry{Content: e.Content, Priority: e.Priority, Status: e.Status})
		}
		return Update{Type: "plan", Plan: plan}, nil, true
	case "available_commands_update":
		cmds := make([]Command, 0, len(u.AvailableCommands))
		for _, c := range u.AvailableCommands {
			hint := ""
			if c.Input != nil {
				hint = c.Input.Hint
			}
			cmds = append(cmds, Command{Name: c.Name, Description: c.Description, InputHint: hint})
		}
		return Update{Type: "commands", Commands: cmds}, nil, true
	case "config_option_update":
		return Update{Type: "config", ConfigOptions: u.ConfigOptions}, nil, true
	default:
		return Update{}, nil, false
	}
}

func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &block); err == nil && block.Text != "" {
		return block.Text
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return ""
}

func (m *Manager) onSessionUpdate(id, sessionID string, raw json.RawMessage) {
	u, bd, ok := normalizeUpdate(raw)
	if !ok {
		return
	}
	// agent 推送流里的非文本块（图片/内嵌资源/文件引用）捞回时间线：构造块交给
	// persistBlocks 复用用户消息的落盘逻辑。落盘是磁盘 IO，须在锁外——与
	// PromptBlocksHub 相同的锁内快照 root 模式；会话已不存在时不写孤儿文件。
	if bd != nil && (bd.Type == "image" || bd.Type == "resource" || bd.Type == "resource_link") {
		m.mu.Lock()
		root := m.attachmentsRoot
		_, alive := m.byID[id]
		m.mu.Unlock()
		if alive {
			u.Attachments = persistBlocks(root, id, []acp.ContentBlock{blockFromDesc(bd)})
		}
	}
	// 技能列表是会话状态而非时间线事件：存会话、单独推送，不进历史。
	if u.Type == "commands" {
		m.mu.Lock()
		s := m.byID[id]
		if s != nil {
			s.commands = u.Commands
		}
		cb := m.onCommands
		m.mu.Unlock()
		if cb != nil {
			cb(id, u.Commands)
		}
		return
	}
	// 配置项更新同样是会话状态而非时间线事件：替换全量快照、同步模型视图，
	// 单独推送，不进历史。
	if u.Type == "config" {
		var modelChanged bool
		m.mu.Lock()
		s := m.byID[id]
		if s != nil {
			prevModel := configCurrentString(modelConfigFrom(s.configOptions))
			// 原样保存协议快照：Current 可能是非字符串 JSON，转视图会丢失信息；
			// ConfigOptions(id) 渲染时再按需降级成字符串。
			s.configOptions = u.ConfigOptions
			// config_option_update 是全量快照，模型项随快照重建；没有 model 项
			// 就清空派生视图，避免残留过期的模型列表。
			s.modelConfig = modelConfigFrom(s.configOptions)
			// 模型当前值变化时同步刷新模型选择器（configOptions 是首选视图，
			// v1 models 只是回退），否则下拉仍显示旧模型。
			modelChanged = prevModel != configCurrentString(s.modelConfig)
		}
		cb := m.onConfig
		cbModels := m.onModels
		m.mu.Unlock()
		if cb != nil {
			cb(id)
		}
		if modelChanged && cbModels != nil {
			cbModels(id)
		}
		return
	}
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return
	}
	// tool_call_update 常是稀疏增量，需与已有快照合并后再发前端。
	if u.Type == "tool" && u.Tool != nil {
		merged := mergeToolCall(s.tools[u.ToolCallID], u.Tool)
		s.tools[u.ToolCallID] = merged
		u.Tool = merged
		u.ToolCallID = merged.ToolCallID
	}
	// 文本类分片常缺 messageId：按连续同类分片合成 key，供前端归并同一消息。
	if u.Type == "user" || u.Type == "assistant" || u.Type == "thought" {
		if u.MessageID == "" {
			if s.lastType != u.Type {
				s.autoSeq++
			}
			u.MessageID = fmt.Sprintf("auto:%s:%d", u.Type, s.autoSeq)
		}
		s.lastType = u.Type
	} else {
		s.lastType = "" // 工具/计划/结束事件打断连续分片
	}
	s.seq++
	u.Seq = s.seq
	s.history = append(s.history, u)
	if len(s.history) > maxHistory {
		s.history = append([]Update(nil), s.history[len(s.history)-maxHistory:]...)
	}
	// 回合正文累计：assistant 分片全量留底（窗口驱逐不影响），done 摘要取用
	if u.Type == "assistant" {
		s.turnText = append(s.turnText, u.Text)
	}
	// 状态活动跟随（与前端 5474856 同规则）：活动类更新把 ready 拉回 running，
	// 并维护在途工具集合与静默回退定时器。user/commands 不算 agent 活动。
	statusPulled := false
	var statusPulledSeq int64
	switch u.Type {
	case "thought", "assistant", "plan":
		s.turnHadActivity = true
		s.clearStaleLocked() // 又有真实输出：半死状态自愈
		s.lastActivity = time.Now()
		if s.info.Status == StatusReady && !s.exited {
			statusPulled, statusPulledSeq = s.setStatusLocked(StatusRunning)
		}
		s.scheduleIdleFallbackLocked()
	case "tool":
		s.turnHadActivity = true
		s.clearStaleLocked()
		s.lastActivity = time.Now()
		if u.Tool != nil {
			if isTerminalToolStatus(u.Tool.Status) {
				delete(s.inFlightTools, u.ToolCallID)
				delete(s.inFlightSince, u.ToolCallID)
				// 诊断：终态摘除后剩余在途数决定兜底定时器能否重排
				logf("chat: 工具终态 id=%s tool=%s status=%s 剩余在途=%d",
					id, u.Tool.Name, u.Tool.Status, len(s.inFlightTools))
			} else {
				if _, ok := s.inFlightTools[u.ToolCallID]; !ok {
					s.inFlightSince[u.ToolCallID] = time.Now()
				}
				s.inFlightTools[u.ToolCallID] = true
			}
		}
		if s.info.Status == StatusReady && !s.exited {
			statusPulled, statusPulledSeq = s.setStatusLocked(StatusRunning)
		}
		s.scheduleIdleFallbackLocked()
	}
	onStatus := m.onStatus
	m.mu.Unlock()
	if statusPulled && onStatus != nil {
		onStatus(id, StatusRunning, statusPulledSeq)
	}
	if m.onUpdate != nil {
		m.onUpdate(id, u)
	}
}

// mergeToolCall 保留 prev 的非空字段，用 next 的非空字段覆盖；Content 为空时沿用 prev。
func mergeToolCall(prev, next *ToolCall) *ToolCall {
	if prev == nil {
		return next
	}
	out := *prev
	if next.Name != "" {
		out.Name = next.Name
	}
	if next.Title != "" {
		out.Title = next.Title
	}
	if next.Kind != "" {
		out.Kind = next.Kind
	}
	if next.Status != "" {
		out.Status = next.Status
	}
	if len(next.Content) > 0 {
		out.Content = next.Content
	}
	if len(next.RawInput) > 0 {
		out.RawInput = next.RawInput
	}
	if len(next.RawOutput) > 0 {
		out.RawOutput = next.RawOutput
	}
	return &out
}

// interactiveAskTools 是「向用户征求决策」的交互类工具名：bypass 自动放行只该
// 作用于「执行许可」，提问/计划批准被静默代答等于剥夺用户的决策权。
// 名单按需追加（AskUserQuestion=提问，ExitPlanMode=计划批准）。
var interactiveAskTools = []string{"AskUserQuestion", "ExitPlanMode"}

// isInteractiveAskTool 报告该权限请求对应的工具是否属交互类。
// 工具名从已收到的 session/update tool_call（s.tools）反查：agent 实测先发
// tool_call 更新再发 request_permission（同一 stdout 流内有序），正常时序下
// 必有记录；极端乱序查不到时按普通工具处理（维持 bypass 语义，宁可漏判）。
func (m *Manager) isInteractiveAskTool(id, toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return false
	}
	tc := s.tools[toolCallID]
	if tc == nil {
		return false
	}
	for _, name := range interactiveAskTools {
		if strings.EqualFold(tc.Name, name) {
			return true
		}
	}
	return false
}

func (m *Manager) awaitPermission(ctx context.Context, id, sessionID, requestID string, p acp.RequestPermissionParams) (acp.PermissionOutcome, error) {
	if optID, ok := pickAllowOption(p.Options); ok && !m.isInteractiveAskTool(id, p.ToolCall.ToolCallID) {
		m.mu.Lock()
		fn := m.autoAllow
		m.mu.Unlock()
		if fn != nil && fn() {
			return acp.PermissionOutcome{Outcome: "selected", OptionID: optID}, nil
		}
	}

	ch := make(chan permissionResult, 1)
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return acp.PermissionOutcome{Outcome: "cancelled"}, nil
	}
	s.pending[requestID] = ch
	m.mu.Unlock()

	// Options 预置非 nil 空切片：agent 推送空选项列表时避免序列化成 null，
	// 前端 permission.Options.map 不至于在 null 上崩溃（渲染层另有 ?? 兜底）。
	req := PermissionRequest{RequestID: requestID, SessionID: sessionID, ToolCall: toToolCall(p.ToolCall), Options: []PermissionOption{}}
	for _, o := range p.Options {
		req.Options = append(req.Options, PermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	if m.onPermission != nil {
		m.onPermission(id, req)
	}

	select {
	case r := <-ch:
		if r.outcome == "cancelled" {
			return acp.PermissionOutcome{Outcome: "cancelled"}, nil
		}
		return acp.PermissionOutcome{Outcome: "selected", OptionID: r.option}, nil
	case <-ctx.Done():
		return acp.PermissionOutcome{Outcome: "cancelled"}, nil
	}
}

// pickAllowOption 按 kind 优先选 allow_once → allow_always → allow（含子串匹配）。
func pickAllowOption(opts []acp.PermissionOption) (string, bool) {
	priority := []string{"allow_once", "allow_always", "allow"}
	for _, kind := range priority {
		for _, o := range opts {
			if o.Kind == kind || o.OptionID == kind {
				return o.OptionID, true
			}
		}
	}
	for _, o := range opts {
		k := strings.ToLower(o.Kind + " " + o.OptionID)
		if strings.Contains(k, "allow") && !strings.Contains(k, "deny") {
			return o.OptionID, true
		}
	}
	return "", false
}

func toToolCall(t acp.ToolCall) ToolCall {
	return ToolCall{
		ToolCallID: t.ToolCallID,
		Name:       t.Name,
		Title:      t.Title,
		Kind:       t.Kind,
		Status:     t.Status,
		Content:    t.Content,
		RawInput:   t.RawInput,
		RawOutput:  t.RawOutput,
	}
}
