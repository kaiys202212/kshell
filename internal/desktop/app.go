package desktop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"github.com/yangk/kshell/internal/agentapi"
	"github.com/yangk/kshell/internal/agenthook"
	"github.com/yangk/kshell/internal/agentsrv"
	"github.com/yangk/kshell/internal/appearance"
	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/capture"
	"github.com/yangk/kshell/internal/chat"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/hub"
	"github.com/yangk/kshell/internal/launch"
	"github.com/yangk/kshell/internal/mcparchive"
	"github.com/yangk/kshell/internal/modelresolve"
	"github.com/yangk/kshell/internal/providers"
	"github.com/yangk/kshell/internal/remote"
	remotefs "github.com/yangk/kshell/internal/remote/fs"
	"github.com/yangk/kshell/internal/requirements"
	"github.com/yangk/kshell/internal/sessionarchive"
	"github.com/yangk/kshell/internal/terminal"
	"github.com/yangk/kshell/internal/weixin"
	"github.com/yangk/kshell/internal/workbuddyproxy"
	"github.com/yangk/kshell/internal/workspace"
)

var (
	errNotReady          = errors.New("err.desktop.not_ready")
	errSessionNotFound   = errors.New("err.desktop.session_gone")
	errWorkspaceNotFound = errors.New("err.desktop.workspace_gone")
)

// shutdownCleanupTimeout：OnShutdown 里关终端/聊天/监视若卡住，超时后仍返回，
// 让 wails.Run 结束；否则托盘图标已消（quitTrayLoop 已跑）但进程残留。
var shutdownCleanupTimeout = 2 * time.Second

// forceExitDelay：quitApp 后若 Shutdown 仍卡住，定时强制退出的等待时长。
var forceExitDelay = 3 * time.Second

// forceExit 默认 os.Exit(0)；测试注入避免真退出。
var forceExit = func() { os.Exit(0) }

// scheduleForceExit 在 delay 后调用 forceExit；包级变量便于测试断言/禁用。
var scheduleForceExit = func(delay time.Duration) {
	go func() {
		time.Sleep(delay)
		logExit(fmt.Sprintf("forceExit 兜底触发（等待 %.0fs 仍未退出）", delay.Seconds()))
		forceExit()
	}()
}

// configWriteMu 串行化「读内存配置 → 变更 → 落盘 → 提交内存」全过程：
// 多个 setter（关闭行为 / 颜色模式）并发调用时不会互相覆盖对方的字段。
var configWriteMu sync.Mutex

// scanFunc 是 discovery.Scan 的签名抽象，注入便于测试。
type scanFunc func(home string, ps []providers.Provider, cachePath string, opts discovery.ScanOptions) (*discovery.Result, error)

// Options 桌面版装配选项；零值字段在 Startup 里用真实环境补齐（测试可注入）。
type Options struct {
	Home          string
	CachePath     string
	ProvidersPath string // providers.yaml 完整路径；设置页读写用
	Config        config.Config
	Providers     []providers.Provider
	Store         *remote.Store // SSH 连接存储；nil 时 Startup 按真实环境装配
	Scan          scanFunc
	Windows       *WindowManager
	Terminals     *terminal.Manager // 内嵌终端管理器；nil 时 Startup 装配真实后端（测试可注入桩）
	Chats         *chat.Manager     // ACP 聊天管理器；nil 时 Startup 装配真实后端（测试可注入桩）
	Emit          func(name string, data ...any)
	TrayIcon      []byte // 托盘图标数据（Windows 用 ICO，其它平台用 PNG）；nil 表示不启用托盘
	// CLIBinary 是内嵌的最小 agent CLI 二进制（根 main.go 经 go:embed 注入）；
	// nil 表示 dev 构建未嵌真实二进制，释放步骤跳过。
	CLIBinary []byte
	// ClisyncEnsurePath 注入 clisync 的 PATH 配置实现（测试打桩用）；nil 走平台默认。
	ClisyncEnsurePath func(binDir string) (string, error)
	// ClisyncPathEntries 注入用户级 PATH 条目读取（测试打桩用）；nil 走平台默认。
	ClisyncPathEntries func() []string
	SignalPath         string // 退出信号文件路径；nil/空时 Startup 补齐真实路径（测试可不启用）
	// SnapshotPath 是扫描结果快照文件：启动时先端出上次结果让界面秒开，后台扫描再覆盖。
	// 空字符串表示禁用快照（测试默认如此，避免互相污染）。
	SnapshotPath string
	// ToolsCachePath 是工具版本探测缓存文件：CLI 未升级时跳过 `<bin> --version` 子进程。
	ToolsCachePath string
	// Projects 是项目表（手动添加 / 逻辑删除）；nil 时 Startup 按真实路径装配。
	Projects *discovery.ProjectStore
	// ProjectsPath 是 projects.yaml 完整路径；仅在未注入 Projects 时用于装配。
	ProjectsPath string
	// Layout 是 ~/.kshell 的路径布局，写回配置（颜色模式 / 关闭行为）时使用。
	Layout config.Layout
	// ThemeCacheDir 是主题注入文件目录，供启动 agent 时使用。
	ThemeCacheDir string
	// ChatAttachmentsDir 是聊天附件落盘缓存根目录（<root>/<chatID>/<file>）：
	// chat.Manager persistBlocks 落盘、ReadChatAttachmentData 读回共用同一根。
	ChatAttachmentsDir string
	// InstallRunner 注入安装/卸载命令执行器；nil 则走真实 runShellCommand（测试打桩用）。
	InstallRunner installCmdRunner
	// PurgeDirs 清除已展开的配置目录；nil 则 os.RemoveAll。目录不存在视为成功。
	PurgeDirs func(dirs []string) error
	// ProcScan 查「dir 下是否有正在运行的进程可执行文件」；nil 走平台默认实现
	// （Windows PowerShell 枚举，其它平台恒 false）。修复前检查工具进程占用，
	// 避免重演 updater 边跑边装的事故。测试注入桩。
	ProcScan func(dir string) bool
	// RemoteRun 远端命令执行器；nil 时包一层 remote.Run（测试注入 fake）。
	RemoteRun remotefs.Runner
	// FindSSH 查找本机 ssh；nil 时用 remote.FindSSH（测试注入）。
	FindSSH func() (string, error)
	// HubStore 是 AgentHub 消息历史存储；nil 时 Startup 按 HubPath 装配（测试可注入）。
	HubStore *hub.Store
	// HubPath 是 AgentHub 历史目录（~/.kshell/hub）；仅在未注入 HubStore 时用于装配。
	HubPath string
	// RequirementsStore 是首页需求列表存储；nil 时 Startup 按 RequirementsPath 装配（测试可注入）。
	RequirementsStore *requirements.Store
	// RequirementsPath 是需求列表落盘文件完整路径；仅在未注入 RequirementsStore 时用于装配。
	RequirementsPath string
	// ConfigFileExisted 记录启动时 ~/.kshell/config.yaml 是否已存在：
	// 已存在视为老用户，首次项目选择弹窗不再自动弹（测试可注入覆盖）。
	ConfigFileExisted bool
	// StartHidden 表示本次为开机自启动的静默拉起（--autostart-hidden）：
	// Wails 已按参数隐藏窗口，Startup 据此把 windowHidden 标志同步置位，
	// 否则窗口实际隐藏而标志滞后为 false，热键/通知分流会误判「窗口可见」。
	StartHidden bool
	// Assets 是前端构建产物（根 main.go 经 go:embed 注入）。原生截图窗口的 WebView2
	// 从这里内存供资源；nil 表示 dev 无嵌入（原生窗不可用→回退 overlay）。
	Assets fs.FS
}

// App 是暴露给前端的绑定对象：薄封装 discovery/providers/window 等核心包，
// 只做参数组装、状态缓存与事件推送，业务逻辑在各自包里。
// 绑定方法会被 Wails 在多个 goroutine 调用，共享状态由 mu 保护；
// opts 在 Startup 装配完成后视为只读，读取一律经 snapshot 加锁拷贝。
type App struct {
	mu   sync.Mutex
	ctx  context.Context
	opts Options

	// updateMu 串行化升级包预下载：自动轮询与设置页手动下载可能并发。
	updateMu sync.Mutex

	// hubMu/hubRouter 已随工具循环下线移除：AgentHub 只剩「无目标自由文本」
	// 的管理者循环入口（hubroute.go + agentapi.Run），不再有常驻工具会话。

	tools []discovery.Tool
	// rawWorkspaces 是**未叠加项目表**的扫描结果：项目列表永远从它派生，
	// 否则「删除后再还原」会因为列表已被过滤掉而回不来。
	rawWorkspaces []discovery.Workspace
	result        *discovery.Result
	scanning      bool
	// pendingScan：扫描进行中又收到 ScanSessions 时置位，本轮结束后自动再扫一轮。
	// 否则「新建会话后的延迟重扫」撞上首页首扫会被静默丢掉，最新会话进不了列表。
	pendingScan bool
	// scanned 标记本进程是否完成过一轮真实扫描（快照恢复不算）：
	// 绑定调用据此决定要不要等首扫，避免拿快照当真结果错过新工作区。
	scanned bool
	// scanNotify 是「首轮真实扫描完成」的单次通知 channel（ensure* 等待用）：
	// 完成时 close 并置 nil，避免 25ms 忙轮询。注意 close 后再订阅是幂等的
	//（读取已关 channel 立即返回），但要防重复 close——只在持锁且非 nil 时 close。
	scanNotify chan struct{}
	quitting   bool // 托盘「退出」已发起：BeforeClose 据此放行 Wails 的退出流程
	trayActive bool // 系统托盘消息循环已启动：BeforeClose 据此判断能否收进托盘

	trees   map[string]*workspace.Tree // 工作区路径 → 文件树（懒创建，节点级缓存）
	treeMu  sync.Mutex                 // 树操作串行化（Expand 会写节点，不能只靠 mu 快照）
	treeGen uint64                     // 树缓存代数：rename 作废缓存时推进，防旧构建写回

	watchMu sync.Mutex              // 文件监视表串行化
	watches map[string]*fileWatcher // cleaned 工作区根 → 监视器（引用计数）

	appearanceCancel context.CancelFunc // system 模式下的明暗监听取消函数

	installJob installJob // 当前一键安装/卸载任务；绑定并发，由 mu 保护
	// asrJob 是本地语音引擎的安装任务（与 agent 工具安装分开，互不占忙）。
	asrJob asrInstallJob
	// 归档名单、本机 MCP 回调，以及「会话还没落盘就点了归档」的待绑定 ref。
	archiveStore   *sessionarchive.Store
	archiveHub     *mcparchive.Hub
	sshHub         *SSHHub
	pendingArchive map[string]bool
	hooksOnce      sync.Once
	// agent 工具 API（internal/agentapi）：Feed 经 chat.Manager 旁路 tap 转发，
	// API 懒构造（AgentAPI），LLM 配置每次访问实时刷新。
	agentFeedOnce sync.Once
	agentFeed     *agentapi.Feed
	agentAPIV     *agentapi.API
	// agentSrv 是本机 HTTP 服务（kshell agent CLI 薄客户端的后端）；启动失败
	// 仅记日志，CLI 侧按 endpoint 文件缺失感知。
	agentSrv *agentsrv.Server
	// keepInstallTools：安装/卸载刚用 DetectAll 写过 a.tools。进行中的 runScan
	// 开头拿到的是旧快照，结束时不得覆盖这份更新结果。
	keepInstallTools bool
	// toolsReady：本进程已完成过一次 DetectAll（快照灌入不算）。GetTools 据此
	// 等待，避免会话扫描尚未结束时一直拿着「BinPath 为空」的旧快照。
	toolsReady bool
	// agentModelsSyncOnce：启动后首轮探测完成时把平台模型同步进各工具自有配置
	//（尤其 Claude settings.json），避免用户仍读到陈旧 ANTHROPIC_MODEL。
	agentModelsSyncOnce sync.Once
	// agentSyncSched 是配置变更触发的防抖同步调度器（scheduleAgentSync 惰性创建）。
	agentSyncSched *modelSyncScheduler
	// windowHidden 跟踪主窗口是否已收进托盘（wails v2.16 无 WindowIsVisible 可查）：
	// 通知 dispatcher 据此决定要不要弹独立置顶气泡。
	windowHidden bool
	// editorWindow 记录当前截图编辑器浮窗的快照（非 nil = 正处于浮窗编辑态）。
	// editorOverlay 表示本次是否走了「主窗 overlay」回退（原生窗不可用时）。
	// editorShown 表示原生窗是否已显示（前端 CaptureEditorReady 后置位，幂等）。均由 mu 保护。
	editorWindow  *captureWindowSnapshot
	editorOverlay bool
	editorShown   bool
	// editorWinMu 串行化浮窗的进入/显示/退出：show（前端 ready）与 exit（提交/取消/热键）
	// 来自不同 goroutine，必须保证「显示」不会落在「关闭」之后。
	editorWinMu sync.Mutex
	// notifyDedup 是 agent 通知去重器（懒创建，mu 保护）：每个实例独立，
	// 同 (termKey,event,summary) 在窗口内只放行一条，防气泡连刷。
	notifyDedup *notifyDeduper

	// remoteSessions 按 ssh 工作区 Ref 缓存远端会话扫描结果（与本地 index 隔离）。
	remoteSessions remoteSessionsCache

	// chatAliases 是聊天重建后的新旧会话 ID 映射（旧 ID → 新 ID）：重建换 ID 后
	// 前端页签仍持旧 ID，投递入口经别名解析继续无感投递。mu 保护。
	chatAliases map[string]string

	// chatUpdates 是 chat:update 的出站合批器（懒创建）：token 级流式分片
	// 合并后再过 Wails IPC，避免前端主线程被逐片事件淹没。
	chatUpdatesOnce sync.Once
	chatUpdates     *chatUpdateBatcher

	// nudgePending 去抖首条消息后的重扫排程：chat 与 terminal 的 Prompted
	// 几乎同时触发，重复排程会叠加出多轮扫描。
	nudgeMu      sync.Mutex
	nudgePending bool

	// wx 是微信桥运行时（startWeixin 装配；nil = 未启用微信桥）。mu 保护。
	wx *weixin.Runtime
	// hubConsole 是桌面端 AgentHub 命令层（HubCommand 惰性创建）。mu 保护。
	hubConsole *hub.Console
	// mirrorPolicy 是群发聚合的共享策略状态:两套 Console(桌面 wxHubConsole
	// 与微信 bridge console)与出站镜像 mirrorAggregated 指到同一实例,任一
	// 渠道发起的群发对出站镜像同样生效。mu 保护(惰性创建)。
	mirrorPolicy *hub.MirrorPolicy
	// aggHb 跟踪聚合周期内 running 目标的心跳基线(SessionID 退 ChatID)。
	// 自持 sync.Mutex:mirrorAggregated 在 recordHubMessage 路径不持 a.mu,
	// 不能借用;周期基准变化或报告 Discard 时清表。
	aggHb aggHeartbeats
	// hubRunner 是桌面 Hub 管理者循环的注入点（测试可覆写）；nil 时调用
	// AgentAPI().Run。mu 保护。
	hubRunner hubRunnerFunc
	// wxRunner 是微信管理者循环的注入点（测试可覆写）；nil 时调用
	// AgentAPI().Run。mu 保护。
	wxRunner hubRunnerFunc
	// wxResumeRunner 是微信挂起反问显式续跑的注入点（测试可覆写）；nil 时
	// 调用 AgentAPI().Resume。mu 保护。
	wxResumeRunner hubRunnerFunc
	// wxNotify 是微信中途进度推送的注入点（测试观察用）；nil 时走
	// Runtime.NotifyProgress 经 bridge 出站 worker 投递。mu 保护。
	wxNotify func(step int)
	// smartBusy 是桌面 Hub 智能入口的在途标记：循环调用期间置位（锁外做
	// LLM 调用），并发/重复提交直接返回 Pending=true。卡片答复 HubAskAnswer
	// 共用同一门禁，防反问续跑与自由发送并发重复进循环。mu 保护。
	smartBusy bool
	// smartCancels 是按请求 ID 登记的在途路由取消句柄（支持前端「中断」）。
	// 每轮 HubSmartSend 进入时登记、退出时注销；mu 保护。
	smartCancels map[string]*hubCanceller
	// wxProxy 是 modelresolve 命中 workbuddy 平台时的本地代理来源：生产固定指向
	// 进程内单例（workbuddyproxy.Get），非导出字段便于测试注入 fake Proxier。
	// App 不负责关闭：代理生命周期与进程（agent 子进程）天然对齐。
	wxProxy modelresolve.Proxier
	// llmSessionIDCache 是应用级 LLM 会话 ID 的进程内缓存：首次调用生成并落盘
	// state 目录（llm_session.go），之后直接取缓存。mu 保护。
	llmSessionIDCache string

	// 屏幕抓取状态：captureMu 串行化截图/录制（两者互斥），
	// captureState 是 idle/selecting/recording/finalizing 的当前值（见 capture.go）。
	captureMu    sync.Mutex
	captureState string
	// selectionCtx/selectionCancel 标识并取消当前框选会话；取消只发信号，
	// 状态仍保持 selecting，待原生 selector 真正退出后再回 idle。
	selectionCtx    context.Context
	selectionCancel context.CancelFunc
	// selectionCanceled 由取消入口在锁内置位，供录制提交锁内判定用户已取消。
	selectionCanceled bool
	// lastCapturePath 是最近一次成功结果的绝对路径，ReadCaptureData/RevealCapture
	// 仅授权该路径（受限预览/定位）；captureMu 保护。
	lastCapturePath string
	// recentCapturePaths 是最近若干次成功结果的绝对路径（有界，最新在前），
	// 用于多附件 chip 的预览授权：只授权最近一次会让更早的 chip 预览失效。
	// captureMu 保护。
	recentCapturePaths []string
	// gif 是当前录制会话（nil = 空闲）；captureMu 保护。
	gif *gifRecording
	// pendingOverlay 是等待浮层确认的整屏快照（内存单槽，nil = 无）；captureMu 保护。
	// 只保留最新一张：新截图覆盖旧的，旧 seq 立即失效，避免过期页面写盘。
	pendingOverlay    *pendingScreenshotOverlay
	pendingOverlaySeq uint64
	// pendingGifPreview 是已落盘、等待用户在预览浮窗选择去向的 GIF（内存单槽，
	// nil = 无）；captureMu 保护。新录制覆盖旧的。
	pendingGifPreview *gifPreview
}

// NewApp 创建绑定对象；真实依赖延迟到 Startup 装配（包级初始化时还拿不到用户目录）。
func NewApp() *App { return &App{wxProxy: workbuddyproxy.Get()} }

// NewAppWith 用给定选项创建绑定对象（测试注入用）。
func NewAppWith(o Options) *App { return &App{opts: o, wxProxy: workbuddyproxy.Get()} }

// newWindowManagerWithEmit 创建带 onClosed→Emit 回调的窗口管理器：
// 回收死亡窗口后经回调推送 window:closed，让前端把对应行状态还原。
// 真实装配（initRealDeps）与测试共用这一构造路径，保证回调装配只写一处。
func newWindowManagerWithEmit(a *App, l TerminalLauncher) *WindowManager {
	return NewWindowManager(l, func(title string) { a.Emit("window:closed", title) })
}

// Startup 由 Wails 在窗口启动后调用：装配真实依赖、启动托盘并触发后台扫描。
func (a *App) Startup(ctx context.Context) {
	// 黑匣子最先就位：windowsgui 无控制台，之后所有 log.Printf 才有归宿
	setupDesktopLog()

	// macOS GUI 启动的 PATH 不含 Homebrew 等用户 bin 目录，先补齐再扫描：否则 Detect
	// 的 LookPath 会漏掉 Homebrew 装的 claude/codex 等 agent，误判「已损坏」。
	augmentPath()

	a.mu.Lock()
	a.ctx = ctx
	if a.opts.Emit == nil && ctx != nil {
		a.opts.Emit = func(name string, data ...any) { runtime.EventsEmit(ctx, name, data...) }
	}
	a.mu.Unlock()

	a.initRealDeps()
	a.startAgentSrv() // agent CLI 服务随启动常驻：桌面端开着就该可被 CLI 操作
	a.markStartHidden()
	// 原生气泡点击 → 恢复主窗 + 前端聚焦；必须在通知轮询启动前绑好。
	bubbleActivate = a.activateFromBubble
	// 语言运行态：按配置初始化直显文案（托盘等），必须在启动托盘前设置，
	// 否则首屏菜单会先用默认语言渲染（与 appearance 初始化不同，这里不可后补）。
	applang.Set(applang.Resolve(normalizeLanguage(a.snapshot().Config.Language)))
	a.StartTray()

	// 退出信号文件：启动时先消费一次残留（旧版本写入但没人监听、或应用
	// 退出瞬间外部脚本又写入的孤儿文件），否则新实例一启动就误判退出信号。
	if p := a.snapshot().SignalPath; p != "" {
		if checkExitSignal(p) {
			logExit("启动时消费残留 exit.signal path=" + p)
		}
		goSafe("watch-exit-signal", func() { a.watchExitSignal(p, exitSignalInterval) })
	}

	a.loadSnapshot() // 先端出上次结果（秒开），真实扫描随后覆盖
	goSafe("scan-startup", a.runScan)
	goSafe("reap-loop", a.reapLoop)
	goSafe("update-check", a.scheduleUpdateCheck)
	goSafe("desktop-shortcut", a.ensureDesktopShortcutOnStartup)
	goSafe("cli-sync", a.ensureCliSync) // 释放最小 agent CLI（幂等；dev 构建无内嵌则跳过）

	// agent 通知：先清掉超龄残留（收件箱文件 + opencode 插件临时目录），再起收件箱
	// 轮询（随进程存活，无需取消）
	agenthook.CleanupInbox(notifyInboxMaxAge)
	cleanupOpenCodeTempDirs()
	a.cleanupAllTerminalMCPConfigs() // 终端不跨重启，上次崩溃留下的配置直接清
	goSafe("notify-loop", a.dispatchNotifyLoop)

	a.emitAppearance()
	a.restartAppearanceWatcher()

	// 屏幕抓取：先装配热键意图与状态钩子，再启动热键线程（否则首轮无截图键）。
	a.startCapture()
	// 系统热键：独立 goroutine 跑 Win32 消息循环，随进程存活。
	goSafe("hotkey", func() { startHotkey(a) })
	a.startWeixin() // 微信桥：凭据已配置即启动长轮询，否则等前端扫码绑定

	// 开机自启动：把注册表与 config.Autostart 对齐（release 才生效；失败仅记日志）。
	a.syncAutostartOnStartup()
}

var updateCheckDelay = 3 * time.Second
var updateCheckInterval = 2 * time.Hour

func (a *App) scheduleUpdateCheck() {
	if updateCheckDelay > 0 {
		time.Sleep(updateCheckDelay)
	}
	a.checkAndPrepare()
	if updateCheckInterval <= 0 {
		return
	}
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	tick := time.NewTicker(updateCheckInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.checkAndPrepare()
		}
	}
}

// toggleMainWindow 供系统热键 Alt+Shift+K 调用：唤起或隐藏主窗口。
// 判定口径对齐托盘/气泡的显示路径——隐藏中、非前台、最小化任一成立即视为
// 「用户看不到窗口」，走显示路径（最小化先还原再前置）；否则收进托盘。
// ctx 未就绪（Startup 之前/之后）时安全返回，不触碰任何窗口操作。
func (a *App) toggleMainWindow() {
	a.mu.Lock()
	hidden, ctx := a.windowHidden, a.ctx
	a.mu.Unlock()
	if ctx == nil {
		return
	}
	if hidden || !windowIsForeground() || windowIsMinimised(ctx) {
		a.setWindowHidden(false)
		// 显示路径按窗口状态分流（对齐 activateFromBubble，见 notify.go）：
		// 最小化走 SC_RESTORE 还原（等价任务栏点击，保留最大化状态）；
		// 其余情况只前置。二者不可连调——无条件 unminimise 会解除最大化。
		if windowIsMinimised(ctx) {
			windowUnminimise(ctx)
		} else {
			windowShow(ctx)
		}
		return
	}
	windowHide(ctx)
	a.setWindowHidden(true)
}

// loadSnapshot 把上次扫描的落盘快照灌进内存，让前端首次 GetWorkspaces/GetSessions
// 立即拿到数据（秒开），不必等目录遍历与文件解析。
// 只在本进程还没有结果时生效：已有结果说明后台扫描已经跑过一轮，不能被旧快照覆盖。
func (a *App) loadSnapshot() {
	o := a.snapshot()
	if o.SnapshotPath == "" {
		return
	}
	res, tools, err := discovery.LoadSnapshot(o.SnapshotPath)
	if err != nil || res == nil {
		return // 快照缺失/损坏/版本不符都无所谓：后台扫描会补上
	}

	raw := res.Workspaces
	res.Workspaces = a.presentWorkspaces(discovery.ApplyProjects(raw, o.Projects, nil))

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.result != nil {
		return
	}
	a.result = res
	a.rawWorkspaces = raw
	if len(a.tools) == 0 && len(tools) > 0 {
		a.tools = tools
	}
}

// initRealDeps 用真实环境补齐未注入的选项（与 cmd/kshell 的 TUI 装配保持同源逻辑）。
// 不做整体早退：逐字段补齐，保证「部分注入」场景（如注入了 Home 但没注入 Store）
// 也能拿到完整依赖，错误是显式的而非静默零值。
func (a *App) initRealDeps() {
	home, err := os.UserHomeDir()
	if err != nil {
		return // 无主目录时保持未就绪状态，ScanSessions 会返回 errNotReady
	}
	paths, err := config.Paths()
	if err != nil {
		return
	}
	_ = config.EnsureRoot(paths)

	// 探测配置文件是否已存在（老用户判定），必须在 Load/Save 之前；
	// EnsureRoot 只建目录不建 config.yaml，不影响探测结果。
	_, statErr := os.Stat(paths.Config)
	configFileExisted := statErr == nil

	cfg, _ := config.Load(paths) // 读不到配置就用默认值，不阻断启动

	_ = providers.EnsureProvidersFile(paths.Providers)
	// 内置清单与 yaml 自定义定义合并（按 ID 去重、内置优先）。
	specs, _ := providers.LoadGenericSpecs(paths.Providers)
	ps := providers.MergeProviders(providers.Builtins(), specs, home)

	var wm *WindowManager
	if defaultLauncherFactory != nil {
		wm = newWindowManagerWithEmit(a, defaultLauncherFactory())
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.opts.Home == "" {
		a.opts.Home = home
	}
	if a.opts.CachePath == "" {
		a.opts.CachePath = paths.CacheIndex
	}
	if a.opts.ChatAttachmentsDir == "" {
		// CachePath 指向 index.json，其父目录即 ~/.kshell/cache
		a.opts.ChatAttachmentsDir = filepath.Join(filepath.Dir(a.opts.CachePath), "chat-attachments")
	}
	if a.opts.ProvidersPath == "" {
		a.opts.ProvidersPath = paths.Providers
	}
	if a.opts.Config.MaxDepth <= 0 {
		a.opts.Config = cfg
	}
	if len(a.opts.Providers) == 0 {
		a.opts.Providers = ps
	}
	if a.opts.Scan == nil {
		a.opts.Scan = discovery.Scan
	}
	if a.opts.Windows == nil {
		a.opts.Windows = wm
	}
	if a.opts.Store == nil {
		store := remote.NewStore(paths.Connections)
		_ = store.Load() // 读不到连接文件不阻断启动，与 TUI 行为一致
		a.opts.Store = store
	}
	if a.opts.Terminals == nil { // 幂等：已注入（测试）或已装配过就不重建，避免丢掉既有终端会话
		a.opts.Terminals = newTerminalManager(a)
	}
	if a.opts.Chats == nil { // 幂等：已注入（测试）或已装配过就不重建
		a.opts.Chats = newChatManager(a, chat.RealBackend{})
	}
	if a.opts.SignalPath == "" {
		a.opts.SignalPath = paths.SignalExit
	}
	if a.opts.SnapshotPath == "" {
		a.opts.SnapshotPath = paths.CacheSnapshot
	}
	if a.opts.ToolsCachePath == "" {
		a.opts.ToolsCachePath = paths.CacheTools
	}
	if a.opts.ProjectsPath == "" {
		a.opts.ProjectsPath = paths.Projects
	}
	if a.opts.Projects == nil {
		store := discovery.NewProjectStore(a.opts.ProjectsPath)
		_ = store.Load() // 读不到/损坏只当空表，不阻断启动（与连接存储同口径）
		a.opts.Projects = store
	}
	if a.opts.HubPath == "" {
		a.opts.HubPath = paths.Hub
	}
	if a.opts.HubStore == nil { // 幂等：已注入（测试）或已装配过就不重建
		store := hub.New(a.opts.HubPath, 0)
		_ = store.Load() // 历史缺失/损坏不阻断启动（与项目表/连接存储同口径）
		store.ClearQueuedStatus()
		a.opts.HubStore = store
	} else {
		// 注入的 store（测试/外部装配）同样清理：重启后内存队列已不存在，
		// 遗留 queued 标记会让消息永远显示「排队中可撤回」却撤回无效。
		a.opts.HubStore.ClearQueuedStatus()
	}
	if a.opts.RequirementsPath == "" {
		a.opts.RequirementsPath = paths.Requirements
	}
	if a.opts.RequirementsStore == nil { // 幂等：已注入（测试）或已装配过就不重建
		store := requirements.New(filepath.Dir(a.opts.RequirementsPath))
		_ = store.Load() // 列表缺失/损坏不阻断启动（与 hub 同口径）
		a.opts.RequirementsStore = store
	}
	if !a.opts.ConfigFileExisted { // 未注入时用真实探测结果；注入 true 的测试场景保持不变
		a.opts.ConfigFileExisted = configFileExisted
	}
	// 存量迁移（DispatchedTo → Project 回填）的工作区来源：项目列表前端可见的
	// 同一份 GetWorkspaces。迁移由 ListRequirements 惰性触发，Startup 时扫描
	// 可能未完成（resolver 返回空列表），此时自动推迟到下次触发；闭包只在
	// 绑定调用（已持锁外）执行，此处仅定义不调用，不会与本函数的 a.mu 死锁。
	if a.opts.RequirementsStore != nil {
		a.opts.RequirementsStore.SetWorkspaceResolver(func() []string {
			ws := a.GetWorkspaces()
			out := make([]string, 0, len(ws))
			for _, w := range ws {
				out = append(out, w.Path)
			}
			return out
		})
	}
	if a.opts.Layout.Config == "" {
		a.opts.Layout = paths
	}
	if a.opts.ThemeCacheDir == "" {
		a.opts.ThemeCacheDir = paths.CacheAppearance
	}
}

// ready 报告选项是否已装配完整（全部走注入或已补齐真实依赖）。
func (o Options) ready() bool {
	return o.Home != "" && o.Scan != nil && o.Windows != nil
}

// reapInterval 是窗口回收轮询间隔。取值需小于宽限期（3s，见 WindowManager.reapGrace）：
// 轮询本身不做判定，只保证宽限期一过、最多再等一个间隔就能把 window:closed 推给前端，
// 前端行状态及时还原；再调小只会增加无效探测（Reap 有宽限期门槛，代价极低）。
const reapInterval = 2 * time.Second

// reapOnce 执行一次窗口回收：Reap 发现死亡窗口后经 onClosed 回调（锁外执行）推送
// window:closed 事件。单次回收与定时循环（reapLoop）分开：前者可测，后者只是 ticker 包装。
func (a *App) reapOnce() {
	wm := a.snapshot().Windows
	if wm == nil {
		return
	}
	wm.Reap()
}

// reapLoop 定期回收死亡终端窗口。与窗口同生命周期，无需取消机制：
// 进程随 Wails 主循环退出，goroutine 一并结束。
func (a *App) reapLoop() {
	ticker := time.NewTicker(reapInterval)
	defer ticker.Stop()
	for range ticker.C {
		a.reapOnce()
	}
}

// StartTray 启动系统托盘（未注入托盘图标或 Wails 上下文未就绪时跳过）。
// systray.Run 独占调用方 goroutine 跑消息循环，必须在 goroutine 里启动。
// macOS 直接跳过：systray 的 darwin 实现会在非主线程再跑一个 [NSApp run]，
// 与 Wails 主线程事件循环冲突触发 SIGTRAP（见 docs/plans/2026-10-11-macos-skip-tray-design.md）。
func (a *App) StartTray() {
	a.mu.Lock()
	icon := a.opts.TrayIcon
	ctx := a.ctx
	if !traySupportedPlatform || len(icon) == 0 || ctx == nil {
		a.mu.Unlock()
		return
	}
	a.trayActive = true
	a.mu.Unlock()

	if capture.Supported {
		// 托盘「截图并复制」与热键共用同一入口（含失败通知与日志）。
		trayScreenshotFn = a.onScreenshotHotkey
		trayGifFn = a.onGifHotkey
		trayCaptureEnabled = func() bool { return a.snapshot().Config.Capture.Enabled }
	}
	goSafe("tray", func() {
		defer func() {
			if v := recover(); v != nil {
				a.markTrayDead()
				panic(v)
			}
		}()
		runTrayFn(icon,
			func() {
				a.setWindowHidden(false)
				runtime.WindowShow(ctx)
			},
			func() { a.quitApp(ctx) },
		)
	})
	// 黑匣子：监视托盘消息循环，死亡瞬间 dump goroutine 栈（tray_watchdog_windows.go）
	startTrayWatchdog()
}

// markTrayDead 在托盘消息循环被 panic 打断后复位 trayActive：
// 否则窗口关闭仍按「隐藏到托盘」处理，但通知区已无图标——进程既召回不了也退不掉。
// 复位后 BeforeClose 的 !trayActive 分支会放行退出，用户至少还能关掉窗口。
func (a *App) markTrayDead() {
	a.mu.Lock()
	a.trayActive = false
	a.mu.Unlock()
	logExit("托盘消息循环 panic 退出，已复位 trayActive")
}

// runTrayFn 是 runTray 的包级变量抽象：测试注入用，避免单测真启动托盘消息循环。
var runTrayFn = runTray

// windowHide 是 runtime.WindowHide 的包级变量抽象：测试注入用，对齐 quitRuntime。
var windowHide = runtime.WindowHide

// windowShow 是 runtime.WindowShow 的包级变量抽象：测试注入用，对齐 windowHide。
var windowShow = runtime.WindowShow

// quitRuntime 是 runtime.Quit 的包级变量抽象：测试注入用。
// Wails 的 runtime.Quit 在 ctx 不带 frontend 值时会 log.Fatalf 直接终止进程，
// 测试里必须替换掉才能安全验证「请求退出」这一步。
var quitRuntime = runtime.Quit

// quitApp 托盘「退出」入口：置退出标记并请求 Wails 退出进程。
// 注意 runtime.Quit 内部会再走一次 BeforeClose（见 wails windows frontend.Quit），
// quitting 标记保证那次调用放行，否则「退出」会被拦截成隐藏窗口、进程永远退不出去。
// scheduleForceExit 兜底：OnShutdown 若卡在关 ConPTY/聊天，托盘图标已消但进程不退。
func (a *App) quitApp(ctx context.Context) {
	logExit("quitApp 请求退出")
	a.mu.Lock()
	a.quitting = true
	a.mu.Unlock()
	quitRuntime(ctx)
	scheduleForceExit(forceExitDelay)
}

// Shutdown 供 Wails OnShutdown 挂载：先撤托盘，再限时清理子资源。
// 清理超时也返回——避免关终端卡住时进程永远留在任务管理器。
// cleanup 在调用方 goroutine 读出后再传入 goroutine：包级变量可能被测试
// 在主 goroutine 改写，goroutine 内不再读它可避免 -race 误报。
func (a *App) Shutdown(ctx context.Context) {
	_ = ctx // 退出清理无取消语义：尽量收干净，但不能无限阻塞进程退出
	log.Printf("退出审计: Shutdown 开始")
	stopHotkey()
	a.abortCaptureOnShutdown()
	quitTrayLoop()
	cleanup := runShutdownCleanup
	done := make(chan struct{})
	go func() {
		defer close(done)
		cleanup(a)
	}()
	select {
	case <-done:
		log.Printf("退出审计: Shutdown 结束（清理完成）")
	case <-time.After(shutdownCleanupTimeout):
		logExit(fmt.Sprintf("Shutdown 清理超时（%.0fs），强制返回", shutdownCleanupTimeout.Seconds()))
	}
}

// runShutdownCleanup 关闭外观监听、文件监视、终端、聊天与 archive hub。
// 包级变量便于测试注入「永挂」场景验证超时。
var runShutdownCleanup = func(a *App) {
	a.mu.Lock()
	if a.appearanceCancel != nil {
		a.appearanceCancel()
		a.appearanceCancel = nil
	}
	a.mu.Unlock()
	a.stopAllFileWatches()
	if m := a.snapshot().Terminals; m != nil {
		for _, t := range m.List() {
			a.cleanupTerminalMCPConfig(t.ID)
		}
		m.CloseAll()
	}
	a.chatBatcher().dispose()
	if m := a.snapshot().Chats; m != nil {
		m.CloseAllConcurrent()
	}
	a.mu.Lock()
	archiveHub := a.archiveHub
	sshHub := a.sshHub
	agentSrv := a.agentSrv
	a.archiveHub = nil
	a.sshHub = nil
	a.agentSrv = nil
	a.mu.Unlock()
	if archiveHub != nil {
		archiveHub.Close()
	}
	if sshHub != nil {
		sshHub.Close()
	}
	if agentSrv != nil {
		agentSrv.Close() // 连发现文件一起删除，CLI 侧据此感知桌面端已退出
	}
	if r := a.wxRuntime(); r != nil { // 微信桥：停长轮询（凭据保留，重启恢复）
		r.Stop()
	}
}

// BeforeClose 供 Wails OnBeforeClose 挂载：默认拦截窗口关闭改为隐藏到托盘（返回 true）。
// 放行（返回 false）的三种情形：托盘「退出」/重启/信号退出期间（quitting）、
// 关闭行为配置为 exit、或托盘未激活（避免窗口有去无回，直接退出）。
func (a *App) BeforeClose(ctx context.Context) bool {
	a.mu.Lock()
	quitting := a.quitting
	behavior := a.opts.Config.CloseBehavior
	trayActive := a.trayActive
	a.mu.Unlock()

	if quitting {
		logExit("BeforeClose 放行（quitting）")
		return false
	}
	if behavior == config.CloseBehaviorExit || !trayActive {
		logExit(fmt.Sprintf("BeforeClose 放行（behavior=%s trayActive=%v）", behavior, trayActive))
		return false
	}
	windowHide(ctx)
	a.setWindowHidden(true)
	return true
}

// OnSecondInstanceLaunch 供 Wails SingleInstanceLock 回调：二次启动时恢复主窗口。
func (a *App) OnSecondInstanceLaunch(_ options.SecondInstanceData) {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil {
		return
	}
	a.setWindowHidden(false)
	windowShow(ctx)
}

// GetCloseBehavior 返回归一化后的关闭行为：exit 原样返回，其余一律 tray（默认）。
func (a *App) GetCloseBehavior() string {
	a.mu.Lock()
	behavior := a.opts.Config.CloseBehavior
	a.mu.Unlock()
	if behavior == config.CloseBehaviorExit {
		return config.CloseBehaviorExit
	}
	return config.CloseBehaviorTray
}

// saveConfig 在 configWriteMu 保护下对内存配置做一次变更并落盘，成功后才提交回内存。
// 统一收口「读 → 改 → Save → 提交」，避免多个 setter 并发时丢失对方字段；
// 未装配 Layout 时返回 errNotReady。
func (a *App) saveConfig(mutate func(*config.Config)) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	a.mu.Lock()
	if a.opts.Layout.Config == "" {
		a.mu.Unlock()
		return errNotReady
	}
	layout := a.opts.Layout
	cfg := a.opts.Config
	a.mu.Unlock()

	mutate(&cfg)
	if err := config.Save(layout, cfg); err != nil {
		return err
	}

	a.mu.Lock()
	a.opts.Config = cfg
	a.mu.Unlock()
	return nil
}

// SetCloseBehavior 校验并持久化关闭行为，立即生效（无需重启）。
// 先写盘成功再提交内存，避免写失败却留下不一致；非法值或未装配 Layout 直接报错且不改状态。
func (a *App) SetCloseBehavior(mode string) error {
	if mode != config.CloseBehaviorTray && mode != config.CloseBehaviorExit {
		return fmt.Errorf("err.desktop.invalid_close_behavior|%s", mode)
	}
	return a.saveConfig(func(cfg *config.Config) { cfg.CloseBehavior = mode })
}

var spawnSelfDelayed = spawnSelfDelayedImpl

// RestartApp 重启应用：安排延迟拉起新实例后走托盘退出路径（释放单实例锁后再启动）。
func (a *App) RestartApp(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := spawnSelfDelayed(exe); err != nil {
		return err
	}
	a.quitApp(ctx)
	return nil
}

// snapshot 加锁拷贝一份选项，调用方在锁外使用副本。
func (a *App) snapshot() Options {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.opts
}

// themeOptions 组装当前颜色模式与主题缓存目录，供 launch 注入。
func (a *App) themeOptions() launch.ThemeOptions {
	o := a.snapshot()
	return launch.ThemeOptions{
		Mode:     appearance.ParseMode(o.Config.Appearance.Mode),
		CacheDir: o.ThemeCacheDir,
	}
}

// modelOptions 组装模型注入 resolver：统一委托 modelresolve，按该工具的
// 每工具平台解析端点/密钥，未映射时回落全局激活平台。不注入模型名——
// 默认模型由 agent 自行决定；settings 配置的模型仅经聊天下拉提供切换。
// 未启用时 Options 返回空；无可用平台时 resolver 存在但解析不命中（不注入）。
func (a *App) modelOptions(toolID string) launch.ModelOptions {
	return a.modelOptionsForQuery(modelresolve.Query{ToolID: toolID})
}

// modelOptionsForCreate 组装本次新建会话的模型选项：createModel 非空时作为
// 显式模型 ID 传入（保留 kshell:<platID>: 前缀的跨平台语义），供 Claude
// settings 注入 ANTHROPIC_MODEL。空 createModel = 不注入模型名（no-default-model）。
func (a *App) modelOptionsForCreate(toolID, createModel string) launch.ModelOptions {
	return a.modelOptionsForQuery(modelresolve.Query{ToolID: toolID, ModelID: createModel})
}

// modelOptionsForSession 组装恢复历史会话的模型选项：按会话真实模型反查平台
// （claude 取 JSONL 尾部，opencode 查会话级 state），反查不中再回落每工具/
// 全局平台。opencode state 记的是原生 ID "kshell-<platID>/<model>"，
// 归一成显式跨平台 Query.ModelID（平台最高优先级）；其他形态维持
// SessionModel 反查。模型注入关闭时短路，避免白读 256KB JSONL 尾部。
func (a *App) modelOptionsForSession(s providers.Session) launch.ModelOptions {
	if !a.snapshot().Config.Model.Enabled {
		return launch.ModelOptions{}
	}
	q := modelresolve.Query{ToolID: s.ToolID}
	sm := a.sessionModelFor(s)
	if s.ToolID == "opencode" {
		if id, ok := openCodeExplicitModelID(sm); ok {
			q.ModelID = id
		} else {
			q.SessionModel = sm
		}
	} else {
		q.SessionModel = sm
	}
	return a.modelOptionsForQuery(q)
}

// modelOptionsForQuery 是 modelOptions 系列的统一出口：取配置快照与代理来源，
// 委托 modelresolve.Options。wxProxy 为空（零值 App）时回落到进程内单例。
func (a *App) modelOptionsForQuery(q modelresolve.Query) launch.ModelOptions {
	px := a.wxProxy
	if px == nil {
		px = workbuddyproxy.Get()
	}
	return modelresolve.Options(a.snapshot().Config.Model, q, px)
}

// permissionOptions 组装权限注入：bypass 时按工具追加跳过确认参数。
func (a *App) permissionOptions() launch.PermissionOptions {
	return launch.PermissionOptions{Bypass: a.snapshot().Config.PermissionMode == config.PermissionModeBypass}
}

// ScanSessions 触发一次会话扫描（已在扫则排队复扫），立即返回最近一次结果；
// 前端首次调用拿到 nil 属正常，等 "scan:done" 事件后再刷新。
// 未就绪（装配未完成）时返回 errNotReady 且不触发扫描。
func (a *App) ScanSessions() (*discovery.Result, error) {
	a.mu.Lock()
	res := a.result
	started := false
	if !a.opts.ready() {
		a.mu.Unlock()
		return res, errNotReady
	}
	if a.scanning {
		a.pendingScan = true // 本轮结束后自动再扫，避免新建会话的延迟重扫被丢掉
	} else {
		a.scanning = true
		started = true
	}
	a.mu.Unlock()

	if started {
		goSafe("scan", a.runScan)
	}
	return res, nil
}

// runScan 执行一次扫描并推送 "scan:done" 事件（无论成败，前端据此刷新）。
// 失败时保留上一次成功结果，避免一次瞬时失败让已知会话/工作区全面失联。
// 若扫描期间又有 ScanSessions 请求（pendingScan），本轮结束后立即再扫一轮。
func (a *App) runScan() {
	defer a.scanPanicGuard()
	start := time.Now()
	o := a.snapshot()
	if !o.ready() {
		a.finishScan(false)
		a.Emit("scan:done", map[string]any{"failed": 0, "error": errNotReady.Error()})
		return
	}
	tools := discovery.DetectAllCached(o.Home, o.Providers, o.ToolsCachePath)
	a.publishDetectedTools(tools)
	res, err := o.Scan(o.Home, o.Providers, o.CachePath, discovery.ScanOptions{
		Roots:    o.Config.ScanRoots,
		MaxDepth: o.Config.MaxDepth,
		Exclude:  o.Config.Exclude,
	})
	sessions, failed := 0, 0
	if res != nil {
		sessions, failed = len(res.Sessions), len(res.Failed)
	}
	log.Printf("scan: 耗时 %s 会话=%d 失败=%d err=%v",
		time.Since(start).Round(time.Millisecond), sessions, failed, err)

	// 项目表要叠加在「原始扫描结果」上：先记原始，再算给前端看的列表。
	// os.Stat 逐个判断目录存在性，放在锁外做。
	var raw []discovery.Workspace
	if err == nil && res != nil {
		raw = res.Workspaces
		res.Workspaces = a.presentWorkspaces(discovery.ApplyProjects(raw, o.Projects, nil))
	}

	prevIDs := make(map[string]bool)
	var savedTools []discovery.Tool
	// 用闭包 + defer 解锁：锁内一旦 panic，a.mu 不能被永久占住，
	// 否则 scanPanicGuard 里的 finishScan 会自锁死（整个 App 随之冻死）。
	func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		// 上轮扫描已存在的会话 ID：只有「本轮新发现」的会话才可能对应运行中的新建终端/聊天
		// （新建动作发生在上轮扫描之后），否则工作区里任意旧会话都会被误绑。
		// 在锁内读取 a.result：runScan 是唯一写者，但读也必须持锁避免与其它 goroutine 竞争。
		if a.result != nil {
			for _, s := range a.result.Sessions {
				prevIDs[s.ID] = true
			}
		}
		if a.keepInstallTools {
			// 安装/卸载在本轮扫描开始之后写过 DetectAll 结果。开头的 DetectAllCached
			// 是旧快照，覆盖回去会让设置页在 scan:done 后仍看到安装前的按钮。
			a.keepInstallTools = false
		}
		if err == nil {
			a.result = res
			a.rawWorkspaces = raw
			a.scanned = true
		}
		a.wakeScanWaitersLocked()
		savedTools = append([]discovery.Tool(nil), a.tools...)
	}()

	// 落盘快照（锁外写文件）；失败只影响下次启动的秒开体验，不影响本次结果。
	// 工具表用锁内保留的那份，避免把已丢弃的旧探测结果写进快照。
	if err == nil {
		a.saveSnapshot(res, raw, savedTools)
	}

	// 扫描发现的会话回填到运行中的新建终端/聊天：新建时磁盘上还没有会话记录，
	// Info 只有占位标题、SessionID 为空；不回填则页签无法区分任务、「恢复/切换」判断失灵。
	// 已绑定的会话还会同步标题（首轮常为空，用户发消息后才有真实标题）。
	attached := 0
	if err == nil && res != nil {
		attached = a.attachDiscoveredSessions(res.Sessions, prevIDs)
	}

	ev := map[string]any{"failed": 0}
	if err != nil {
		ev["error"] = err.Error()
	}
	if res != nil {
		ev["sessions"] = res.Sessions
		ev["workspaces"] = res.Workspaces
		ev["failed"] = len(res.Failed)
	}
	if attached > 0 {
		ev["attached"] = true // 前端据此重取终端/聊天镜像
	}
	// 先推事件再决定是否复扫：前端能立刻吃到本轮结果；复扫在独立 goroutine，不挡事件。
	followUp := a.finishScan(true)
	a.Emit("scan:done", ev)
	if followUp {
		goSafe("scan", a.runScan)
	}
}

// publishDetectedTools 在会话扫描之前把 DetectAll 结果交给 GetTools。
// keepInstallTools 时保留安装/卸载刚写的表，只标记本轮探测已完成。
// 发布后对残缺安装尝试自动修复（门控与防重入全在 maybeAutoRepair 内）。
func (a *App) publishDetectedTools(tools []discovery.Tool) {
	a.mu.Lock()
	if !a.keepInstallTools {
		a.tools = tools
	}
	current := a.tools
	a.toolsReady = true
	a.wakeScanWaitersLocked() // ensureToolsReady 等待者也要被唤醒
	a.mu.Unlock()
	a.Emit("tools:updated")
	a.maybeAutoRepair(current)
	// 首轮探测完成后同步一次：重启即可把 ActiveModel/平台列表写入 Claude settings。
	a.agentModelsSyncOnce.Do(func() { a.syncAgentModels() })
}

// scanPanicGuard 由 runScan 在开头 defer：扫描 panic 被 goSafe 拦下后，必须先把
// 「扫描中」状态收尾并通知前端，否则页面永远转圈；然后把 panic 原样抛回给 goSafe 记录栈。
func (a *App) scanPanicGuard() {
	v := recover()
	if v == nil {
		return
	}
	a.finishScan(false)
	a.Emit("scan:done", map[string]any{"failed": 0, "error": fmt.Sprintf("scan panic: %v", v)})
	panic(v)
}

// finishScan 结束本轮扫描标志。keepBusyOnPending 为 true 且有排队请求时保持 scanning，
// 由调用方立刻再启一轮；返回是否需要复扫。
func (a *App) finishScan(keepBusyOnPending bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	followUp := a.pendingScan
	a.pendingScan = false
	if followUp && keepBusyOnPending {
		// scanning 保持 true，避免间隙里第三方再开并行扫描
		return true
	}
	a.scanning = false
	return followUp
}

// attachDiscoveredSessions 把本轮扫描新发现的会话逐条尝试绑定到新建终端/聊天，
// 并对已绑定会话同步标题。返回发生绑定或标题更新的次数。
// prevIDs 是上轮扫描已存在的会话 ID 集合：其中的会话不再做首次绑定（见 runScan 内注释），
// 但仍走标题同步——首轮绑定时标题常为空，后续落盘后要能刷新页签。
func (a *App) attachDiscoveredSessions(sessions []providers.Session, prevIDs map[string]bool) int {
	o := a.snapshot()
	changed := 0
	for _, s := range sessions {
		if !prevIDs[s.ID] {
			if o.Terminals != nil && o.Terminals.AttachSession(s.ID, s.Workspace, s.ToolID, s.Title, s.Messages, s.CreatedAt) {
				changed++
				a.backfillHubSessionIDByTerminal(o.Terminals, s.ID)
			}
			if o.Chats != nil && o.Chats.AttachSession(s.ID, s.Workspace, s.ToolID, s.Title, s.Messages, s.CreatedAt) {
				changed++
				a.backfillHubSessionID(o.Chats, s.ID)
			}
		}
		if o.Terminals != nil && o.Terminals.UpdateSessionTitle(s.ID, s.Title, s.Messages) {
			changed++
		}
		if o.Chats != nil && o.Chats.UpdateSessionTitle(s.ID, s.Title, s.Messages) {
			changed++
		}
	}
	// 扫描完成后对 live 中仍缺 sessionId 的消息做 orphan 回填（标题/邻近）。
	a.backfillHubMissingSessionIDs(sessions)
	a.flushPendingArchive()
	return changed
}

// backfillHubSessionID 在扫描把磁盘会话绑定到新建聊天后，回填 hub 历史消息的
// SessionID 快照：新建会话落盘欢迎词时还没有磁盘 ID，若不回填，会话关闭或
// 重启后 AgentHub 的「继续 / 引用」只能靠标题猜测（新建占位标题与磁盘
// summary 不一致，必然失败），无法精确 resume 原会话。
func (a *App) backfillHubSessionID(m *chat.Manager, sessionID string) {
	store := a.snapshot().HubStore
	if store == nil || sessionID == "" {
		return
	}
	chatID := ""
	for _, info := range m.List() {
		// 只服务新建会话（欢迎词落盘时还没有磁盘 ID）；KindSession 由
		// recordHubUserMessageStatus 落盘时已带快照，无需也不应回填。
		if info.Kind == chat.KindNew && info.SessionID == sessionID {
			chatID = a.originalChatID(info.ID) // hub 落盘统一链头 ID
			break
		}
	}
	if chatID == "" {
		return
	}
	if store.BackfillSessionID(chatID, sessionID) > 0 {
		a.Emit("hub:changed")
	}
}

// backfillHubSessionIDByTerminal 终端 AttachSession 后按 termKey 回填：
// hook 通道消息常无 ChatID，只有 new:N，必须靠 Key 对齐才能补 sessionId。
func (a *App) backfillHubSessionIDByTerminal(tm *terminal.Manager, sessionID string) {
	store := a.snapshot().HubStore
	if store == nil || tm == nil || sessionID == "" {
		return
	}
	termKey := ""
	for _, info := range tm.List() {
		if info.SessionID == sessionID {
			termKey = info.Key
			break
		}
	}
	if termKey == "" {
		return
	}
	if store.BackfillSessionIDByTermKey(termKey, sessionID) > 0 {
		a.Emit("hub:changed")
	}
}

// backfillHubMissingSessionIDs 用本轮扫描的磁盘会话给 live 里仍缺 sessionId
// 的消息补快照（session: 前缀 / 标题精确 / 邻近唯一）。
func (a *App) backfillHubMissingSessionIDs(sessions []providers.Session) {
	store := a.snapshot().HubStore
	if store == nil || len(sessions) == 0 {
		return
	}
	refs := make([]hub.DiskSession, 0, len(sessions))
	for _, s := range sessions {
		refs = append(refs, hub.DiskSession{
			ID: s.ID, ToolID: s.ToolID, Workspace: s.Workspace,
			Title: s.Title, UpdatedAt: s.UpdatedAt,
		})
	}
	if store.BackfillMissingSessionIDs(refs) > 0 {
		a.Emit("hub:changed")
	}
}

// knownSessionIDs 当前扫描结果里的磁盘会话 ID（打开新建页签时快照，防止把左侧已有会话绑上去）。
func (a *App) knownSessionIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.result == nil {
		return nil
	}
	ids := make([]string, 0, len(a.result.Sessions))
	for _, s := range a.result.Sessions {
		if s.ID != "" {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// scanReadyTimeout 是「等首轮扫描结果」的上限。真实扫描通常几百毫秒，
// 超时只是兜底：结果始终没就绪就按不存在处理，不让绑定调用无限挂起。
const scanReadyTimeout = 3 * time.Second

// wakeScanWaitersLocked 唤醒所有等首轮扫描结果的 goroutine（ensureScanReady /
// ensureToolsReady 的 channel 订阅者）。调用方持锁。close 语义保证只唤醒一次。
func (a *App) wakeScanWaitersLocked() {
	if a.scanNotify != nil {
		close(a.scanNotify)
		a.scanNotify = nil
	}
}

// scanNotifyCh 返回扫描完成通知 channel（已关的 channel 读取立即返回，幂等安全）。
func (a *App) scanNotifyCh() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.scanNotify == nil {
		a.scanNotify = make(chan struct{})
	}
	return a.scanNotify
}

// ensureScanReady 等待本进程的首轮真实扫描结果就绪：尚未扫完且依赖已装配时触发一轮
// 扫描（可能已在后台进行，不重复触发），channel 等待结果落位后返回。
// 已扫完（scanned）立即返回——本方法只兜底「应用刚启动还没扫完」，
// 不为「结果里确实没有」的场景再做全量扫描，避免无谓等待。
// 注意：启动时用快照灌入的 result 不算「已扫完」，否则新出现的工作区/会话会被判为不存在。
func (a *App) ensureScanReady() {
	deadline := time.Now().Add(scanReadyTimeout)
	for {
		a.mu.Lock()
		if (a.result != nil && a.scanned) || !a.opts.ready() {
			a.mu.Unlock()
			return
		}
		started := false
		if !a.scanning {
			a.scanning = true
			started = true
		}
		a.mu.Unlock()
		if started {
			goSafe("scan", a.runScan)
		}
		notify := a.scanNotifyCh()
		select {
		case <-notify:
			// 扫描完成：下一轮循环检查就绪状态
		case <-time.After(time.Until(deadline)):
			return
		}
	}
}

// ensureToolsReady 等待本进程完成过一次 DetectAll。会话扫描可能仍在跑：
// 工具表与会话列表解耦，避免新建会话下拉被长扫描挡住。
func (a *App) ensureToolsReady() {
	deadline := time.Now().Add(scanReadyTimeout)
	for {
		a.mu.Lock()
		if a.toolsReady || !a.opts.ready() {
			a.mu.Unlock()
			return
		}
		started := false
		if !a.scanning {
			a.scanning = true
			started = true
		}
		a.mu.Unlock()
		if started {
			goSafe("scan", a.runScan)
		}
		notify := a.scanNotifyCh()
		select {
		case <-notify:
		case <-time.After(time.Until(deadline)):
			return
		}
	}
}

// GetWorkspaces 返回当前项目列表（未扫完时为空切片）。
// 每次都从**原始扫描结果**叠加项目表算出，因此「添加/删除/还原」后不必等重扫即可生效；
// 派生结果每次都是新切片，调用方可以放心改。
func (a *App) GetWorkspaces() []discovery.Workspace {
	a.mu.Lock()
	raw, st := a.rawWorkspaces, a.opts.Projects
	a.mu.Unlock()
	return a.presentWorkspaces(discovery.ApplyProjects(raw, st, nil))
}

// GetSessions 返回最近一次扫描的会话列表（未扫完时为空切片）。
// 与 ScanSessions 不同，本方法只读缓存、不触发新的后台扫描，
// 供前端会话列表反复刷新用，避免和 scan:done 事件形成循环。
// 返回值是共享切片：Result 整体替换、替换后只读，调用方不得原地修改。
func (a *App) GetSessions() []providers.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.result == nil {
		return []providers.Session{}
	}
	return a.result.Sessions
}

// SessionPreview 是历史会话的只读 Markdown 正文（全量，不截断）。
type SessionPreview struct {
	Markdown string
}

// GetSessionPreview 按会话 ID 抽取对话 Markdown，供预览区只读展示。
func (a *App) GetSessionPreview(id string) (SessionPreview, error) {
	s, _, ok := a.sessionByIDReady(id)
	if !ok {
		return SessionPreview{}, errSessionNotFound
	}
	md, err := providers.FormatSessionMarkdown(s)
	if err != nil {
		return SessionPreview{}, err
	}
	return SessionPreview{Markdown: md}, nil
}

// ResumeSession 恢复指定会话：弹出新终端窗口并在其中启动 agent CLI。
// 同一标题的窗口已存在时复用聚焦，不会重复弹窗。
func (a *App) ResumeSession(id string) error {
	s, tools, ok := a.sessionByIDReady(id)
	if !ok {
		return errSessionNotFound
	}
	// ACPOnly 会话（如 Cursor acp-sessions 来源）在 TUI chats 库里没有对应
	// 记录，resume 会静默起全新会话丢上下文：拒绝弹终端窗并返回稳定错误 key。
	if shouldBlockTerminalFallback(s) {
		return errSessionACPOnly
	}
	o := a.snapshot()
	l, toolID, err := a.launchForSession(s, tools)
	if err != nil {
		return err
	}
	return a.launchWindow(o.Windows, l, toolID, s.Title)
}

// NewSession 在指定工作区新建会话（wsID 为工作区路径）。
// 工具交给 launch 选工作区首选（等价于 NewSessionWithTool 的 toolID 为空）。
func (a *App) NewSession(wsID string) error {
	return a.NewSessionWithTool(wsID, "")
}

// FocusSession 聚焦指定会话已打开的终端窗口；未打开过返回 false。
func (a *App) FocusSession(id string) bool {
	s, _, ok := a.sessionByID(id)
	if !ok {
		return false
	}
	o := a.snapshot()
	if o.Windows == nil {
		return false
	}
	return o.Windows.Focus(o.Windows.TerminalTitle(s.Title))
}

// launchWindow 把启动描述转成窗口内的 PowerShell 语句并弹窗。
// 注意不走 launcher.Build 的 shim 解析：弹出的窗口本身就是 PowerShell，
// .ps1 CLI 用 & 调用运算符即可原生执行，无需转 .cmd。
// termKey 用 window:<标题> 前缀：外部窗口没有终端页签，前端按此前缀自行决定去向。
func (a *App) launchWindow(wm *WindowManager, l providers.Launch, toolID, titleText string) error {
	if wm == nil {
		return errNotReady
	}
	applyNotifyLaunch(&l, toolID, "window:"+titleText, l.Dir)
	return wm.LaunchSession(l.Dir, titleText, psStatement(l.Path, l.Args, l.Env))
}

// psStatement 生成在已打开的 PowerShell 窗口里执行 CLI 的语句：先设 $env: 变量，再
// & 'bin' 'arg1'（调用运算符 + 单引号字面量，内嵌单引号双写转义）。
func psStatement(bin string, args []string, env map[string]string) string {
	s := ""
	for _, kv := range providers.EnvList(env) {
		i := strings.IndexByte(kv, '=')
		s += "$env:" + kv[:i] + " = " + psQuote(kv[i+1:]) + "; "
	}
	s += "& " + psQuote(bin)
	for _, arg := range args {
		s += " " + psQuote(arg)
	}
	return s
}

func (a *App) sessionByID(id string) (providers.Session, []discovery.Tool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.result != nil {
		for _, s := range a.result.Sessions {
			if s.ID == id {
				return s, a.tools, true
			}
		}
	}
	// 远端扫描缓存（ScanRemoteSessions）不进本地 result.Sessions
	for _, list := range a.remoteSessions.byRef {
		for _, s := range list {
			if s.ID == id {
				return s, a.tools, true
			}
		}
	}
	return providers.Session{}, nil, false
}

// workspaceByID 按路径查工作区。本地路径匹配走 discovery.NormalizePath；
// ssh:// Ref 绝不能走 filepath.Clean（Windows 会把协议弄坏），按 Ref 精确比较。
func (a *App) workspaceByID(id string) (discovery.Workspace, []discovery.Tool, bool) {
	kind, connID, remotePath, err := discovery.ParseWorkspaceRef(id)
	if err == nil && kind == discovery.KindSSH {
		ref := discovery.FormatSSHRef(connID, remotePath)
		a.mu.Lock()
		tools := a.tools
		var found discovery.Workspace
		ok := false
		if a.result != nil {
			for _, ws := range a.result.Workspaces {
				if ws.Path == ref {
					found, ok = ws, true
					break
				}
				if ws.Kind == discovery.KindSSH && ws.ConnID == connID {
					rp := ws.RemotePath
					if rp == "" {
						rp = ws.Path
					}
					if discovery.NormalizeRemotePath(rp) == remotePath {
						found = ws
						found.Path = ref
						found.RemotePath = remotePath
						ok = true
						break
					}
				}
			}
		}
		st := a.opts.Projects
		a.mu.Unlock()
		if ok {
			return found, tools, true
		}
		// 项目表已登记但尚未呈现时仍允许启动
		if st != nil {
			for _, e := range st.ManualEntries() {
				if e.Kind == discovery.KindSSH && e.ConnID == connID &&
					discovery.NormalizeRemotePath(e.Path) == remotePath {
					return synthesizeSSHWorkspace(connID, remotePath), tools, true
				}
			}
		}
		return discovery.Workspace{}, nil, false
	}

	want := discovery.NormalizePath(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.result != nil {
		for _, ws := range a.result.Workspaces {
			if discovery.NormalizePath(ws.Path) == want {
				return ws, a.tools, true
			}
		}
	}
	return discovery.Workspace{}, nil, false
}

// workspaceByIDReady 在 workspaceByID 基础上兜底「首轮扫描未完成」：
// 查不到时等一轮扫描（最多 scanReadyTimeout）再查一次，避免应用刚启动、
// 前端持久化页签立即点新建/终端时误报工作区不存在。
func (a *App) workspaceByIDReady(id string) (discovery.Workspace, []discovery.Tool, bool) {
	if ws, tools, ok := a.workspaceByID(id); ok {
		return ws, tools, true
	}
	a.ensureScanReady()
	return a.workspaceByID(id)
}

// sessionByIDReady 在 sessionByID 基础上兜底「首轮扫描未完成」，语义同 workspaceByIDReady。
func (a *App) sessionByIDReady(id string) (providers.Session, []discovery.Tool, bool) {
	if s, tools, ok := a.sessionByID(id); ok {
		return s, tools, true
	}
	a.ensureScanReady()
	return a.sessionByID(id)
}

// Emit 对外转发事件（窗口关闭回调等内部使用；未就绪时静默丢弃）。
func (a *App) Emit(name string, data ...any) {
	// 截图收尾链路（capture:done/status）多次出现「上一条日志之后静默退出」；
	// 在真正下发前留一条面包屑，崩溃后最后一行即可定位到具体事件。
	if strings.HasPrefix(name, "capture:") {
		log.Printf("capture: 发送事件 %s", name)
		// 收尾两个事件是历史静默退出的边界：加返回面包屑，区分「死在 Emit 里」
		// 与「Emit 已返回、死在后一步」。
		if name == "capture:done" || name == "capture:status" {
			defer log.Printf("capture: 事件返回 %s", name)
		}
	}
	emit := a.snapshot().Emit
	if emit == nil {
		return
	}
	// 打开型事件（capture:overlay/capture:gifpreview）走单一目标：原生窗承载时只发原生窗，
	// 否则（未启用原生）发主窗。若两边都发，主窗会在后台重复挂载一份全屏
	// 浮层/预览，attach 显示主窗后会露出这份陈旧浮层。其余事件一律走主窗。
	if captureWindowEvents[name] {
		if a.captureNativeActive() {
			a.dispatchToNative(name, data...)
			return
		}
		emit(name, data...)
		return
	}
	emit(name, data...)
}
