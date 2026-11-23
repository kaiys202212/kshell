// Package chat 编排 ACP agent 进程与会话：起进程、握手、new/load 会话、
// 把 session/update 归一化成前端时间线、转发权限请求。Backend 可打桩以便测试。
package chat

import (
	"context"
	"encoding/json"

	"github.com/yangk/kshell/internal/acp"
)

const (
	KindSession = "session"
	KindNew     = "new"

	StatusStarting = "starting"
	StatusReady    = "ready"
	StatusRunning  = "running"
	StatusExited   = "exited"
	// StatusAuthenticating 表示握手期收到 authRequired，正在等用户浏览器登录：
	// 前端按忙态渲染（不可关闭），登录完成/失败后由 Open 流程收尾。
	StatusAuthenticating = "authenticating"
)

type Spec struct {
	Path string
	Args []string
	Dir  string
	Env  []string
	// ACPSettingsJSON 是 ACP 会话的 _meta 载荷（claude settings 注入），
	// 经 launch 层组装后直通；空串表示不注入。
	ACPSettingsJSON string
	// Label 是进程退出日志归属（聊天ID/工具ID），由 Manager.Open 在启动前填入，
	// 透传给 acp 层落盘；调用方无需设置。
	Label string
}

type Info struct {
	ID string
	// Key 是 manager 的打开 key（session:<id> / new:<n>）：通知气泡按 termKey
	//（即本 key）定位前端页签，与内部自增 ID 是两回事。
	Key       string
	Kind      string
	SessionID string
	Workspace string
	Title     string
	ToolID    string
	Status    string
	ExitCode  int
	Error     string
	// Prompted 表示用户已发送过一条消息（新建会话据此立刻进列表、改标题）。
	Prompted bool
	// Rebuilt 是重建标记，仅经 chat:meta 推送时为 true：前端收到后须重置该 ID
	// 的 Seq 门控并重拉 ChatHistory（重建会话的时间线换了基准，旧门控会误丢新事件）。
	// 常规 List/Open 返回恒为 false。
	Rebuilt bool
	// Stale 表示会话「半死」：最近一轮成功结束却零输出（agent 只回空结束），
	// 或本轮以取消/取消超时收尾（适配器可能把遗留 idle 留在流里，下一条 prompt
	// 秒回空结束）。自动续跑/重发很可能继续得到空回合。desktop 层下一次发送据此
	// 走重建（session/load 保住上下文），而不是继续向失效连接投递；任一轮有真实
	// 活动（assistant/thought/tool/plan）即自动清除。
	Stale bool
	// KnownSessionIDs 仅新建会话使用：打开瞬间已有的磁盘会话，不进 JSON。
	KnownSessionIDs []string `json:"-"`
}

// ToolCall 是发给前端的工具调用快照（字段按前端约定的 PascalCase 序列化）。
type ToolCall struct {
	ToolCallID string            `json:"ToolCallID"`
	Name       string            `json:"Name,omitempty"`
	Title      string            `json:"Title,omitempty"`
	Kind       string            `json:"Kind,omitempty"`
	Status     string            `json:"Status,omitempty"`
	Content    []json.RawMessage `json:"Content,omitempty"`
	RawInput   json.RawMessage   `json:"RawInput,omitempty"`
	RawOutput  json.RawMessage   `json:"RawOutput,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"Content"`
	Priority string `json:"Priority,omitempty"`
	Status   string `json:"Status,omitempty"`
}

// Command 是 agent 推送的可用技能/斜杠命令（available_commands_update）。
type Command struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	InputHint   string `json:"InputHint,omitempty"`
}

// AttachmentMeta 是用户消息里非文本附件的展示信息（发送的原始块由连接层持有）。
// Kind/Path/URI 支撑前端点击预览：image/file 的 Path 指向落盘缓存文件（base64
// 解码后），resource_link 保留原始 URI；Kind 空串按 file 处理（旧事件兼容）。
type AttachmentMeta struct {
	Name     string `json:"Name,omitempty"`
	MimeType string `json:"MimeType,omitempty"`
	// Kind 是附件类别："image" | "file"；空按 file 处理。
	Kind string `json:"Kind,omitempty"`
	// Path 是落盘缓存文件的绝对路径（image / 内嵌 resource 用；未落盘为空）。
	Path string `json:"Path,omitempty"`
	// URI 是 resource_link 的原始 URI（不落盘，前端直接打开）。
	URI string `json:"URI,omitempty"`
}

// QueueItem 是忙时排队待投递的一条用户消息快照（ACP 聊天页输入区展示与撤销用）。
// ID 是稳定条目标识：Hub 来源复用 hubMsgID，普通 Prompt 用会话内 qN。
type QueueItem struct {
	ID          string           `json:"ID"`
	HubMsgID    string           `json:"HubMsgID,omitempty"`
	Text        string           `json:"Text"`
	Attachments []AttachmentMeta `json:"Attachments,omitempty"`
}

// ModelView / ModelsView 是给前端的模型切换视图，统一 v1 models 与
// configOptions 两种 agent 形态。
type ModelView struct {
	ID          string `json:"ID"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
}

type ModelsView struct {
	Current string
	Models  []ModelView
}

// ConfigOptionValueView / ConfigOptionView / ConfigOptionsView 是通用会话配置
// 选项（model / mode 等）的前端视图：与 ModelsView 分开，避免把非模型选项
// 硬塞进模型切换语义。
type ConfigOptionValueView struct {
	Value       string `json:"Value"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
}

type ConfigOptionView struct {
	ID          string                  `json:"ID"`
	Name        string                  `json:"Name"`
	Description string                  `json:"Description,omitempty"`
	Category    string                  `json:"Category,omitempty"`
	Type        string                  `json:"Type"`
	Current     string                  `json:"Current"`
	Options     []ConfigOptionValueView `json:"Options"`
}

type ConfigOptionsView struct {
	Options []ConfigOptionView `json:"Options"`
}

// Update 是归一化时间线事件，带单调 Seq 供前端去重。
type Update struct {
	Seq         int64            `json:"Seq"`
	Type        string           `json:"Type"` // user | assistant | thought | tool | plan | commands | config | turn_done | error
	MessageID   string           `json:"MessageID,omitempty"`
	Text        string           `json:"Text,omitempty"`
	ToolCallID  string           `json:"ToolCallID,omitempty"`
	Tool        *ToolCall        `json:"Tool,omitempty"`
	Plan        []PlanEntry      `json:"Plan,omitempty"`
	StopReason  string           `json:"StopReason,omitempty"`
	Commands    []Command        `json:"Commands,omitempty"`
	Attachments []AttachmentMeta `json:"Attachments,omitempty"`
	// ConfigOptions 仅 Type=="config" 时携带（配置项全量快照）。保留协议原始
	// 形态（含非字符串 currentValue 与分组选项），config 事件不进入时间线，
	// 该字段仅供会话状态同步，前端拿到的是 ConfigOptions(id) 的视图。
	ConfigOptions []acp.SessionConfigOption `json:"-"`
	// ViaHub 标记该 user 消息由 AgentHub 管理者代发（PromptBlocksHub 显式
	// viaHub，与 hubMsgID 解耦：聊天页普通发送也预留 hubMsgID 但不是代发），
	// 前端在目标会话的消息卡片上渲染「由 AgentHub 自动发送」标签。
	ViaHub bool `json:"ViaHub,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"OptionID"`
	Name     string `json:"Name"`
	Kind     string `json:"Kind"`
}

type PermissionRequest struct {
	RequestID string   `json:"RequestID"`
	SessionID string   `json:"SessionID"`
	ToolCall  ToolCall `json:"ToolCall"`
	// Options 由 awaitPermission 逐项 append 构造；agent 推送空列表时保持 nil，
	// 会被序列化成 null。前端用 ?? [] 兜底，这里仍初始化为空切片保证 JSON 恒为数组。
	Options []PermissionOption `json:"Options"`
}

// ElicitationOption 是表单下拉/多选的一个取值。
type ElicitationOption struct {
	Value string `json:"Value"`
	Title string `json:"Title,omitempty"`
}

// ElicitationField 是表单的一个字段；Kind 由 JSON Schema 的 type 归一而来，
// 前端据此决定渲染控件（text/number/integer/boolean/select/multiselect）。
type ElicitationField struct {
	Key         string              `json:"Key"`
	Kind        string              `json:"Kind"`
	Title       string              `json:"Title,omitempty"`
	Description string              `json:"Description,omitempty"`
	Required    bool                `json:"Required,omitempty"`
	Options     []ElicitationOption `json:"Options,omitempty"`
	Default     any                 `json:"Default,omitempty"`
}

// ElicitationRequest 是转发给前端的 elicitation 表单请求。
type ElicitationRequest struct {
	RequestID  string             `json:"RequestID"`
	SessionID  string             `json:"SessionID"`
	ToolCallID string             `json:"ToolCallID,omitempty"`
	Message    string             `json:"Message"`
	Fields     []ElicitationField `json:"Fields"`
}

// elicitationResult 是会话内等待用户作答的通道载荷；action 取 accept/decline/cancel。
type elicitationResult struct {
	action  string
	content map[string]any
}

// Conn 是 ACP 连接的高层封装；真实实现是 acp.Agent，测试注入假实现。
type Conn interface {
	Initialize(ctx context.Context) (acp.InitializeResult, error)
	NewSession(ctx context.Context, cwd string) (acp.SessionStart, error)
	LoadSession(ctx context.Context, sessionID, cwd string) (acp.SessionStart, error)
	Prompt(ctx context.Context, sessionID string, blocks []acp.ContentBlock) (string, error)
	SetModel(ctx context.Context, sessionID, modelID string) error
	// SetConfigOption 设置通用会话配置项（model / mode 等），返回 agent 报告的
	// 最新全量配置状态。
	SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]acp.SessionConfigOption, error)
	// Authenticate 在 session/new|load 报 authRequired（-32000）后用 initialize
	// 广播的 authMethod 发起登录（agent 端拉起浏览器流程）。
	Authenticate(ctx context.Context, methodID string) error
	Cancel(sessionID string) error
	// Stderr 返回 agent 进程 stderr 缓冲（异常停止时辅助归因，如 429 限流文本）。
	Stderr() string
	Wait() (int, error)
	Close() error
}

// Backend 启动一条 ACP 连接；可打桩。
type Backend interface {
	Start(spec Spec, h acp.Handler) (Conn, error)
}
