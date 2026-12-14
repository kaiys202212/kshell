package desktop

import (
	"errors"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/agenthook"
	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/chat"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/hub"
	"github.com/yangk/kshell/internal/launch"
	"github.com/yangk/kshell/internal/launcher"
	"github.com/yangk/kshell/internal/modelresolve"
	"github.com/yangk/kshell/internal/providers"
	"github.com/yangk/kshell/internal/terminal"
)

// newChatManager 用给定后端装配聊天管理器（initRealDeps 传 RealBackend，测试
// 注入桩）。Hub 投递回调在此接线：排队消息真正投递时改状态并补 ack 卡片。
// 各回调的出站事件经 emitChatOut 统一翻译：manager 侧新 ID 翻回前端持有的
// 原始 ID，重建后前端按旧 ID 索引的时间线/权限/退出状态才能继续收到。
//
// desktopAutoResumeDelay 是自动续跑的基准延迟（生产 2s，避免失败后立刻重发打断
// 用户阅读）；manager 在第 2 次续跑起按 5×base（10s）退避，并按 Retry-After 调整。
// 供测试缩短。
var desktopAutoResumeDelay = 2 * time.Second

func newChatManager(a *App, b chat.Backend) *chat.Manager {
	m := newChatManagerWith(a.emitChatOut, b, func() bool {
		return a.snapshot().Config.PermissionMode == config.PermissionModeBypass
	}, a.notifyDedupAllow, a.recordHubAgentMessage, a.originalChatID,
		func(chatID, reqID, desc string) { // 微信桥权限菜单联动
			if r := a.wxRuntime(); r != nil && r.HasBridge() {
				r.GetBridge().OpenPermissionMenu(chatID, reqID, desc)
			}
		})
	m.SetOnHubCallbacks(a.onHubQueued, a.onHubDelivered)
	m.SetAutoResume(true, desktopAutoResumeDelay, func() string { return applang.T("chat.auto_resume_prompt") })
	// 附件落盘缓存根目录：persistBlocks 按会话写入 <root>/<chatID>/，读回走
	// ReadChatAttachmentData（同前缀校验）。本函数只在 initRealDeps 持锁期间
	// 被调用，这里直读 a.opts（走 a.snapshot() 会重入 a.mu 死锁）。
	m.SetAttachmentsRoot(a.opts.ChatAttachmentsDir)
	// Open 完成且 agent 报告模型后补推一次模型视图：握手期前端拉 ListChatModels
	// 可能拿空（starting 状态竞态）。emitChatOut 自带 origID 翻译，与
	// chat:commands 等出站事件同一口径。
	m.SetOnModels(func(id string) {
		v, err := a.modelsView(id)
		if err != nil {
			return
		}
		a.emitChatOut("chat:models", map[string]any{"id": id, "models": v})
	})
	// agent 工具 API 的事件旁路：update/permission/exit 转发进 Feed，
	// 供 AgentAPI().Watch 订阅（不影响既有前端事件链路）。
	a.wireAgentFeed(m)
	return m
}

// newChatManagerWith 装配聊天管理器：时间线/权限/退出经 emit 转发给前端；
// autoAllow 非 nil 且返回真时，权限请求自动放行（不弹窗）。
// dedupe 为 chat 通知的放行判定（nil 表示不去重，测试用）：chat 通知不经
// handleAgentNotify，这里显式接入同一套去重器，防止同一条通知重复弹出。
// onAgent 非 nil 时在同一条通知放行后落 AgentHub 历史（nil 表示不记，测试用）。
// ACP 聊天不经过 hook 通道，turn 结束/出错/等权限在进程内已知，这里顺带
// 转成 notify:agent 通知（与 hook 通道同一 payload 结构、同一条气泡路径）。
// origID 把 manager 侧会话 ID 翻回前端持有的原始 ID（nil 为恒等，测试用）：
// 重建换 ID 后前端仍按旧 ID 索引，出站事件必须统一翻译（见 emitChatOut）。
// onWxPermission 非 nil 时权限请求同步转发给微信桥的命令层权限菜单
// （nil 安全：测试装配不传；desktop 装配传闭包，运行时内部再判桥是否存在）。
func newChatManagerWith(emit func(name string, data ...any), b chat.Backend, autoAllow func() bool, dedupe func(agenthook.Payload) bool, onAgent func(agenthook.Payload), origID func(string) string, onWxPermission func(chatID, reqID, desc string)) *chat.Manager {
	translate := func(id string) string {
		if origID == nil {
			return id
		}
		return origID(id)
	}
	var m *chat.Manager
	m = chat.NewManager(b,
		func(id string, u chat.Update) {
			emit("chat:update", map[string]any{"id": translate(id), "update": u})
			switch u.Type {
			case "turn_done":
				emitChatNotify(emit, m, id, turnEvent(u.StopReason), stopFallback(u.StopReason), dedupe, onAgent, origID)
			case "error":
				emitChatNotify(emit, m, id, "error", u.Text, dedupe, onAgent, origID)
			}
		},
		func(id string, r chat.PermissionRequest) {
			emit("chat:permission", map[string]any{"id": translate(id), "request": r})
			emitChatNotify(emit, m, id, "Notification", r.ToolCall.Title, dedupe, onAgent, origID)
			if onWxPermission != nil { // 微信桥权限菜单联动（nil 安全，测试装配不传）
				onWxPermission(translate(id), r.RequestID, r.ToolCall.Title)
			}
		},
		func(id string, code int, errMsg string) {
			emit("chat:exit", map[string]any{"id": translate(id), "exitCode": code, "error": errMsg})
		})
	m.SetAutoAllowPermission(autoAllow)
	// 技能列表不走 chat:update 时间线：单独推 chat:commands，前端存 store 供输入框补全。
	m.SetOnCommands(func(id string, cmds []chat.Command) {
		emit("chat:commands", map[string]any{"id": translate(id), "commands": cmds})
	})
	// 待发送队列同理：队列变化时推全量快照，前端镜像后展示/撤销。
	// onQueue 总在 manager 解锁后触发，emit 不会阻塞聊天主路径。
	m.SetOnQueue(func(id string, items []chat.QueueItem) {
		emit("chat:queue", map[string]any{"id": translate(id), "items": items})
	})
	// 通用配置项（mode/effort 等）变化：出站带别名翻译后的 ID，视图按内部 ID 取。
	m.SetOnConfig(func(id string) {
		emit("chat:config", map[string]any{"id": translate(id), "options": m.ConfigOptions(id)})
	})
	// elicitation 表单请求：同样翻译 ID 后推给前端弹窗。
	m.SetOnElicitation(func(id string, r chat.ElicitationRequest) {
		emit("chat:elicitation", map[string]any{"id": translate(id), "request": r})
	})
	// 状态变化走独立轻量通道：前端据此在丢失 turn_done 时也能回落 running。
	// 不走 chat:meta，避免每次状态切换触发标题更新钩子里的重扫。
	m.SetOnStatus(func(id, status string, seq int64) {
		emit("chat:status", map[string]any{"id": translate(id), "status": status, "seq": seq})
	})
	return m
}

// turnEvent 把 stopReason 归纳为通知事件 id：只有 end_turn/空 才算完成；
// cancelled 是用户主动取消（中性，不报错也不报完成）；其余
// （max_tokens / max_turn_requests / refusal / 未知值）是 agent 提前停止——
// 此前一律报「任务完成」，正是「任务没做完却停了且毫无提示」的根因。
func turnEvent(stop string) string {
	switch stop {
	case "", "end_turn":
		return "done"
	case "cancelled":
		return "cancelled"
	default:
		return "stopped"
	}
}

// stopFallback 把停止原因翻成前端 wire key（turn_stopped_reason|<原因>），
// 作为 stopped 事件 assistant 正文为空时的兜底文案：气泡至少说明「为什么停」，
// 而不是一条空卡片。done/cancelled 不需要兜底。
func stopFallback(stop string) string {
	if turnEvent(stop) != "stopped" || stop == "" {
		return ""
	}
	// 看门狗合成的原因不是协议值，前端停止原因表里没有对应项；给独立文案 key，
	// 避免通知气泡露出裸 "turn_timeout"。
	if stop == "turn_timeout" {
		return "ui.notify.turn_timeout"
	}
	return "ui.notify.turn_stopped_reason|" + stop
}

// lastAssistantText 取当前一轮（turn）assistant 回复的拼接正文。
// 回合边界 = turn_done：从尾部跳过本轮收尾的 turn_done，反向直到上一轮的
// turn_done（无则到头），区间内全部 assistant 分片按序拼接。不能按「最后一条
// assistant 的 MessageID 组」取——ACP 流里 thought/tool/plan 会切断连续分片
// （manager 换新合成 ID），同一回合常并发多条 assistant 消息，回复的前半部分
// 会分属更早的 MessageID 组，导致 Summary 从正文中间开始（真机证据：live.json
// 里 done 消息开头从句子中间开始）。也不能拿 user 当边界——本地投递与 agent
// 回显各有一条 user 分片，以最后一条 user 划界会把本轮正文截丢。thought 仍
// 不并入（思考过程非回复正文）。已知边界：maxHistory 截断把上一轮 turn_done
// 挤出窗口时，start 扫到窗口头会把窗口内更早轮次一并拼入——截断本身即丢
// 上下文降级场景，接受。返回空串表示尚无回复；全文不截断，供
// AgentHub / 微信镜像完整展示。
func lastAssistantText(h []chat.Update) string {
	n := len(h)
	i := n
	for i > 0 && h[i-1].Type == "turn_done" {
		i-- // 跳过本轮收尾的 turn_done
	}
	start := i
	for start > 0 && h[start-1].Type != "turn_done" {
		start--
	}
	var b strings.Builder
	for _, u := range h[start:i] {
		if u.Type == "assistant" {
			b.WriteString(u.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// emitChatNotify 把一条聊天侧事件转成 agent 通知气泡 payload。
// 归因字段（key/tool/workspace）从 manager 反查；会话已关闭时静默跳过；
// done 与 stopped 事件携带最后一轮 assistant 回复正文（放入 Summary），供汇总窗
// 直接展示——stopped（max_tokens/refusal 等提前停止）此前不回填，AgentHub 落
// 空气泡（正文只有事件语义，用户看不到 agent 实际说了什么）；正文仍为空时
// 回退停止原因 wire key，保证气泡至少说明「为什么停」。
// allow 非 nil 且返回 false（窗口内重复）时同样跳过。注意被吞的只是通知气泡：
// 权限请求本身仍经 chat:permission 推给前端弹窗，不影响交互。
// onAgent 非 nil 时在放行后落 AgentHub 历史（与 hook 通道共用同一写入路径）。
// 回调总在 Manager 锁外执行，Get 取锁安全。
// chatID 翻回原始 ID（前端归因空间），与出站事件同一口径；origID 为 nil 时恒等
// （测试装配不关心别名链）。
func emitChatNotify(emit func(name string, data ...any), m *chat.Manager, id, event, summary string, allow func(agenthook.Payload) bool, onAgent func(agenthook.Payload), origID func(string) string) {
	if m == nil {
		return
	}
	info, ok := m.Get(id)
	if !ok || info.Key == "" {
		return
	}
	if (event == "done" || event == "stopped") && summary == "" {
		// 优先取会话累计的本回合正文：maxHistory 窗口驱逐把长回合开头挤出
		// history 时，按回合边界扫描会缺头；turnText 全量留底不受影响。
		// 重放/旧会话（turnText 为空）回退按回合边界扫描。
		summary = m.TurnText(id)
		if summary == "" {
			summary = lastAssistantText(m.History(id))
		}
	}
	if summary == "" && event == "stopped" {
		summary = "ui.notify.turn_stopped_reason"
	}
	chatID := info.ID
	if origID != nil {
		chatID = origID(info.ID)
	}
	p := agenthook.Payload{
		Tool:      info.ToolID,
		Event:     event,
		TermKey:   info.Key,
		Workspace: info.Workspace,
		Summary:   summary,
		Ts:        time.Now().UnixNano(),
		ChatID:    chatID,
	}
	if allow != nil && !allow(p) {
		return
	}
	emit("notify:agent", p)
	if onAgent != nil {
		onAgent(p)
	}
}

func (a *App) chats() *chat.Manager { return a.snapshot().Chats }

// emitChatOut 是聊天事件的统一出站口：把 manager 给的会话 ID 翻回前端持有的
// 最原始 ID（别名链头）再推送。重建换 ID 后前端页签/hub 归因仍按旧 ID 索引，
// 不翻译的话 chat:update/permission/exit 会指向一个前端不认识的新 ID，
// 回复不可见、running 状态永远回不到 ready。新会话（从未重建过）零开销。
// payload 必须是单参数 map 且含 "id" 键（newChatManagerWith 的约定）。
func (a *App) emitChatOut(name string, data ...any) {
	if len(data) == 1 {
		if m, ok := data[0].(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				id = a.originalChatID(id)
				m["id"] = id
				switch name {
				case "chat:update":
					if u, ok := m["update"].(chat.Update); ok {
						a.chatBatcher().push(id, u)
						return
					}
				case "chat:exit":
					// 先把在途文本刷给前端，再推退出终态，避免最后几个分片迟到。
					a.chatBatcher().flush(id)
				}
			}
		}
	}
	a.Emit(name, data...)
}

// chatBatcher 懒创建出站合批器：emit 只走底层 Emit，避免递归经过本函数。
func (a *App) chatBatcher() *chatUpdateBatcher {
	a.chatUpdatesOnce.Do(func() {
		a.chatUpdates = newChatUpdateBatcher(chatUpdateBatchInterval, func(id string, u chat.Update) {
			a.Emit("chat:update", map[string]any{"id": id, "update": u})
		})
	})
	return a.chatUpdates
}

// OpenedSession 是统一打开结果：Kind 为 "chat" 或 "terminal"。
type OpenedSession struct {
	Kind     string         `json:"Kind"`
	Chat     *chat.Info     `json:"Chat,omitempty"`
	Terminal *terminal.Info `json:"Terminal,omitempty"`
	Fallback string         `json:"Fallback,omitempty"`
}

// preferACP 是否按配置偏好走 ACP 路径（仅 session_mode=acp）。
func (a *App) preferACP() bool {
	return a.snapshot().Config.SessionMode == config.SessionModeACP
}

// errSessionACPOnly 是 ACPOnly 会话激活失败的稳定错误 key：这类会话仅能以
// ACP（聊天面板）打开，任何终端路径都被拒绝。
var errSessionACPOnly = errors.New("err.session.acp_only")

// shouldBlockTerminalFallback 判断该会话是否禁止回退终端激活。ACPOnly 会话
// （如 Cursor acp-sessions 来源，TUI chats 库里没有对应记录）TUI resume 会
// 静默起全新会话、上下文全丢，ACP 失败必须显式报错而不是降级终端。
// 抽成独立函数便于表驱动单测（不必为路由判断硬搭 Wails 环境）。
func shouldBlockTerminalFallback(s providers.Session) bool {
	return s.ACPOnly
}

// acpOnlyErr 统一 ACPOnly 拦截分支的返回错误：有触发 fallback 的原始错误时
// 原样透传（保留具体原因），否则退回稳定 key err.session.acp_only。
func acpOnlyErr(err error) error {
	if err != nil {
		return err
	}
	return errSessionACPOnly
}

// OpenSession 恢复历史会话：偏好 ACP 且可用时走聊天，否则终端。
// ACPOnly 会话不受会话模式偏好影响，一律走 ACP（终端 resume 会静默丢上下文）。
func (a *App) OpenSession(sessionID string) (OpenedSession, error) {
	if !a.preferACP() {
		if s, _, ok := a.sessionByIDReady(sessionID); ok && shouldBlockTerminalFallback(s) {
			return a.openSessionACP(sessionID, true)
		}
		return a.fallbackTerminalSession(sessionID, "")
	}
	return a.openSessionACP(sessionID, true)
}

// OpenSessionACP 显式以 ACP 打开历史会话（忽略会话模式偏好）。
func (a *App) OpenSessionACP(sessionID string) (OpenedSession, error) {
	return a.openSessionACP(sessionID, false)
}

func (a *App) openSessionACP(sessionID string, allowFallback bool) (OpenedSession, error) {
	a.ensureSessionHooks()
	// 规则2：桌面端终端页签在册时禁止抢拉 ACP（与 AgentHub / wxExecutor 同口径）。
	if a.terminalSessionIDs()[sessionID] {
		return OpenedSession{}, errors.New("err.hub.terminal_active")
	}
	s, tools, ok := a.sessionByIDReady(sessionID)
	if !ok {
		return OpenedSession{}, errSessionNotFound
	}
	// ACPOnly 会话绝不能回退终端：TUI resume 会静默起全新会话丢上下文。
	// allowFallback 为假时本就不回退，无需特判。
	blockTerminal := allowFallback && shouldBlockTerminalFallback(s)
	o := a.snapshot()
	if m := o.Chats; m != nil {
		l, launchErr := launch.ForSessionACP(o.Providers, tools, s, a.modelOptionsForSession(s), a.permissionOptions())
		if launchErr != nil {
			if blockTerminal {
				return OpenedSession{}, acpOnlyErr(launchErr)
			}
			if allowFallback {
				return a.fallbackTerminalSession(sessionID, "")
			}
			return OpenedSession{}, launchErr
		}
		info, err := openChat(m, "session:"+sessionID, chat.Info{
			Kind:      chat.KindSession,
			SessionID: s.ID,
			Workspace: s.Workspace,
			Title:     s.Title,
			ToolID:    s.ToolID,
		}, l, s.ID)
		if err == nil {
			a.emitChatMeta(info)
			// 按工具恢复上次真实模型：claude 解析 JSONL 尾部；opencode 查
			// kshell state 记忆（不在列表则静默跳过）。
			a.restoreSessionModel(info.ID, s.ToolID, s.ID, s.Path)
			return OpenedSession{Kind: "chat", Chat: &info}, nil
		}
		if blockTerminal {
			return OpenedSession{}, acpOnlyErr(err)
		}
		if allowFallback {
			return a.fallbackTerminalSession(sessionID, err.Error())
		}
		return OpenedSession{}, err
	}
	// 聊天管理器未就绪：偏好路径回退终端，显式路径报未就绪。
	if blockTerminal {
		return OpenedSession{}, acpOnlyErr(nil)
	}
	if allowFallback {
		return a.fallbackTerminalSession(sessionID, "")
	}
	return OpenedSession{}, errNotReady
}

// OpenWorkspace 在工作区新建会话：偏好 ACP 且可用时走聊天，否则终端。
func (a *App) OpenWorkspace(wsID, toolID string) (OpenedSession, error) {
	if !a.preferACP() {
		// 终端模式同样以 ⚙ 默认工具为默认值（显式 toolID 优先）。
		return a.fallbackTerminalWorkspace(wsID, a.resolveCreateToolID(toolID, false), "")
	}
	return a.openWorkspaceACP(wsID, toolID, "", true)
}

// OpenWorkspaceACP 显式以 ACP 新建会话（忽略会话模式偏好）。
// modelID 非空时仅本次创建注入该模型（Claude 经 settings ANTHROPIC_MODEL）；
// 空串 = 不注入模型名（no-default-model：由 agent 自身默认决定）。
func (a *App) OpenWorkspaceACP(wsID, toolID, modelID string) (OpenedSession, error) {
	return a.openWorkspaceACP(wsID, toolID, modelID, false)
}

func (a *App) openWorkspaceACP(wsID, toolID, modelID string, allowFallback bool) (OpenedSession, error) {
	a.ensureSessionHooks()
	ws, tools, ok := a.workspaceByIDReady(wsID)
	if !ok {
		return OpenedSession{}, errWorkspaceNotFound
	}
	o := a.snapshot()
	// 空 toolID/modelID 统一取 AgentHub ⚙ 默认设置（唯一权威）；解析器在默认
	// 设置未配置/不可用时显式回落首个已安装 ACP 工具并打日志。解析出的工具
	// 必须回填 ToolID：ForWorkspaceACP 内部自选不落痕，ChatInfo.ToolID 留空
	// 会让 hub 归因丢工具身份，前端 replyState 判成非 ACP 工具，AgentHub 整
	// 会话误标「永久只读」。解析不出（无已安装工具）保持原样，让
	// ForWorkspaceACP 自己报错。
	toolID = a.resolveCreateToolID(toolID, true)
	modelID = a.resolveCreateModelID(toolID, modelID)
	// opencode 的 ACP launch 不接受模型参数（原生 provider 注入由 agentsync 完成），
	// 未显式给模型时沿用上次 opencode 模型 / 默认设置，建会话后再 SetModel。
	createModel := a.effectiveOpenCodeCreateModel(toolID, modelID)
	if m := o.Chats; m != nil {
		if l, err := launch.ForWorkspaceACP(o.Providers, tools, ws, toolID, a.modelOptionsForCreate(toolID, createModel), a.permissionOptions()); err == nil {
			// newInfo 每次调用新建：openChat 会把 Manager 侧 ID 写回入参副本，
			// 重试必须用干净的一份额度，不能带上首次失败留下的痕迹。
			newInfo := func() chat.Info {
				return chat.Info{
					Kind:            chat.KindNew,
					Workspace:       ws.Path,
					Title:           workspaceTerminalTitle(o.Providers, tools, ws, toolID),
					ToolID:          toolID,
					KnownSessionIDs: a.knownSessionIDs(),
				}
			}
			info, err := openChat(m, "new:"+nextChatSeq(), newInfo(), l, "")
			// 握手超时不代表会话没建起来：cursor 的 session/new 会因 MCP 初始化
			// 变慢（实测 156~202s）。重试一次，仍失败才降级，避免白丢上下文。
			if err != nil && isHandshakeTimeout(err) {
				info, err = openChat(m, "new:"+nextChatSeq(), newInfo(), l, "")
			}
			if err == nil {
				// 先让前端登记会话再落欢迎词：欢迎卡一旦可见，快捷操作就能解析到目标。
				a.emitChatMeta(info)
				// 建后落模型（所有 ACP 工具通用）：否则停在 agent 自身默认
				//（如 codebuddy 的 settings.json 内置模型）。失败降级静默，
				// 不得挡用户继续对话。
				a.applyCreateModel(info.ID, toolID, createModel)
				a.recordHubWelcome(info)
				return OpenedSession{Kind: "chat", Chat: &info}, nil
			}
			if allowFallback {
				return a.fallbackTerminalWorkspace(wsID, toolID, err.Error())
			}
			return OpenedSession{}, err
		} else if !allowFallback {
			return OpenedSession{}, err
		} else if errors.Is(err, launch.ErrNotLoggedIn) {
			// 未登录被新建 ACP 门禁拒绝：偏好路径不算错误，静默降级终端并把
			// wire key 带进 Fallback 供前端提示「未登录已降级，去登录」；
			// 显式 ACP 路径已在上一分支原样报错。其余错误维持原行为
			//（落到下方 fallbackTerminalWorkspace，reason 仍为空）。
			return a.fallbackTerminalWorkspace(wsID, toolID, launch.ErrNotLoggedIn.Error())
		}
	} else if !allowFallback {
		return OpenedSession{}, errNotReady
	}
	if allowFallback {
		return a.fallbackTerminalWorkspace(wsID, toolID, "")
	}
	return OpenedSession{}, errNotReady
}

// effectiveOpenCodeCreateModel 为新建 opencode ACP 会话补默认模型：
// 显式 modelID 原样返回；否则默认设置（AgentHub.DefaultTool=opencode 时的
// DefaultModel）优先，其次全局「上次 opencode 模型」，都没有返回空
//（保持 agent 自身默认）。非 opencode 工具原样返回。
func (a *App) effectiveOpenCodeCreateModel(toolID, modelID string) string {
	if toolID != "opencode" || strings.TrimSpace(modelID) != "" {
		return modelID
	}
	cfg := a.snapshot().Config.AgentHub
	if cfg.DefaultTool == "opencode" {
		if m := strings.TrimSpace(cfg.DefaultModel); m != "" {
			return m
		}
	}
	return a.lastOpenCodeModel()
}

// applyOpenCodeCreateModel 在 opencode 会话建好后把创建模型落到 agent：
// 下拉侧裸名 / "kshell:<platID>:<model>" 需解析成原生 ID（"kshell-<platID>/<model>"
// 或内建 provider 条目），否则 OpenCode 报 -32602。成功后记录全局上次模型并推
// chat:models；失败静默，不挡会话激活。
func (a *App) applyOpenCodeCreateModel(chatID, modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	m := a.chats()
	if m == nil {
		return
	}
	info, ok := m.Get(chatID)
	if !ok || info.ToolID != "opencode" {
		return
	}
	platID, model, hasPrefix := modelresolve.SplitKshellModelID(modelID)
	if !hasPrefix {
		model = modelID
	}
	target := a.resolveOpenCodeModelID(chatID, platID, model)
	if err := m.SetModel(chatID, target); err != nil {
		return
	}
	a.recordOpenCodeSessionModel(info.SessionID, target)
	a.recordOpenCodeLastModel(target)
	if view, err := a.modelsView(chatID); err == nil {
		a.emitChatOut("chat:models", map[string]any{"id": chatID, "models": view})
	}
}

// applyCreateModel 新建会话后把创建模型落到 agent（对所有 ACP 工具通用）：
//   - opencode：沿用 applyOpenCodeCreateModel（原生 ID 解析 + state 记忆 +
//     chat:models 推送），行为不变；
//   - 其他工具：在 agent 自报可用列表中解析目标（createModelTarget）。未命中
//     （平台/模型配置已改不存在）或 SetModel 失败一律降级——记日志后跳过，
//     会话保持 agent 自身默认，不挡用户继续对话；成功后推 chat:models 对齐
//     前端 Current。
func (a *App) applyCreateModel(chatID, toolID, modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	if toolID == "opencode" {
		a.applyOpenCodeCreateModel(chatID, modelID)
		return
	}
	// claude 内置别名（default/sonnet/…）不是具体模型：下发会被字面透传网关
	//（400）。防御性拦截——配置侧已归一，这里兜底非配置来源的漏网。
	if toolID == "claude" && providers.IsClaudeUnpinnableModel(modelID) {
		return
	}
	m := a.chats()
	if m == nil {
		return
	}
	resolved, _ := a.resolveChatID(chatID)
	av, ok := m.Models(resolved)
	if !ok {
		av = chat.ModelsView{Models: []chat.ModelView{}}
	}
	if modelresolve.ModelIDLooseEqual(modelID, av.Current) {
		return // 已在目标模型上，无需切换
	}
	target := createModelTarget(modelID, av.Models, av.Current)
	if target == "" {
		log.Printf("agenthub 创建模型 %q 不在 %s 可用列表，降级为 agent 默认", modelID, toolID)
		return
	}
	if err := m.SetModel(resolved, target); err != nil {
		log.Printf("agenthub 创建模型 %q 对齐失败，降级为 agent 默认: %v", target, err)
		return
	}
	if view, err := a.modelsView(resolved); err == nil {
		a.emitChatOut("chat:models", map[string]any{"id": chatID, "models": view})
	}
}

// createModelTarget 在 agent 自报可用列表中解析创建模型的可下发 ID：
// 先走 resolveRestoreModelID（kshell 前缀剥名 + 点号连字符宽松，命中返回
// 剥名后的可下发 ID），未中再按尾段裸名匹配——agent 侧注入条目常带命名空间
// 前缀（如 codebuddy 的 "custom-local:<m>"），配置侧存裸名，命中返回 agent
// 上报的完整 ID（canonical 形态，Current 回报才能精确对齐）。都不中返回 ""
//（调用方降级）。
func createModelTarget(modelID string, models []chat.ModelView, current string) string {
	// claude 别名/裸名一律不回放：SetModel 对它无效，且会被字面下发网关（400）。
	// resolveRestoreModelID 内已有该判定，但下面的 tailBareID 尾段匹配会绕过它，
	// 故在统一出口再拦一次，保证任何候选形态都守得住这条不变量。
	if providers.IsClaudeUnpinnableModel(modelID) {
		return ""
	}
	if target := resolveRestoreModelID(modelID, models, current); target != "" {
		return target
	}
	for _, mo := range models {
		tail := tailBareID(mo.ID)
		if tail == "" || !modelresolve.ModelIDLooseEqual(tail, modelID) {
			continue
		}
		if modelresolve.ModelIDLooseEqual(mo.ID, current) || modelresolve.ModelIDLooseEqual(tail, current) {
			return "" // 已是当前模型，无需切换
		}
		return mo.ID
	}
	return ""
}

// tailBareID 取 id 最后一个 ':' 或 '/' 之后的裸名；无分隔（纯裸名）返回 ""。
func tailBareID(id string) string {
	i := strings.LastIndexAny(id, ":/")
	if i < 0 || i+1 >= len(id) {
		return ""
	}
	return id[i+1:]
}

func openChat(m *chat.Manager, key string, info chat.Info, l providers.Launch, sessionID string) (chat.Info, error) {
	spec, err := launcher.Build(l)
	if err != nil {
		return chat.Info{}, err
	}
	return m.Open(key, info, chat.Spec{Path: spec.Path, Args: spec.Args, Dir: spec.Dir, Env: spec.Env, ACPSettingsJSON: l.ACPSettingsJSON}, sessionID)
}

func (a *App) fallbackTerminalSession(sessionID, reason string) (OpenedSession, error) {
	info, err := a.OpenSessionTerminal(sessionID, 0, 0)
	if err != nil {
		return OpenedSession{}, err
	}
	return OpenedSession{Kind: "terminal", Terminal: &info, Fallback: reason}, nil
}

func (a *App) fallbackTerminalWorkspace(wsID, toolID, reason string) (OpenedSession, error) {
	info, err := a.OpenWorkspaceTerminal(wsID, toolID, 0, 0)
	if err != nil {
		return OpenedSession{}, err
	}
	return OpenedSession{Kind: "terminal", Terminal: &info, Fallback: reason}, nil
}

// SendChatPrompt 向指定聊天会话发起一轮用户输入。
// 发送成功后落盘 Hub 用户消息（忙时标记 queued 可撤回），并落一条模拟 agent
// 确认卡片（入队 → ack_queued；立即投递的「已送达」ack 由 onHubDelivered 补）。
// 入口先按别名链把旧 ID 解析到最新：重建过的会话前端仍持旧 ID 也能继续发送；
// 已退出时自动重建（ensureChatAlive）。
func (a *App) SendChatPrompt(id, text string) (err error) {
	return a.sendChatPromptVia(id, text, false)
}

// sendChatPromptVia 是纯文本发送的公共实现：viaHub 标记管理者代发（agentapi
// send 工具路径），落盘的 hub user 消息据此带 ViaHub，前端打「代发」标签。
func (a *App) sendChatPromptVia(id, text string, viaHub bool) (err error) {
	// 成功投递即视为用户已转向另一条消息：AgentHub 的待选暂存正文失效，
	// 否则之后的纯数字可能把旧正文发给错误会话。失败时保留待选，便于重试。
	defer func() {
		if err == nil {
			a.clearHubPendingPick()
		}
	}()
	// #f 直投指令（follow 最新 agent 会话）：先于工具化路由解析，不走意图
	// 识别，也不依赖模型配置；目标已退出时经 ensureChatAlive 按快照重建。
	if rest, ok := parseFollowPrompt(text); ok {
		// 就绪检查放在 #f 参数校验之前：保持与抽取公共前置前的错误优先级一致
		//（manager 未就绪时先报 errNotReady，而非 errHubFollowEmpty/None）。
		if err := a.ensureSendReady(); err != nil {
			return err
		}
		if rest == "" {
			return errHubFollowEmpty
		}
		target := a.latestAgentChatID()
		if target == "" {
			return errHubFollowNone
		}
		sendID, err := a.prepareSendTarget(target)
		if err != nil {
			return err
		}
		// #f 会剥掉指令前缀后投递，剥出的正文同样可能是一条 /model 指令
		//（`#f /model claude`），必须与其它入口一致地过守卫。
		if err := a.guardModelSlash(sendID, rest); err != nil {
			return err
		}
		blocks := []acp.ContentBlock{{Type: "text", Text: rest}}
		return a.sendAndRecord(sendID, blocks, rest, false)
	}
	sendID, err := a.prepareSendTarget(id)
	if err != nil {
		return err
	}
	// /model 指令守卫：claude 的 ACP 会话里，CLI 无法解析的模型名会被字面
	// 发给网关（400）；而 ANTHROPIC_MODEL 钉死又会让会话内切换失效，用户
	// 切回也无法自愈。投递前拦掉此类值，引导走下拉选择。
	if err := a.guardModelSlash(sendID, text); err != nil {
		return err
	}
	blocks := []acp.ContentBlock{{Type: "text", Text: text}}
	// 目标已由调用方精确指定（Hub @目标 / 编号选择 / 引用回复）：直接投递，
	// 不再经任何模型分发。AgentHub 的智能路由只服务「无目标自由文本」
	// （HubSmartSend），一旦拿到确定目标就必须立刻送到，否则用户消息要等
	// 一整轮 LLM 往返才出现在时间线，且模型可能把消息转投到别的会话。
	return a.sendAndRecord(sendID, blocks, text, viaHub)
}

// guardModelSlash 是 /model 指令守卫的公共实现：claude 会话里 CLI 无法解析的
// 模型名会被字面发给网关（400）。三条发送入口（Hub 路由 / ACP 直投 / 附件）
// 都必须在投递前调用它，否则从 ACP 窗口输入 `/model claude` 仍会打穿。
//
// 只对 claude 工具生效：其它工具的别名语义各不相同（如 cursor 的 default[]）。
// resolvedID 必须是 Manager 侧在册 ID（sendID），以便取到真实 ToolID。
func (a *App) guardModelSlash(resolvedID, text string) error {
	arg, isCmd := parseModelSlash(text)
	if !isCmd {
		return nil
	}
	m := a.chats()
	if m == nil {
		return nil
	}
	if info, ok := m.Get(resolvedID); !ok || info.ToolID != "claude" {
		return nil
	}
	return checkModelSlash(arg, a.snapshot().Config.Model)
}

// prepareSendTarget 是纯文本发送入口的公共前置：确保会话钩子已装、manager 就绪，
// 再把前端持有的（可能已过期的）会话 ID 解析到最新并按需重建，返回可直接投递的 ID。
func (a *App) prepareSendTarget(id string) (string, error) {
	if err := a.ensureSendReady(); err != nil {
		return "", err
	}
	resolved, _ := a.resolveChatID(id)
	return a.ensureChatAlive(resolved)
}

// ensureSendReady 是发送链的就绪检查：装会话钩子（幂等）+ manager 必须已装配。
func (a *App) ensureSendReady() error {
	a.ensureSessionHooks()
	if a.chats() == nil {
		return errNotReady
	}
	return nil
}

// SendChatPromptDirect 是 ACP 窗口的直投入口：与 SendChatPrompt 共用别名解析、
// 会话重建与 Hub 落盘，但不经过 AgentHub 工具化路由，也不解析 #f 指令——
// ACP 窗口已明确目标会话，消息必须立即投递，不能被 LLM 分发阻塞（曾导致
// 用户消息延迟数十秒才出现在时间线）。
//
// 边界说明：直投同样不打乱 AgentHub 的在途工具会话（hubtools 的 session/pending
// 只在 SendChatPrompt 的新输入到来时整体替换），因此 AgentHub 里已挂起的写操作
// 确认卡仍可被确认——这是有意的：两个入口各自维护自己的在途状态，互不劫持。
// 纯空白文本视为无操作（前端已拦截空串，绑定层再兜一层）。
func (a *App) SendChatPromptDirect(id, text string) (err error) {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	// 同 SendChatPrompt：成功直投同样让待选暂存正文失效。
	defer func() {
		if err == nil {
			a.clearHubPendingPick()
		}
	}()
	sendID, err := a.prepareSendTarget(id)
	if err != nil {
		return err
	}
	// ACP 窗口主路径也必须过守卫：用户在聊天框输入 `/model claude` 走的是这里。
	if err := a.guardModelSlash(sendID, text); err != nil {
		return err
	}
	blocks := []acp.ContentBlock{{Type: "text", Text: text}}
	return a.sendAndRecord(sendID, blocks, text, false)
}

// parseFollowPrompt 解析 #f 直投指令：输入整串为 "#f" 时返回空消息体；
// "#f <消息>" 返回消息体。其余输入不是指令（false）。
func parseFollowPrompt(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "#f" {
		return "", true
	}
	if rest, ok := strings.CutPrefix(t, "#f "); ok {
		return strings.TrimSpace(rest), true
	}
	return "", false
}

// latestAgentChatID 返回 hub store 最近一条纯文本 agent 消息归属的会话 ID，
// 没有时返回空串。#f 直投的目标来源。
func (a *App) latestAgentChatID() string {
	store := a.snapshot().HubStore
	if store == nil {
		return ""
	}
	list := store.List()
	for i := len(list) - 1; i >= 0; i-- {
		if mm := list[i]; mm.Kind == "agent" && mm.Event == "" && mm.ChatID != "" && mm.Text != "" {
			return mm.ChatID
		}
	}
	return ""
}

// ChatBlock 是前端发来的多形态内容块（扁平结构）：text 用 Text；
// image 用 Data(base64)+MimeType；resource_link 用 URI+Name；
// resource（粘贴的小文件内容）用 URI+MimeType+Data。
type ChatBlock struct {
	Type     string `json:"Type"`
	Text     string `json:"Text,omitempty"`
	Data     string `json:"Data,omitempty"`
	MimeType string `json:"MimeType,omitempty"`
	URI      string `json:"URI,omitempty"`
	Name     string `json:"Name,omitempty"`
}

// chatBlockToACP 转成协议层内容块；resource 形态组装内嵌资源体。
func chatBlockToACP(b ChatBlock) acp.ContentBlock {
	out := acp.ContentBlock{Type: b.Type, Text: b.Text, Data: b.Data, MimeType: b.MimeType, URI: b.URI, Name: b.Name}
	if b.Type == "resource" {
		out.Resource = &acp.ResourceContents{URI: b.URI, MimeType: b.MimeType, Blob: b.Data, Text: b.Text}
		out.Data = "" // resource 的内容放 Resource 内，避免顶层重复序列化
		out.URI = ""
		out.Name = ""
	}
	return out
}

func chatBlocksToACP(blocks []ChatBlock) []acp.ContentBlock {
	out := make([]acp.ContentBlock, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, chatBlockToACP(b))
	}
	return out
}

// SendChatPromptBlocks 向指定聊天发起一轮多形态内容块输入（文本 + 附件）。
// 入口别名解析与重建同 SendChatPrompt（共用 prepareSendTarget，避免多处口径漂移）。
func (a *App) SendChatPromptBlocks(id string, blocks []ChatBlock) (err error) {
	if err := a.ensureSendReady(); err != nil {
		return err
	}
	if len(blocks) == 0 {
		return nil
	}
	// 同 SendChatPrompt：附件投递成功同样让待选暂存正文失效。
	defer func() {
		if err == nil {
			a.clearHubPendingPick()
		}
	}()
	sendID, err := a.prepareSendTarget(id)
	if err != nil {
		return err
	}
	// 附件路径同样可能是整串 `/model <x>`（纯文本块 + 附件），一并守卫。
	if err := a.guardModelSlash(sendID, hubTextFromBlocks(blocks)); err != nil {
		return err
	}
	acpBlocks := chatBlocksToACP(blocks)
	return a.sendAndRecord(sendID, acpBlocks, hubTextFromBlocks(blocks), false)
}

// sendAndRecord 统一发送与 Hub 落盘：预留消息 ID → 先落 user 消息（queued 状态，
// 保证投递回调触发时消息已在 store，ack 归因能反查到）→ 再投递（忙时入队）。
// 空闲投递 / 竞态入队两条路径的状态修正与 ack 卡片都由 onHubDelivered / onHubQueued
// 回调统一处理，这里不再区分 queued 与否，避免回调先于落盘的竞态。
// hubText 为空时（纯附件）不落 Hub 消息，也不预留 ID。
// viaHub 标记管理者代发（agentapi send 工具路径），hub 消息与聊天时间线
// user 更新均带 ViaHub（前端打「代发」标签）；聊天页普通发送不打标。
func (a *App) sendAndRecord(chatID string, blocks []acp.ContentBlock, hubText string, viaHub bool) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	hubID := ""
	if store := a.snapshot().HubStore; store != nil && hubText != "" {
		hubID = strconv.FormatInt(store.ReserveID(), 10)
		a.recordHubUserMessageStatus(chatID, hubText, hubID, hub.StatusQueued, viaHub)
	}
	queued, err := m.PromptBlocksHub(chatID, blocks, hubID, viaHub)
	if err != nil {
		return err
	}
	if queued && hubID != "" {
		// 忙分支入队不触发 onHubQueued 回调（回调只覆盖 deliverTurn 竞态兜底），
		// 这里的 ack 由返回值直接落；竞态兜底路径的 ack 由回调补。
		a.recordHubAck(hubID, "ui.hub.ack_queued")
	}
	return nil
}

// hubTextFromBlocks 拼接内容块里的文本作为 Hub 用户消息正文（附件只记文本部分）。
func hubTextFromBlocks(blocks []ChatBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// ListChatQueue 返回会话当前待投递队列快照（输入框上方展示与撤销）。
// 入口别名解析：重建后前端持旧 ID 也能查到新会话的队列。
func (a *App) ListChatQueue(id string) []chat.QueueItem {
	m := a.chats()
	if m == nil {
		return []chat.QueueItem{}
	}
	resolved, _ := a.resolveChatID(id)
	return m.Queue(resolved)
}

// RemoveChatQueued 撤销一条待投递消息（真移除，agent 收不到）。
// Hub 来源条目同步把原消息标记为 recalled；本地条目只出队。
// 条目已投递/已被撤销时返回 err.chat.queue_gone。
func (a *App) RemoveChatQueued(id, itemID string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	hubMsgID, err := m.RemoveQueued(resolved, itemID)
	if err != nil {
		return err
	}
	if hubMsgID != "" {
		a.markHubRecalled(hubMsgID)
	}
	return nil
}

// ListChatModels 返回会话的可用模型视图；实现与 chat:models 推送共用 modelsView。
func (a *App) ListChatModels(id string) (chat.ModelsView, error) {
	return a.modelsView(id)
}

// modelsView 取某会话的合并模型视图；agent 未报告时返回空切片视图
// （nil 会序列化成 null，前端 models.Models.find 会抛 TypeError 白屏）。
// ListChatModels 与 chat:models 推送共用。入口别名解析：重建后前端持旧 ID
// 也能查到新会话。仅多 provider 注入通道的工具（opencode/codebuddy）会把
// kshell 配置的平台模型并入 agent 自报列表（单平台裸名、多平台加前缀追加，
// 去重，详见 mergeConfigModels）。
// Claude / Cursor 单 provider（单端点单凭证）：跳过合并，只回 agent 自报列表。
func (a *App) modelsView(id string) (chat.ModelsView, error) {
	m := a.chats()
	if m == nil {
		return chat.ModelsView{}, errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	v, ok := m.Models(resolved)
	if !ok {
		v = chat.ModelsView{Models: []chat.ModelView{}}
	}
	info, _ := m.Get(resolved)
	if !mergesKshellPlatformModels(info.ToolID) {
		return v, nil
	}
	return a.mergeConfigModels(v, info.ToolID), nil
}

// mergesKshellPlatformModels 报告该工具 ACP 会话是否合并 kshell 平台模型。
// 仅多 provider 注入通道的工具需要：opencode（原生 provider 注入）、
// codebuddy（models.json 条目注入），选中即可用。Claude 单 provider——官方
// 语义为单会话单 ANTHROPIC_BASE_URL + 单凭证，模型键只是别名钉选（2026-11-12
// 官方文档核实，用户决策）；其平台模型经由 4 个槽位映射成内置别名，下拉不再
// 另列平台条目。Cursor 同理不走注入通道。
func mergesKshellPlatformModels(toolID string) bool {
	return toolID == "opencode" || toolID == "codebuddy"
}

// platformModelDisplayName 生成平台模型的展示名：有平台名则「平台名: 模型」，
// 仅用于 UI/微信菜单；不得写入模型 ID 或下发给 SetModel。
func platformModelDisplayName(platName, model string) string {
	platName = strings.TrimSpace(platName)
	if platName == "" {
		return model
	}
	return platName + ": " + model
}

// mergeConfigModels 把 kshell 配置的模型列表并入 agent 上报视图。
// 仅多 provider 注入通道的工具（opencode/codebuddy）参与合并——门控与内容都
// 跟随按工具定制同步（ToolSync）：未启用的工具注入通道已被 agentsync 关掉
// （只清不建），下拉再并平台模型就是选了也走不通的假选项。claude/cursor
// 单 provider，原样返回输入视图（claude 平台模型经 4 槽位映射为内置别名）。
// 各工具内容口径与注入物一致：
//   - opencode：各平台勾选集；单平台保持裸名 ID（向后兼容旧保存的 modelId），
//     多平台加 "kshell:<platID>:<model>"。opencode 额外按原生 ID 尾段判重：
//     其自报列表已含注入 provider 的 "kshell-<platID>/<model>" 条目，配置裸名
//     副本会造成下拉重复，命中即跳过。
//   - codebuddy：默认平台勾选集（裸 mid，与 models.json 注入条目一致）。
//     不做按 ID 判重：其内置 id 与平台裸 mid 撞名，判重会把平台副本挤出下拉；
//     防重复交给展示名判重（注入条目上报名 "<plat>: <m>" 与配置副本同名）。
//
// Name 一律带平台展示前缀（仅展示）。不改写 Current：当前模型以 agent 上报为准。
func (a *App) mergeConfigModels(v chat.ModelsView, toolID string) chat.ModelsView {
	cfg := a.snapshot().Config.Model
	if !cfg.Enabled || len(cfg.Platforms) == 0 {
		return v
	}
	if !cfg.ToolSync.Enabled[toolID] {
		return v
	}
	seen := make(map[string]bool, len(v.Models))
	seenName := make(map[string]bool, len(v.Models))
	nativeTail := map[string]bool{} // 原生条目尾段(model, '.' 归一 '-') 是否存在
	for _, mo := range v.Models {
		seen[mo.ID] = true
		if mo.Name != "" {
			seenName[mo.Name] = true
		}
		if i := strings.LastIndex(mo.ID, "/"); i >= 0 {
			nativeTail[strings.ReplaceAll(mo.ID[i+1:], ".", "-")] = true
		}
	}
	dedupeNative := toolID == "opencode"
	dedupeID := toolID != "codebuddy"
	add := func(id, name string) {
		if id == "" || (dedupeID && seen[id]) {
			return
		}
		if dedupeNative {
			if _, hit := nativeTail[strings.ReplaceAll(id, ".", "-")]; hit {
				return
			}
		}
		// 展示名判重：agent 自报列表可能已含 kshell 注入的条目
		//（codebuddy 为裸 mid，ACP 层带 custom-local: 前缀；名 "<plat>: <m>"），
		// 与配置侧副本同名不同 ID，只按 ID 判重会在下拉里重复出现。
		if name != "" && seenName[name] {
			return
		}
		seen[id] = true
		if name != "" {
			seenName[name] = true
		}
		v.Models = append(v.Models, chat.ModelView{ID: id, Name: name})
	}
	switch toolID {
	case "opencode":
		// kshell 当前平台排最前（命中 ActivePlatformID，否则第一个），其余按列表顺序。
		def, _ := cfg.ActivePlatform()
		ordered := make([]config.ModelPlatform, 0, len(cfg.Platforms))
		for _, p := range cfg.Platforms {
			if p.ID != def.ID {
				ordered = append(ordered, p)
			}
		}
		ordered = append([]config.ModelPlatform{def}, ordered...)
		single := len(cfg.Platforms) == 1
		for _, p := range ordered {
			for _, m := range cfg.ToolSync.OpenCode[p.ID] {
				m = strings.TrimSpace(m)
				if m == "" {
					continue
				}
				if single {
					add(m, platformModelDisplayName(p.Name, m))
				} else {
					add("kshell:"+p.ID+":"+m, platformModelDisplayName(p.Name, m))
				}
			}
		}
		return v
	case "codebuddy":
		plat, _ := cfg.ToolPlatform("codebuddy")
		for _, m := range cfg.ToolSync.CodeBuddy {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			add(m, platformModelDisplayName(plat.Name, m))
		}
		return v
	default: // claude/cursor：单 provider，不并平台模型
		return v
	}
}

// ToolPlatformModels 返回某工具在 ACP 模型下拉中出现的 kshell 平台注入模型，
// 供 Hub 新建/默认设置弹窗使用。复用 mergeConfigModels（空自报视图），
// 与 ListChatModels 的合并口径完全同源；claude/cursor 与未启用 ToolSync 的
// 工具返回空切片（此时 ACP 下拉同样只有 agent 自报模型，口径一致）。
func (a *App) ToolPlatformModels(toolID string) ([]chat.ModelView, error) {
	if !mergesKshellPlatformModels(toolID) {
		return []chat.ModelView{}, nil
	}
	v := a.mergeConfigModels(chat.ModelsView{Models: []chat.ModelView{}}, toolID)
	return v.Models, nil
}

// SetChatModel 运行时切换会话模型。入口别名解析同 ListChatModels。
// 下拉前缀 ID 在转发前解析，跨平台与默认平台一致：只切当前会话模型，
// 不回写全局默认平台/模型（默认值由设置页维护）；platID 已不在配置
// （配置删除后下拉缓存未刷）时原样透传容错，不崩、不误存。
// 边界：这里仅切换模型（及 opencode 的 provider 路由），ACP 会话端点仍在
// 启动时按工具/会话模型定死，不随切模型改变。
// 成功后推 chat:models，与 restoreSessionModel 同口径——否则 easynew 建后
// SetModel 成功但前端仍停在握手期的 Current=default。
func (a *App) SetChatModel(id, modelID string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	platID, model, ok := modelresolve.SplitKshellModelID(modelID)
	if !ok {
		model = modelID
	}
	// 仅 opencode：下拉侧裸名/前缀 ID 需解析成 agent 原生 ID（kshell 注入
	// provider 的原生形态是 "kshell-<platID>/<model>"，裸名会被 OpenCode 判
	// model not found，-32602）。其余工具原样透传，不受影响。
	target := model
	if info, gok := m.Get(resolved); gok && info.ToolID == "opencode" {
		target = a.resolveOpenCodeModelID(resolved, platID, model)
	}
	rememberModel := true
	if ok {
		cfg := a.snapshot().Config.Model
		found := false
		for _, p := range cfg.Platforms {
			if p.ID == platID {
				found = true
				break
			}
		}
		if !found {
			// platID 已不在配置（配置删除后下拉缓存未刷）：原样透传容错。
			target = modelID
			// 冒号形态无法在恢复侧还原平台（恢复只认 kshell-<platID>/<model>），
			// 不写会话级记忆，避免下次恢复回放错误模型。
			rememberModel = false
		}
	}
	// 聊天内切模型只作用于当前会话：默认平台/模型由设置页维护，这里不再
	// 回写全局默认，也不触发各工具静态注入的同步。
	if err := m.SetModel(resolved, target); err != nil {
		return err
	}
	// opencode 模型记忆：OpenCode 自己不记上次模型，成功切换后把
	// 「磁盘会话 ID→原生模型」落盘 state 供恢复历史会话回放；
	// 同时写全局「上次模型」，新建会话（尚无磁盘 ID）也能沿用。
	if info, gok := m.Get(resolved); rememberModel && gok && info.ToolID == "opencode" {
		a.recordOpenCodeSessionModel(info.SessionID, target)
		a.recordOpenCodeLastModel(target)
	}
	if view, viewErr := a.modelsView(resolved); viewErr == nil {
		a.emitChatOut("chat:models", map[string]any{"id": id, "models": view})
	}
	return nil
}

// resolveOpenCodeModelID 把下拉侧的裸名/前缀 ID 解析成 OpenCode 可识别的原生
// ID。快照取 m.Models（仅 agent 自报，未经 merge）。依次：
//  1. 裸名精确命中原生列表 → 原样下发（用户本来就在选原生条目）
//  2. "kshell-<platID>/<model>" 命中（前缀带 platID 用 platID；否则用默认
//     平台——agentsync 写 opencode.json 的 provider 键即 "kshell-<platID>"）
//  3. 原生列表尾段（"/" 后）与裸名宽唯一的松散命中（.'/'-' 归一，防 platID
//     已改名点号/连字符差异）
//  4. 都不中 → 原样透传：保持 OpenCode 的 -32602 报错原样可见，不盲猜。
func (a *App) resolveOpenCodeModelID(chatID, platID, model string) string {
	m := a.chats()
	if m == nil {
		return model
	}
	view, ok := m.Models(chatID)
	if !ok {
		return model
	}
	ids := make([]string, 0, len(view.Models))
	has := make(map[string]bool, len(view.Models))
	for _, mo := range view.Models {
		ids = append(ids, mo.ID)
		has[mo.ID] = true
	}
	if has[model] {
		return model
	}
	if platID == "" {
		if def, dok := a.snapshot().Config.Model.ActivePlatform(); dok {
			platID = def.ID
		}
	}
	if platID != "" {
		if cand := "kshell-" + platID + "/" + model; has[cand] {
			return cand
		}
	}
	var hits []string
	for _, id := range ids {
		if i := strings.LastIndex(id, "/"); i >= 0 && modelresolve.ModelIDLooseEqual(id[i+1:], model) {
			hits = append(hits, id)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return model
}

// ListChatConfigOptions 返回会话的完整 ACP 配置项（model/mode/effort 等）。
func (a *App) ListChatConfigOptions(id string) (chat.ConfigOptionsView, error) {
	m := a.chats()
	if m == nil {
		return chat.ConfigOptionsView{}, errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.ConfigOptions(resolved), nil
}

// SetChatConfigOption 切换会话的某个 ACP 配置项（仅 select 字符串值）。
func (a *App) SetChatConfigOption(id, configID, value string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.SetConfigOption(resolved, configID, value)
}

// RespondChatElicitation 回答一次 elicitation 表单请求（accept/decline/cancel）。
func (a *App) RespondChatElicitation(id, requestID, action string, content map[string]any) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.RespondElicitation(resolved, requestID, action, content)
}

// CancelChatElicitation 取消一次待决的 elicitation 表单请求。
func (a *App) CancelChatElicitation(id, requestID string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.CancelElicitation(resolved, requestID)
}

// ListChatCommands 返回会话最近的技能/命令列表（available_commands_update）。
// 入口别名解析同 ListChatModels。
func (a *App) ListChatCommands(id string) []chat.Command {
	m := a.chats()
	if m == nil {
		return []chat.Command{}
	}
	resolved, _ := a.resolveChatID(id)
	cmds := m.Commands(resolved)
	if cmds == nil {
		return []chat.Command{}
	}
	return cmds
}

// CancelChat 取消指定聊天会话中正在进行的轮次。入口别名解析同 ListChatModels。
func (a *App) CancelChat(id string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.Cancel(resolved)
}

// RespondChatPermission 以选中选项回答一次权限请求。入口别名解析同 ListChatModels。
func (a *App) RespondChatPermission(id, requestID, optionID string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.RespondPermission(resolved, requestID, optionID)
}

// CancelChatPermission 取消一次待决的权限请求（agent 侧收到 cancelled）。
// 入口别名解析同 ListChatModels。
func (a *App) CancelChatPermission(id, requestID string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	return m.CancelPermission(resolved, requestID)
}

// CloseChat 关闭聊天会话（幂等），前端关闭聊天页签时调用。
// 关闭后队列清空、排队消息不再投递，Hub store 里该会话的 queued 状态
// 必须同步失效，否则前端永远显示「排队中」而撤回必失败。
// 入口别名解析：重建后前端仍持旧 ID 也能关掉新会话。成功后整链清理
// 别名（forgetChatChain），避免已关会话被旧 ID 静默复活。
// 清 queued 用原始 ID：hub 落盘的 ChatID 已统一翻回前端 ID 空间。
func (a *App) CloseChat(id string) error {
	m := a.chats()
	if m == nil {
		return errNotReady
	}
	resolved, _ := a.resolveChatID(id)
	a.chatBatcher().drop(a.originalChatID(resolved))
	err := m.Close(resolved)
	if store := a.snapshot().HubStore; store != nil {
		store.ClearQueuedByChat(a.originalChatID(resolved))
	}
	if err == nil {
		a.forgetChatChain(resolved)
	}
	return err
}

// ListChats 返回全部聊天会话快照，供前端还原页签。
// 每条 Info.ID 统一翻回别名链头：前端镜像按 ID 整表映射（scan:done 后
// setChats(mergeMirrorList)），manager 侧新 ID 不翻译的话旧 ID 行会被当成
// 陌生行丢弃，重建过的页签直接消失。调用方（前端还原页签 / 归因反查）都以
// 旧 ID 空间为索引，无需要新 ID 的场景。
func (a *App) ListChats() []chat.Info {
	m := a.chats()
	if m == nil {
		return []chat.Info{}
	}
	list := m.List()
	for i := range list {
		list[i].ID = a.originalChatID(list[i].ID)
	}
	return list
}

// ChatHistory 返回指定聊天的完整时间线（已退出的会话仍可读）。
// 入口别名解析：重建后前端持旧 ID 也能读到新会话时间线。
func (a *App) ChatHistory(id string) []chat.Update {
	m := a.chats()
	if m == nil {
		return []chat.Update{}
	}
	resolved, _ := a.resolveChatID(id)
	h := m.History(resolved)
	if h == nil {
		return []chat.Update{}
	}
	// 过滤回合边界哨兵（manager 的 replay_boundary turn_done）：lastAssistantText
	// 以 turn_done 划界需要它，但它无正文；漏到前端时间线会渲染成
	// 「replay_boundary」假停止行（表外 stopReason 原样显示）。
	out := make([]chat.Update, 0, len(h))
	for _, u := range h {
		if u.Type == "turn_done" && u.StopReason == "replay_boundary" {
			continue
		}
		out = append(out, u)
	}
	return out
}

// nextChatSeq 给工作区新建聊天生成唯一 key（每次新建都要新进程）。
func nextChatSeq() string {
	return strconv.FormatInt(chatKeySeq.Add(1), 10)
}

var chatKeySeq atomic.Int64
