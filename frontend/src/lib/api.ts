// 手写的 Wails 绑定调用封装：不依赖 `wails generate module` 的生成产物，
// 通过 window.go.desktop.App 动态调用 internal/desktop.App 的绑定方法，
// 事件用 wailsjs/runtime 的 EventsOn 监听。后续任务可整体替换为生成绑定。
//
// 注意命名空间：Wails v2 按「结构体定义所在包」生成运行时绑定路径——
// App 定义在 internal/desktop 包，所以是 window.go.desktop.App（不是 main.App），
// 见 wailsjs/go/desktop/App.js 的生成产物（window['go']['desktop']['App']）。
import { EventsOn } from '../../wailsjs/runtime/runtime';
import { bumpTerminalBusy, suppressTerminalBusy } from '../state/terminalBusy';
import type { AppearanceInfo } from './appearance';
import type { ToolModelOption } from './agenthubDefaults';

// 绑定不可用的统一错误 key：Error.message 经 backendError/translateBackend 翻译后展示。
const ERR_NO_BINDING = 'err.backend.binding_missing';

// discovery.Workspace 的 JSON 形态（internal/discovery/workspaces.go）
export interface Workspace {
  Path: string;
  Name: string;
  LastUsed: string; // JSON 序列化后的 RFC3339 时间
  SessionCount: number;
  ToolCounts: Record<string, number>;
  Source: string; // sessions | git | manual
  Kind?: string; // local | ssh；缺省视为 local
  ConnID?: string;
  ConnName?: string;
  RemotePath?: string; // 仅 ssh：远端绝对路径；Path 对 ssh 为 FormatSSHRef
}

// desktop.RemoteDirEntryView / RemoteDirListView（internal/desktop/projects.go）
export interface RemoteDirEntry {
  name: string;
  isDir: boolean;
  size: number;
  modTime: string; // RFC3339
}

export interface RemoteDirList {
  dir: string;
  entries: RemoteDirEntry[];
}

// providers.Session 的 JSON 形态（internal/providers/provider.go）
export interface Session {
  ID: string;
  ToolID: string;
  Workspace: string;
  Title: string;
  CreatedAt: string; // RFC3339
  UpdatedAt: string; // RFC3339
  Messages: number;
  Path: string;
  // 列表级内容预览：首条真实用户消息的单行截断文本。opencode 提供，其余工具缺省（UI 不渲染）。
  Preview?: string;
  // 仅 ACP 激活的会话（如 Cursor acp-sessions 来源，终端 resume 会丢上下文）；
  // live 行（Path 以 live: 开头）不带该字段。
  ACPOnly?: boolean;
}

/** GetSessionPreview 返回的只读对话 Markdown（全量，不截断） */
export interface SessionPreview {
  Markdown: string;
}

// "scan:done" 事件 payload（internal/desktop/app.go runScan）；
// 失败时可能只有 error 字段，workspaces 等字段缺省。
export interface ScanDonePayload {
  sessions?: unknown[];
  workspaces?: Workspace[];
  failed?: number;
  error?: string;
  /** Go 侧绑定/同步了终端或聊天标题时为 true，前端据此重取镜像 */
  attached?: boolean;
}

// workspace.Node 的 JSON 形态（internal/workspace/tree.go）。
// 注意：Go 侧 ListFiles 只填充当前层子项，Children 字段无意义，
// 前端目录懒加载必须再次调 listFiles(wsPath, 子目录相对路径)。
export interface FileNode {
  Name: string;
  Path: string; // 绝对路径
  IsDir: boolean;
  Expanded: boolean;
  Loaded: boolean;
}

// workspace.Preview 的 JSON 形态（internal/workspace/preview.go）；
// Lines 已带 "NNNN │ " 行号前缀，前端直接渲染、不要再加行号。
// Text 为无行号原文（桌面端渲染用）；二进制时为空。
export interface FilePreview {
  Lines: string[];
  Text?: string;
  Truncated: boolean;
  Binary: boolean;
  Info: string;
}

// desktop.FileBytes 的 JSON 形态（internal/desktop/files_bytes.go）。
// AbsPath 仅本地工作区有值（SSH 远程为空），供 HTML 浏览页签算 <base> 地址。
export interface FileBytes {
  Base64: string;
  Mime: string;
  Size: number;
  AbsPath: string;
}

// remote.Result 的 JSON 形态（internal/remote/exec.go）；
// Duration 是 Go time.Duration 的 JSON 序列化值（纳秒数）。
export interface RemoteResult {
  Stdout: string;
  Stderr: string;
  ExitCode: number;
  Duration: number;
}

// discovery.Tool 的 JSON 形态（internal/discovery/tools.go）。
// Source: path / install-dir / config-dir（config-dir = 只检测到配置目录，没有可执行程序）
// Auth: 登录态三态 in / out / unknown（后端 GetTools 出口归一化，总有值；
//       旧事件快照可能缺字段，读取时按 undefined 兜底成 unknown）
export interface ToolInfo {
  ID: string;
  Name: string;
  BinPath: string;
  Version: string;
  Installed: boolean;
  Source: string;
  Auth?: string;
  // Broken：Installed 但没有任何可执行入口（config-dir 兜底），安装残缺。
  Broken?: boolean;
  ACP?: { Available: boolean; Source: string; BinPath?: string; Package?: string };
}

// terminal.Info 的 JSON 形态（internal/terminal/manager.go）。
// Kind: session（恢复历史会话）/ new（工作区新开 agent）/
//       shell（预览区本地命令行）/ ssh（预览区远程 SSH）
// Status: running | exited
// Key: 终端 manager 的 key（session:<id> / new:<n>），通知气泡按 termKey 定位页签用。
export interface TerminalInfo {
  ID: string;
  Key?: string;
  Kind: string;
  SessionID: string;
  ConnID?: string;
  Workspace: string;
  Title: string;
  ToolID: string;
  Status: string;
  ExitCode: number;
  Cols: number;
  Rows: number;
  /** 用户已提交过输入；新建会话据此立刻出现在列表里 */
  Prompted?: boolean;
}

// remote.Connection 的 JSON 形态（internal/remote/store.go）。
// Source: sshconfig / env / spring / deploy / docs / manual
export interface SshConnection {
  ID: string;
  Name: string;
  Host: string;
  User: string;
  Port: number;
  IdentityFile: string;
  /** 明文密码；落盘 connections.yaml（用户知情选择） */
  Password: string;
  Workspace: string;
  Source: string;
  SourceFile: string;
  Verified: boolean;
  AllowAgent?: boolean;
}

// clients.ClientCandidate 的 JSON 形态（internal/remote/clients/clients.go）
export interface SshClientCandidate {
  Name: string;
  Host: string;
  User: string;
  Port: number;
  IdentityFile: string;
  Source: string;
  SourceFile: string;
  Password: string;
  NeedsPassword: boolean;
  Confidence: string; // high | medium | low
}

// workspace.SearchHit 的 JSON 形态（internal/workspace/search.go）：
// Node 内嵌字段 + '/' 分隔的相对路径（前端展示「文件名 + 所在目录」用）。
export interface SearchHit extends FileNode {
  RelPath: string;
}

// workspace.EditContent 的 JSON 形态（internal/workspace/editfile.go）：
// Text 一律 \n 归一，EOL 记录原行尾（"lf"|"crlf"），保存时按原样还原。
export interface EditContent {
  Text: string;
  EOL: string;
  Size: number;
}

// desktop.DeletedProjectView 的 JSON 形态（internal/desktop/projects.go）：
// 回收站条目 = 逻辑删除的项目 + 删除时间 + 目录是否仍存在于磁盘。
export interface DeletedProject {
  path: string;
  name: string;
  at: string; // RFC3339，前端自行本地化展示
  exists: boolean;
}

// desktop.GitStatusResult 的 JSON 形态（internal/desktop/files.go）：
// Status 键为 git 原生输出的 '/' 分隔相对路径，值见 workspace.GitStatus 的状态码。
export type GitStatusCode =
  | 'modified'
  | 'added'
  | 'deleted'
  | 'renamed'
  | 'untracked'
  | 'conflicted'
  | 'ignored';
export interface GitStatusResult {
  Status: Record<string, string>;
  IsRepo: boolean;
  Branch?: string;
  DirBranches?: Record<string, string>;
}

export type GitDiffSide = 'working' | 'staged';

export interface GitSCMRepo {
  Rel: string;
  Path: string;
  Branch: string;
}

export interface GitSCMEntry {
  Path: string;
  X: string;
  Y: string;
  Staged: boolean;
  Unstaged: boolean;
  Untracked: boolean;
  Conflicted: boolean;
}

export interface GitSCMStash {
  Index: number;
  Message: string;
}

export interface GitSCMSnapshot {
  IsRepo: boolean;
  RepoRel: string;
  Branch: string;
  /** 仓库全部 remote；null 表示无 remote */
  Remotes: string[] | null;
  /** 生效同步源（后端按 origin→upstream→第一个解析后回传） */
  SyncRemote: string;
  HasUpstream: boolean;
  Ahead: number;
  Behind: number;
  Repos: GitSCMRepo[] | null;
  Entries: GitSCMEntry[] | null;
  Stashes: GitSCMStash[] | null;
}

export interface GitDiffResult {
  Text: string;
  Binary: boolean;
  Untracked: boolean;
}

export interface GitLogCommit {
  Hash: string;
  Parents: string[] | null;
  Author: string;
  Email: string;
  Date: string;
  Subject: string;
  Decorations: string[] | null;
}

export interface GitRef {
  Name: string;
  Short: string;
  Kind: string;
  Current: boolean;
}

export interface GitCommitStat {
  Files: number;
  Insertions: number;
  Deletions: number;
}

// chat.Info 的 JSON 形态（internal/chat/types.go）
export interface ChatInfo {
  ID: string;
  /** 聊天 manager 的 key（session:<id> / new:<n>），通知气泡按 termKey 定位页签用 */
  Key?: string;
  Kind: string; // session | new
  SessionID: string;
  Workspace: string;
  Title: string;
  ToolID: string;
  Status: string; // starting | ready | running | exited
  ExitCode: number;
  Error: string;
  /** 用户已发送过消息；新建会话据此立刻出现在列表里 */
  Prompted?: boolean;
  /** 重建标记：仅 chat:meta 推送可能为 true，前端须重置该 ID 的 Seq 门控并重拉历史 */
  Rebuilt?: boolean;
}

export interface ChatToolCall {
  ToolCallID: string;
  Name?: string;
  Title?: string;
  Kind?: string;
  Status?: string;
  Content?: unknown[];
  RawInput?: unknown;
  RawOutput?: unknown;
}

export interface ChatPlanEntry {
  Content: string;
  Priority?: string;
  Status?: string;
}

export interface ChatAttachmentMeta {
  Name?: string;
  MimeType?: string;
  // Kind: image（图片，Path 为落盘缓存绝对路径，可直接预览）| file（资源链接/落盘文件）
  Kind?: 'image' | 'file';
  // Path：图片/内嵌资源落盘缓存绝对路径
  Path?: string;
  // URI：resource_link 原始 URI（file:///... 或 http 等其它协议）
  URI?: string;
}

// chat.QueueItem 的 JSON 形态（internal/chat/types.go）：忙时排队待投递的一条
// 用户消息。ID 是会话内稳定标识（Hub 来源复用消息 ID，本地入队为 qN）。
export interface ChatQueueItem {
  ID: string;
  HubMsgID?: string;
  Text: string;
  Attachments?: ChatAttachmentMeta[];
}

// chat.Update 的 JSON 形态
export interface ChatUpdate {
  Seq: number;
  Type: string; // user | assistant | thought | tool | plan | commands | turn_done | error
  MessageID?: string;
  Text?: string;
  ToolCallID?: string;
  Tool?: ChatToolCall;
  Plan?: ChatPlanEntry[];
  StopReason?: string;
  Attachments?: ChatAttachmentMeta[];
  // ViaHub 标记该 user 消息由 AgentHub 投递（代发），消息卡片渲染「由 AgentHub 自动发送」标签
  ViaHub?: boolean;
}

// chat.ModelsView / chat.Command 的 JSON 形态（internal/chat/types.go）
export interface ChatModelInfo {
  ID: string;
  Name: string;
  Description?: string;
}

export interface ChatModelsView {
  Current: string;
  Models: ChatModelInfo[];
}

export interface ChatCommand {
  Name: string;
  Description?: string;
  InputHint?: string;
}

// chat.ConfigOptionValueView / ConfigOptionView / ConfigOptionsView 的 JSON 形态
//（internal/chat/types.go）：通用会话配置项（model / mode 等）。
export interface ChatConfigOptionValue {
  Value: string;
  Name: string;
  Description?: string;
}

export interface ChatConfigOption {
  ID: string;
  Name: string;
  Description?: string;
  Category?: string;
  Type: string;
  Current: string;
  Options: ChatConfigOptionValue[];
}

export interface ChatConfigOptionsView {
  Options: ChatConfigOption[];
}

// chat.ElicitationOption / ElicitationField / ElicitationRequest 的 JSON 形态：
// agent 发起的 elicitation 表单请求。
export interface ChatElicitationOption {
  Value: string;
  Title?: string;
}

export interface ChatElicitationField {
  Key: string;
  Kind: 'text' | 'number' | 'integer' | 'boolean' | 'select' | 'multiselect';
  Title?: string;
  Description?: string;
  Required?: boolean;
  Options?: ChatElicitationOption[];
  Default?: unknown;
}

export interface ChatElicitationRequest {
  RequestID: string;
  SessionID: string;
  ToolCallID?: string;
  Message: string;
  Fields: ChatElicitationField[];
}

export type ChatElicitationAction = 'accept' | 'decline' | 'cancel';

// desktop.ChatBlock 的 JSON 形态（internal/desktop/chat.go）：
// text 用 Text；image 用 Data(base64)+MimeType；resource_link 用 URI+Name；
// resource（粘贴的小文件内容）用 URI+MimeType+Data。
export interface ChatBlock {
  Type: string;
  Text?: string;
  Data?: string;
  MimeType?: string;
  URI?: string;
  Name?: string;
}

export interface ChatPermissionOption {
  OptionID: string;
  Name: string;
  Kind: string;
}

export interface ChatPermissionRequest {
  RequestID: string;
  SessionID: string;
  ToolCall: ChatToolCall;
  Options: ChatPermissionOption[];
}

// desktop.OpenedSession 的 JSON 形态
export interface OpenedSession {
  Kind: 'chat' | 'terminal';
  Chat?: ChatInfo;
  Terminal?: TerminalInfo;
  Fallback?: string;
}

// desktop.ModelPlatformView 的 JSON 形态（internal/desktop/settings.go）：
// 单个模型平台；密钥不回传明文，只以 APIKeySet 表示是否已设置。
export interface ModelPlatformView {
  ID: string;
  Name: string;
  Preset: string;
  OpenAIBaseURL: string;
  AnthropicBaseURL: string;
  Models: string[];
  APIKeySet: boolean;
  ASRModel: string;
}

// desktop.ModelConfigView 的 JSON 形态：平台列表 + kshell 当前平台/模型。
export interface ModelConfigView {
  Enabled: boolean;
  Platforms: ModelPlatformView[];
  ActivePlatformID: string;
  ActiveModel: string;
}

// desktop.ModelPlatformInput 的 JSON 形态：APIKey 留空表示不修改（仅对已存在平台），
// ClearAPIKey 为真时显式清除。
export interface ModelPlatformInput {
  ID: string;
  Name: string;
  Preset: string;
  OpenAIBaseURL: string;
  AnthropicBaseURL: string;
  APIKey: string;
  ClearAPIKey: boolean;
  Models: string[];
  ASRModel: string;
}

// desktop.ModelConfigInput 的 JSON 形态：整体保存语义，输入列表不含的平台即删除。
export interface ModelConfigInput {
  Enabled: boolean;
  Platforms: ModelPlatformInput[];
  ActivePlatformID: string;
  ActiveModel: string;
}

// desktop.ModelsFetchView 的 JSON 形态（internal/desktop/model_fetch.go）：
// Models 为双端合并去重升序；Errors 为失败端点的稳定 wire key。
export interface ModelsFetchView {
  Models: string[];
  Errors: string[];
}

export interface ModelPreset {
  ID: string;
  Name: string;
  OpenAIBaseURL: string;
  AnthropicBaseURL: string;
  RecommendedModel: string;
  Note: string;
}

// desktop.InstallRecipeView：内置工具安装配方预览（命令只读）。
export interface InstallRecipeView {
  ToolID: string;
  Name: string;
  InstallCmd: string;
  UninstallCmd: string;
  PurgeDirs: string[];
  CanPurge: boolean;
}

// desktop.ToolInstallJobView：当前安装/卸载任务快照。
export interface ToolInstallJobView {
  ToolID: string;
  Action: string;
  Running: boolean;
  Log: string;
  Error: string;
  // Trigger 为 "auto" 表示残缺自动修复任务，显示「正在自动修复」文案。
  Trigger?: string;
}

// clisync.SkillStep 的 JSON 形态：单个宿主的技能安装状态。
export interface HostSkillStep {
  toolID: string;
  path: string;
  state: string;
  err?: string;
}

// clisync.Result 的 JSON 形态：宿主同步各步状态（CLI/PATH 全局一次，
// skills 每宿主一条）。状态取值见 internal/clisync 的 Result 注释。
export interface HostSyncResult {
  binaryPath: string;
  binaryState: string;
  binaryErr?: string;
  pathState: string;
  pathErr?: string;
  skills?: HostSkillStep[];
  warnings?: string[];
}

// desktop.UpdateInfo 的 JSON 形态（internal/desktop/update.go）
export interface UpdateInfo {
  Current: string;
  Latest: string;
  Notes: string;
  Source: string;
  Available: boolean;
  // Ready 表示当前平台升级包已预下载并校验通过，可直接安装。
  Ready: boolean;
  Skipped: boolean;
  Reason: string;
}

// desktop.AutostartInfoView 的 JSON 形态（internal/desktop/autostart.go）：
// Supported=false（dev 构建 / 非 Windows 平台）时设置页整体隐藏自启动区块。
export interface AutostartInfoView {
  Supported: boolean;
  Enabled: boolean;
}

export interface SkillSummary {
  ID: string;
  SkillID: string;
  Name: string;
  Source: string;
  Installs: number;
}

export interface SkillDetail {
  ID: string;
  Name: string;
  Description: string;
  Source: string;
  BodyPreview: string;
}

export interface SkillTargetInfo {
  ToolID: string;
  Root: string;
  DefaultChecked: boolean;
}

export interface SkillTargetRecord {
  Mode: string;
  Path: string;
}

export interface InstalledSkillInfo {
  ID: string;
  Name: string;
  Source: string;
  InstalledAt: string;
  EntityPath: string;
  Targets: Record<string, SkillTargetRecord> | null;
}

export interface InstallSkillResult {
  ID: string;
  Name: string;
  Targets: Record<string, SkillTargetRecord> | null;
  Errors?: Record<string, string> | null;
}

// desktop.WeixinStatusView 的 JSON 形态（internal/desktop/weixin.go）：
// Binding: idle | pending | ok | expired
export interface WeixinStatusView {
  bound: boolean;
  running: boolean;
  wxid: string;
  pending: number;
  undelivered: number;
  binding: string;
  summary: boolean;
}

// desktop.ASRProgressView：安装进度。phase 为当前阶段标识（runtime /
// model.int8.onnx / tokens.txt / extract / done），pct 为阶段内百分比，
// overall 为按文件体积加权的总体百分比。
export interface ASRProgressView {
  phase: string;
  pct: number;
  overall: number;
}

// desktop.ASRStatusView 的 JSON 形态（internal/desktop/asr.go，字段带 json tag）：
// 本地语音转写引擎状态 + 持久化配置。installed 为真时 enginePath/modelPath 可用。
export interface ASRStatusView {
  installed: boolean;
  partial: boolean;
  enginePath: string;
  modelPath: string;
  version: string;
  sizeMB: number;
  supported: boolean;
  platform: string;
  enabled: boolean;
  preferCloud: boolean;
  language: string;
  itn: boolean;
  mirrors: string[];
  command: string;
  running: boolean;
  error: string;
  progress: ASRProgressView;
}

// desktop.ASRSettingsInput：设置页提交的本地转写配置（json tag 同名小写）。
export interface ASRSettingsInput {
  enabled: boolean;
  preferCloud: boolean;
  language: string;
  itn: boolean;
  mirrors: string[];
  command: string;
}

// desktop.AgentHubSettings 的 JSON 形态（internal/desktop/agenthub_settings.go）：
// direct_patterns 为 null 表示走内置默认直通集。
export interface AgentHubSettings {
  enabled: boolean;
  heartbeat_minutes: number;
  direct_patterns: string[] | null;
  default_tool: string;
  default_model: string;
  route_mode: string;
}

interface AppBindings {
  GetAgentHubSettings(): Promise<AgentHubSettings>;
  SaveAgentHubSettings(input: { heartbeat_minutes: number; direct_patterns: string[] }): Promise<void>;
  SetAgentHubEnabled(enabled: boolean): Promise<void>;
  ScanSessions(): Promise<unknown>;
  GetWorkspaces(): Promise<Workspace[]>;
  GetSessions(): Promise<Session[]>;
  ScanRemoteSessions(wsRef: string): Promise<Session[]>;
  GetRemoteSessions(wsRef: string): Promise<Session[]>;
  GetSessionPreview(id: string): Promise<SessionPreview>;
  ResumeSession(id: string): Promise<void>;
  FocusSession(id: string): Promise<boolean>;
  ListFiles(wsPath: string, relPath: string, showAll: boolean): Promise<FileNode[]>;
  PreviewFile(wsPath: string, path: string): Promise<FilePreview>;
  ReadFileBytes(wsPath: string, path: string): Promise<FileBytes>;
  ReadChatAttachmentData(absPath: string): Promise<FileBytes>;
  OpenLocalPath(absPath: string): Promise<void>;
  SearchFiles(wsPath: string, query: string, showAll: boolean): Promise<SearchHit[]>;
  RefreshFiles(wsPath: string): Promise<void>;
  StartFileWatch(wsPath: string, showAll: boolean): Promise<void>;
  StopFileWatch(wsPath: string): void;
  RevealInExplorer(wsPath: string, path: string): Promise<void>;
  OpenInDefaultApp(wsPath: string, path: string): Promise<void>;
  OpenExternalURL(url: string): Promise<void>;
  RenameEntry(wsPath: string, relPath: string, newName: string): Promise<string>;
  CreateEntry(wsPath: string, dirRelPath: string, name: string, isDir: boolean): Promise<string>;
  DeleteEntry(wsPath: string, relPath: string): Promise<void>;
  AddGitIgnore(wsPath: string, relPath: string): Promise<void>;
  MoveEntry(wsPath: string, srcRelPath: string, dstDirRelPath: string): Promise<string>;
  ReadFileForEdit(wsPath: string, path: string): Promise<EditContent>;
  SaveFile(wsPath: string, path: string, text: string, eol: string): Promise<void>;
  GitStatus(wsPath: string): Promise<GitStatusResult>;
  GitSCM(wsPath: string, repoRel: string, syncRemote: string): Promise<GitSCMSnapshot>;
  GitDiff(wsPath: string, repoRel: string, path: string, side: GitDiffSide): Promise<GitDiffResult>;
  GitStage(wsPath: string, repoRel: string, paths: string[]): Promise<void>;
  GitUnstage(wsPath: string, repoRel: string, paths: string[]): Promise<void>;
  GitDiscard(wsPath: string, repoRel: string, paths: string[]): Promise<void>;
  GitCommit(wsPath: string, repoRel: string, message: string): Promise<void>;
  GitStageHunk(wsPath: string, repoRel: string, path: string, side: GitDiffSide, patch: string): Promise<void>;
  GitUnstageHunk(wsPath: string, repoRel: string, path: string, side: GitDiffSide, patch: string): Promise<void>;
  GitDiscardHunk(wsPath: string, repoRel: string, path: string, side: GitDiffSide, patch: string): Promise<void>;
  GitBranches(wsPath: string, repoRel: string): Promise<string[]>;
  GitCheckout(wsPath: string, repoRel: string, name: string): Promise<void>;
  GitCreateBranch(wsPath: string, repoRel: string, name: string): Promise<void>;
  GitFetch(wsPath: string, repoRel: string, remote: string): Promise<void>;
  GitPull(wsPath: string, repoRel: string, remote: string): Promise<void>;
  GitPush(wsPath: string, repoRel: string, remote: string): Promise<void>;
  GitStashPush(wsPath: string, repoRel: string, message: string): Promise<void>;
  GitStashPop(wsPath: string, repoRel: string, index: number): Promise<void>;
  GitStashApply(wsPath: string, repoRel: string, index: number): Promise<void>;
  GitStashDrop(wsPath: string, repoRel: string, index: number): Promise<void>;
  GitLog(wsPath: string, repoRel: string, mode: string, ref: string, limit: number, skip: number): Promise<GitLogCommit[]>;
  GitRefs(wsPath: string, repoRel: string): Promise<GitRef[]>;
  GitFetchAll(wsPath: string, repoRel: string): Promise<void>;
  GitCommitStat(wsPath: string, repoRel: string, hash: string): Promise<GitCommitStat>;
  GitCommitDiff(wsPath: string, repoRel: string, hash: string): Promise<GitDiffResult>;
  GenerateCommitMessage(wsPath: string, repoRel: string, lang: string): Promise<string>;
  NewSession(wsPath: string): Promise<void>;
  ListConnections(wsID: string): Promise<SshConnection[]>;
  OpenSSH(connID: string): Promise<void>;
  OpenSSHTerminal(connID: string, cols: number, rows: number): Promise<TerminalInfo>;
  UpsertConnection(conn: SshConnection): Promise<SshConnection>;
  DeleteConnection(id: string): Promise<void>;
  ScanSSHClientConfigs(): Promise<SshClientCandidate[]>;
  ImportSSHConnections(wsPath: string, items: SshClientCandidate[]): Promise<SshConnection[]>;
  ExecRemote(connID: string, cmd: string): Promise<RemoteResult>;
  GetTools(): Promise<ToolInfo[]>;
  CheckToolAuth(toolID: string): Promise<string>;
  OpenLoginTerminal(toolID: string, cols: number, rows: number): Promise<TerminalInfo>;
  SearchSkills(query: string, limit: number): Promise<SkillSummary[]>;
  GetSkillDetail(id: string): Promise<SkillDetail>;
  ListSkillTargets(): Promise<SkillTargetInfo[]>;
  InstallSkill(id: string, toolIDs: string[], force: boolean): Promise<InstallSkillResult>;
  ListInstalledSkills(): Promise<InstalledSkillInfo[]>;
  UninstallSkill(id: string, removeEntity: boolean): Promise<void>;
  NeedsAgentSetup(): Promise<boolean>;
  DismissAgentSetup(): Promise<void>;
  NeedsProjectSetup(): Promise<boolean>;
  DismissProjectSetup(): Promise<void>;
  GetToolInstallRecipe(id: string): Promise<InstallRecipeView>;
  InstallBuiltinTool(id: string): Promise<void>;
  UninstallBuiltinTool(id: string, purgeConfig: boolean): Promise<void>;
  GetToolInstallJob(): Promise<ToolInstallJobView>;
  // 本地语音转写引擎（internal/desktop/asr.go）
  GetASRStatus(): Promise<ASRStatusView>;
  GetASRInstallLog(): Promise<string>;
  InstallASRLocal(): Promise<void>;
  UninstallASRLocal(): Promise<void>;
  SaveASRSettings(input: ASRSettingsInput): Promise<ASRStatusView>;
  GetHostSyncStatuses(): Promise<HostSyncResult>;
  SyncHosts(toolIDs: string[]): Promise<HostSyncResult>;
  LoadProvidersYAML(): Promise<string>;
  SaveProvidersYAML(content: string): Promise<void>;
  ExportProvidersTemplate(title: string): Promise<string>;
  ImportProvidersFile(path: string): Promise<ProvidersImportResult>;
  ParseProvidersYAML(content: string): Promise<import('./providersForm').CustomProviderSpec[]>;
  FormatProvidersYAML(specs: import('./providersForm').CustomProviderSpec[]): Promise<string>;
  PickDirectory(title: string): Promise<string>;
  PickFile(title: string): Promise<string>;
  RestartApp(): Promise<void>;
  GetAppVersion(): Promise<string>;
  GetHelpDoc(lang: string): Promise<string>;
  GetChangelogDoc(lang: string): Promise<string>;
  GetLastSeenVersion(): Promise<string>;
  MarkVersionSeen(version: string): Promise<void>;
  CheckForUpdate(): Promise<UpdateInfo>;
  PrepareUpdate(): Promise<void>;
  ApplyUpdate(): Promise<void>;
  OpenSessionTerminal(sessionId: string, cols: number, rows: number): Promise<TerminalInfo>;
  OpenWorkspaceTerminal(wsPath: string, toolId: string, cols: number, rows: number): Promise<TerminalInfo>;
  OpenShellTerminal(wsPath: string, cols: number, rows: number): Promise<TerminalInfo>;
  WriteTerminal(id: string, data: string): Promise<void>;
  ReadClipboardPaste(): Promise<ClipboardPaste>;
  WriteClipboardFiles(root: string, rels: string[]): Promise<void>;
  PasteFiles(wsPath: string, dirRel: string, treeRels: string[], move: boolean): Promise<PasteSummary>;
  ResizeTerminal(id: string, cols: number, rows: number): Promise<void>;
  CloseTerminal(id: string): Promise<void>;
  ListTerminals(): Promise<TerminalInfo[]>;
  ScrollbackTerminal(id: string): Promise<string>;
  NewSessionWithTool(wsPath: string, toolId: string): Promise<void>;
  CreateProject(): Promise<string>;
  AddSSHProject(connID: string, remotePath: string): Promise<string>;
  ListRemoteDir(connID: string, absDir: string): Promise<RemoteDirList>;
  HideProject(path: string): Promise<void>;
  RestoreProject(path: string): Promise<void>;
  GetDeletedProjects(): Promise<DeletedProject[]>;
  GetCloseBehavior(): Promise<string>;
  SetCloseBehavior(mode: string): Promise<void>;
  AutostartInfo(): Promise<AutostartInfoView>;
  SetAutostart(on: boolean): Promise<void>;
  GetAppearance(): Promise<AppearanceInfo>;
  SetAppearanceMode(mode: string): Promise<void>;
  SetAppearanceFontSize(n: number): Promise<void>;
  SetAppearanceShowWhitespace(show: boolean): Promise<void>;
  GetLanguage(): Promise<LanguageInfo>;
  SetLanguage(lang: string): Promise<void>;
  LoadExternalLocales(): Promise<Record<string, string>>;
  GetModelConfig(): Promise<ModelConfigView>;
  SetModelConfig(input: ModelConfigInput): Promise<void>;
  SetModelEnabled(enabled: boolean): Promise<void>;
  DeleteModelPlatform(platformID: string): Promise<void>;
  SetActiveModelSelection(platformID: string, model: string): Promise<void>;
  GetToolSyncConfig(toolID: string): Promise<ToolSyncView>;
  SetToolSyncConfig(toolID: string, input: ToolSyncInput): Promise<void>;
  ListModelPresets(): Promise<ModelPreset[]>;
  ScanWorkbuddyPlatform(): Promise<WorkbuddyScanView>;
  FetchAvailableModels(platformID: string, openaiURL: string, anthropicURL: string, apiKey: string): Promise<ModelsFetchView>;
  GetSessionMode(): Promise<string>;
  SetSessionMode(mode: string): Promise<void>;
  GetPermissionMode(): Promise<string>;
  SetPermissionMode(mode: string): Promise<void>;
  OpenSession(sessionID: string): Promise<OpenedSession>;
  OpenSessionACP(sessionID: string): Promise<OpenedSession>;
  OpenWorkspace(wsID: string, toolID: string): Promise<OpenedSession>;
  OpenWorkspaceACP(wsID: string, toolID: string, modelID: string): Promise<OpenedSession>;
  SendChatPrompt(id: string, text: string): Promise<void>;
  SendChatPromptDirect(id: string, text: string): Promise<void>;
  SendChatPromptBlocks(id: string, blocks: ChatBlock[]): Promise<void>;
  ListChatModels(id: string): Promise<ChatModelsView>;
  ToolPlatformModels(toolId: string): Promise<Array<{ ID: string; Name: string }>>;
  SetChatModel(id: string, modelID: string): Promise<void>;
  ListChatConfigOptions(id: string): Promise<ChatConfigOptionsView>;
  SetChatConfigOption(id: string, configID: string, value: string): Promise<void>;
  RespondChatElicitation(id: string, requestID: string, action: ChatElicitationAction, content: Record<string, unknown>): Promise<void>;
  CancelChatElicitation(id: string, requestID: string): Promise<void>;
  ListChatCommands(id: string): Promise<ChatCommand[]>;
  ListChatQueue(id: string): Promise<ChatQueueItem[]>;
  RemoveChatQueued(id: string, itemID: string): Promise<void>;
  CancelChat(id: string): Promise<void>;
  RespondChatPermission(id: string, requestID: string, optionID: string): Promise<void>;
  CancelChatPermission(id: string, requestID: string): Promise<void>;
  CloseChat(id: string): Promise<void>;
  ListChats(): Promise<ChatInfo[]>;
  ArchivedIDs(): Promise<string[]>;
  ConfirmArchive(ref: string): Promise<void>;
  ArchiveSession(id: string): Promise<void>;
  RestoreSession(id: string): Promise<void>;
  BatchArchiveSessions(ids: string[]): Promise<number>;
  BatchRestoreSessions(ids: string[]): Promise<number>;
  ChatHistory(id: string): Promise<ChatUpdate[]>;
  ListHubMessages(): Promise<HubMessage[]>;
  ListHubArchive(): Promise<HubArchiveMonth[]>;
  LoadHubArchive(month: string): Promise<HubMessage[]>;
  ClearHubMessages(): Promise<void>;
  RecallHubMessage(id: number): Promise<void>;
  HubCommand(text: string): Promise<HubReply[]>;
  HubPickTarget(text: string): Promise<HubPickView>;
  HubSmartSend(reqID: string, text: string): Promise<HubPickView>;
  CancelHubSmartSend(reqID: string): Promise<void>;
  HubAskAnswer(reqID: string, answer: string): Promise<HubPickView>;
  SaveHubDefaultCreate(toolID: string, modelID: string): Promise<void>;
  SaveHubRouteMode(mode: string): Promise<void>;
  ListRequirements(): Promise<Requirement[]>;
  AddRequirement(project: string, text: string, priority: string, tags: string[]): Promise<Requirement>;
  UpdateRequirement(id: string, project: string, text: string, priority: string, tags: string[]): Promise<Requirement>;
  DeleteRequirement(id: string): Promise<void>;
  MarkRequirementDispatched(id: string, workspace: string, chatID: string, title: string, sessionID: string): Promise<void>;
  ArchiveRequirement(id: string): Promise<{ released: boolean; chatId: string }>;
  SetRequirementStatus(id: string, status: string): Promise<void>;
  WeixinBind(): Promise<string>;
  WeixinBindStatus(): Promise<string>;
  WeixinUnbind(): Promise<void>;
  WeixinStatus(): Promise<WeixinStatusView>;
  WeixinSetSummary(on: boolean): Promise<void>;
  CaptureScreenshot(): Promise<CaptureResult>;
  CaptureScreenshotRegion(): Promise<void>;
  CaptureGifRegion(): Promise<void>;
  CancelGifRegion(): Promise<void>;
  CancelCaptureSelection(): Promise<void>;
  StopGifRecording(): Promise<void>;
  GetCaptureSettings(): Promise<CaptureSettingsView>;
  SetCaptureSettings(input: CaptureSettingsInput): Promise<void>;
  OpenCapturesDir(): Promise<void>;
  ReadCaptureData(path: string): Promise<FileBytes>;
  RevealCapture(path: string): Promise<void>;
  GetCaptureSnapshot(): Promise<CaptureSnapshot>;
  GetScreenshotOverlay(seq: number): Promise<ScreenshotOverlayView>;
  CommitScreenshotOverlay(seq: number, pngBase64: string, deliver: string): Promise<CaptureResult>;
  CancelScreenshotOverlay(seq: number): Promise<void>;
  ResizeCaptureEditorWindow(width: number, height: number): Promise<void>;
  CaptureEditorReady(): Promise<void>;
  GetGifPreview(): Promise<FileBytes>;
  CommitGifPreview(deliver: string): Promise<CaptureResult>;
  CloseGifPreview(): Promise<void>;
}

declare global {
  interface Window {
    go?: { desktop: { App: AppBindings } };
  }
}

// 绑定对象只在 Wails 运行时里存在；拿不到（如纯浏览器调试）时调用方拿到空数据，
// 并只警告一次，避免每次刷新都刷屏。
let warnedNoBinding = false;
function app(): AppBindings | null {
  const a = window.go?.desktop?.App ?? null;
  if (!a && !warnedNoBinding) {
    warnedNoBinding = true;
    console.warn('kshell desktop bindings not detected; run in the desktop app');
  }
  return a;
}

// GetWorkspaces 返回最近一次扫描的工作区列表（未扫完时为空数组）
export async function getWorkspaces(): Promise<Workspace[]> {
  const a = app();
  if (!a) return [];
  return a.GetWorkspaces();
}

// GetSessions 返回最近一次扫描的会话列表（只读缓存，不触发新的后台扫描）
export async function getSessions(): Promise<Session[]> {
  const a = app();
  if (!a) return [];
  return a.GetSessions();
}

/** 是否为 ssh:// 工作区 Ref */
export function isSSHWorkspaceRef(wsPath: string): boolean {
  return typeof wsPath === 'string' && wsPath.startsWith('ssh://');
}

// ScanRemoteSessions 扫描远端会话（ssh 工作区）；Workspace 已是 ssh Ref。
export async function scanRemoteSessions(wsRef: string): Promise<Session[]> {
  const a = app();
  if (!a?.ScanRemoteSessions) return [];
  return a.ScanRemoteSessions(wsRef);
}

// GetRemoteSessions 读远端会话扫描缓存（不触发扫描）
export async function getRemoteSessions(wsRef: string): Promise<Session[]> {
  const a = app();
  if (!a?.GetRemoteSessions) return [];
  return a.GetRemoteSessions(wsRef);
}

export async function getSessionPreview(id: string): Promise<SessionPreview> {
  const a = app();
  if (!a) return { Markdown: '' };
  return a.GetSessionPreview(id);
}

// ScanSessions 触发后台扫描并立即返回缓存结果；首次可能为 null/未就绪错误，
// 调用方应等 "scan:done" 事件后再刷新，这里只吞掉错误不向上抛。
export async function scanSessions(): Promise<void> {
  const a = app();
  if (!a) return;
  try {
    await a.ScanSessions();
  } catch {
    // 未就绪等错误交给 scan:done 流程兜底
  }
}

// ResumeSession 恢复会话（弹窗 + 启动 agent CLI）；错误向上抛，由调用方决定如何呈现
export async function resumeSession(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.ResumeSession(id);
}

// FocusSession 聚焦会话已打开的终端窗口；未打开过返回 false
export async function focusSession(id: string): Promise<boolean> {
  const a = app();
  if (!a) return false;
  return a.FocusSession(id);
}

// GetHostSyncStatuses 返回各宿主同步状态（只读；绑定缺失返回 null 交由 UI 降级）
export async function getHostSyncStatuses(): Promise<HostSyncResult | null> {
  const a = app();
  if (!a?.GetHostSyncStatuses) return null;
  return a.GetHostSyncStatuses();
}

// SyncHosts 执行宿主同步：释放 CLI + PATH + 技能到指定宿主列表
export async function syncHosts(toolIDs: string[]): Promise<HostSyncResult> {
  const a = app();
  if (!a?.SyncHosts) throw new Error('binding_missing');
  return a.SyncHosts(toolIDs);
}

// onScanDone 订阅扫描完成事件，返回取消订阅函数
export function onScanDone(cb: (payload: ScanDonePayload) => void): () => void {
  return EventsOn('scan:done', (payload: ScanDonePayload) => cb(payload ?? {}));
}

// onToolsUpdated 订阅工具探测完成（早于会话扫描结束），返回取消订阅函数。
export function onToolsUpdated(cb: () => void): () => void {
  return EventsOn('tools:updated', () => cb());
}

// onWindowClosed 订阅终端窗口关闭事件，payload 为完整窗口标题（terminalTitle 形态）
export function onWindowClosed(cb: (title: string) => void): () => void {
  return EventsOn('window:closed', (title: string) => cb(title ?? ''));
}

// ListFiles 列出工作区内 relPath 目录的子项（懒加载；relPath 空串/"." 为根层）。
// relPath 统一用 / 拼接：Go 侧 filepath.Clean 会归一化为平台分隔符。
// 错误（路径越界等）向上抛，由调用方呈现。
export async function listFiles(wsPath: string, relPath: string, showAll = false): Promise<FileNode[]> {
  const a = app();
  if (!a) return [];
  return a.ListFiles(wsPath, relPath, showAll);
}

// PreviewFile 读取文件预览（Lines 已含行号前缀）；绑定不可用时返回 null
export async function previewFile(wsPath: string, path: string): Promise<FilePreview | null> {
  const a = app();
  if (!a) return null;
  return a.PreviewFile(wsPath, path);
}

// ReadFileBytes 读取工作区内文件字节（base64 + mime，上限 20MiB）；绑定不可用时返回 null
export async function readFileBytes(wsPath: string, path: string): Promise<FileBytes | null> {
  const a = app();
  if (!a) return null;
  return a.ReadFileBytes(wsPath, path);
}

// ReadChatAttachmentData 读取聊天附件落盘缓存字节（图片 lightbox 用）；绑定不可用时返回 null
export async function readChatAttachmentData(path: string): Promise<FileBytes | null> {
  const a = app();
  if (!a) return null;
  return a.ReadChatAttachmentData(path);
}

// SearchFiles 递归搜索工作区内名字包含 query 的文件/目录（大小写不敏感，上限 2000）。
// 忽略规则与文件树一致；错误向上抛。
export async function searchFiles(wsPath: string, query: string, showAll = false): Promise<SearchHit[]> {
  const a = app();
  if (!a) return [];
  return a.SearchFiles(wsPath, query, showAll);
}

// RefreshFiles 作废工作区文件树缓存并触发后台重扫；无绑定时静默返回。
export async function refreshFiles(wsPath: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RefreshFiles(wsPath);
}

// StartFileWatch 订阅工作区目录变更（fsnotify）；showAll 决定监视范围（排除目录是否纳入）。
// 无绑定时静默返回。
export async function startFileWatch(wsPath: string, showAll: boolean): Promise<void> {
  const a = app();
  if (!a) return;
  await a.StartFileWatch(wsPath, showAll);
}

// StopFileWatch 取消工作区目录监听；无绑定时静默返回。
export function stopFileWatch(wsPath: string): void {
  const a = app();
  if (!a) return;
  a.StopFileWatch(wsPath);
}

// RevealInExplorer 在系统文件管理器中定位并选中 path（绝对或相对工作区）；无绑定抛错。
export async function revealInExplorer(wsPath: string, path: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.RevealInExplorer(wsPath, path);
}

// OpenInDefaultApp 用系统默认应用打开工作区内本地文件（HTML → 浏览器等）。
// 不走 BrowserOpenURL(file://)：Wails 校验拒绝 file scheme。无绑定抛错。
export async function openInDefaultApp(wsPath: string, path: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.OpenInDefaultApp(wsPath, path);
}

// OpenLocalPath 用系统默认应用打开任意本地绝对路径（不限于工作区内）；无绑定抛错。
export async function openLocalPath(path: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.OpenLocalPath(path);
}

// OpenExternalURL 用系统默认程序打开 http(s)/mailto 等外链。
// 不走 Wails BrowserOpenURL：校验过严会静默失败，且 WebView2 未拦截时会弹应用内窗体。
export async function openExternalURL(url: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.OpenExternalURL(url);
}

// onFilesChanged 订阅工作区文件树变更（Go 侧 watch/刷新后推送），返回取消订阅函数。
export function onFilesChanged(cb: (path: string) => void): () => void {
  return EventsOn('files:changed', (p: { path?: string }) => {
    if (p?.path) cb(p.path);
  });
}

// onGitChanged 订阅 .git 元数据变更（HEAD/index/refs）；只刷色标，不重建文件树。
export function onGitChanged(cb: (path: string) => void): () => void {
  return EventsOn('git:changed', (p: { path?: string }) => {
    if (p?.path) cb(p.path);
  });
}

// RenameEntry 重命名工作区内文件/目录（只允许改最后一段名字），返回新绝对路径。
// Go 侧会作废树缓存；错误（目标已存在、越界等）向上抛。
export async function renameEntry(wsPath: string, relPath: string, newName: string): Promise<string> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.RenameEntry(wsPath, relPath, newName);
}

// createEntry 在工作区 dirRelPath 目录下新建文件/目录，返回绝对路径。
// Go 侧会作废树缓存；错误（目标已存在、名字非法等）向上抛。
export async function createEntry(wsPath: string, dirRelPath: string, name: string, isDir: boolean): Promise<string> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.CreateEntry(wsPath, dirRelPath, name, isDir);
}

// deleteEntry 永久删除工作区内文件/目录（确认框逻辑在前端完成）。
// Go 侧会作废树缓存；错误向上抛。
export async function deleteEntry(wsPath: string, relPath: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.DeleteEntry(wsPath, relPath);
}

// addGitIgnore 把工作区内条目追加进其所在 git 仓库根的 .gitignore（目录带尾部斜杠）。
// Go 侧已完成去重与路径校验；错误（非 git 仓库、越界等）向上抛。
export async function addGitIgnore(wsPath: string, relPath: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.AddGitIgnore(wsPath, relPath);
}

// moveEntry 把 srcRelPath 移入 dstDirRelPath 目录（保留原名），返回新绝对路径。
// Go 侧会作废树缓存；错误（目标已存在、移入子孙目录等）向上抛。
export async function moveEntry(wsPath: string, srcRelPath: string, dstDirRelPath: string): Promise<string> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.MoveEntry(wsPath, srcRelPath, dstDirRelPath);
}

// ReadFileForEdit 整读文本文件供编辑（上限 1MB、拒二进制）；绑定不可用时返回 null
export async function readFileForEdit(wsPath: string, path: string): Promise<EditContent | null> {
  const a = app();
  if (!a) return null;
  return a.ReadFileForEdit(wsPath, path);
}

// SaveFile 保存编辑（原子替换，eol 指定还原的行尾 "lf"|"crlf"）。
// 无绑定时抛错（与 renameEntry 同口径）：静默成功会让调用方误报「已保存」。错误向上抛。
export async function saveFile(wsPath: string, path: string, text: string, eol: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SaveFile(wsPath, path, text, eol);
}

// GitStatus 取工作区 git 状态；非 git 仓库 IsRepo=false。错误向上抛（调用方可静默）
export async function gitStatus(wsPath: string): Promise<GitStatusResult | null> {
  const a = app();
  if (!a) return null;
  return a.GitStatus(wsPath);
}

function requireApp(): AppBindings {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a;
}

export async function gitSCM(wsPath: string, repoRel: string, syncRemote = ''): Promise<GitSCMSnapshot> {
  return requireApp().GitSCM(wsPath, repoRel, syncRemote);
}

export async function gitDiff(
  wsPath: string,
  repoRel: string,
  path: string,
  side: GitDiffSide,
): Promise<GitDiffResult> {
  return requireApp().GitDiff(wsPath, repoRel, path, side);
}

export async function gitStage(wsPath: string, repoRel: string, paths: string[]): Promise<void> {
  await requireApp().GitStage(wsPath, repoRel, paths);
}

export async function gitUnstage(wsPath: string, repoRel: string, paths: string[]): Promise<void> {
  await requireApp().GitUnstage(wsPath, repoRel, paths);
}

export async function gitDiscard(wsPath: string, repoRel: string, paths: string[]): Promise<void> {
  await requireApp().GitDiscard(wsPath, repoRel, paths);
}

export async function gitCommit(wsPath: string, repoRel: string, message: string): Promise<void> {
  await requireApp().GitCommit(wsPath, repoRel, message);
}

// generateCommitMessage 按已暂存变更调用平台默认模型生成单行提交信息。
export async function generateCommitMessage(
  wsPath: string,
  repoRel: string,
  lang: string,
): Promise<string> {
  return requireApp().GenerateCommitMessage(wsPath, repoRel, lang);
}

export async function gitStageHunk(
  wsPath: string,
  repoRel: string,
  path: string,
  side: GitDiffSide,
  patch: string,
): Promise<void> {
  await requireApp().GitStageHunk(wsPath, repoRel, path, side, patch);
}

export async function gitUnstageHunk(
  wsPath: string,
  repoRel: string,
  path: string,
  side: GitDiffSide,
  patch: string,
): Promise<void> {
  await requireApp().GitUnstageHunk(wsPath, repoRel, path, side, patch);
}

export async function gitDiscardHunk(
  wsPath: string,
  repoRel: string,
  path: string,
  side: GitDiffSide,
  patch: string,
): Promise<void> {
  await requireApp().GitDiscardHunk(wsPath, repoRel, path, side, patch);
}

export async function gitBranches(wsPath: string, repoRel: string): Promise<string[]> {
  return requireApp().GitBranches(wsPath, repoRel);
}

export async function gitCheckout(wsPath: string, repoRel: string, name: string): Promise<void> {
  await requireApp().GitCheckout(wsPath, repoRel, name);
}

export async function gitCreateBranch(wsPath: string, repoRel: string, name: string): Promise<void> {
  await requireApp().GitCreateBranch(wsPath, repoRel, name);
}

export async function gitFetch(wsPath: string, repoRel: string, remote = ''): Promise<void> {
  await requireApp().GitFetch(wsPath, repoRel, remote);
}

export async function gitPull(wsPath: string, repoRel: string, remote = ''): Promise<void> {
  await requireApp().GitPull(wsPath, repoRel, remote);
}

export async function gitPush(wsPath: string, repoRel: string, remote = ''): Promise<void> {
  await requireApp().GitPush(wsPath, repoRel, remote);
}

export async function gitStashPush(wsPath: string, repoRel: string, message: string): Promise<void> {
  await requireApp().GitStashPush(wsPath, repoRel, message);
}

export async function gitStashPop(wsPath: string, repoRel: string, index: number): Promise<void> {
  await requireApp().GitStashPop(wsPath, repoRel, index);
}

export async function gitStashApply(wsPath: string, repoRel: string, index: number): Promise<void> {
  await requireApp().GitStashApply(wsPath, repoRel, index);
}

export async function gitStashDrop(wsPath: string, repoRel: string, index: number): Promise<void> {
  await requireApp().GitStashDrop(wsPath, repoRel, index);
}

export async function gitLog(
  wsPath: string,
  repoRel: string,
  mode: string,
  ref: string,
  limit = 100,
  skip = 0,
): Promise<GitLogCommit[]> {
  return requireApp().GitLog(wsPath, repoRel, mode, ref, limit, skip);
}

export async function gitRefs(wsPath: string, repoRel: string): Promise<GitRef[]> {
  return requireApp().GitRefs(wsPath, repoRel);
}

export async function gitFetchAll(wsPath: string, repoRel: string): Promise<void> {
  await requireApp().GitFetchAll(wsPath, repoRel);
}

export async function gitCommitStat(wsPath: string, repoRel: string, hash: string): Promise<GitCommitStat> {
  return requireApp().GitCommitStat(wsPath, repoRel, hash);
}

export async function gitCommitDiff(
  wsPath: string,
  repoRel: string,
  hash: string,
): Promise<GitDiffResult> {
  return requireApp().GitCommitDiff(wsPath, repoRel, hash);
}

// NewSession 在工作区新建会话；错误向上抛，由调用方决定如何呈现
export async function newSession(wsPath: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.NewSession(wsPath);
}

// ListConnections 返回连接列表：wsID 传工作区路径 = 该工作区绑定连接 + 全局连接，
// 传空串返回全部。错误向上抛，由调用方呈现。wire 边界兜底 null（后端 nil 切片
// 序列化成 JSON null），保证调用方永远拿到数组。
export async function listConnections(wsID: string): Promise<SshConnection[]> {
  const a = app();
  if (!a) return [];
  return (await a.ListConnections(wsID)) ?? [];
}

// OpenSSH 弹出该连接的交互式 SSH 终端窗口（兼容保留；前端主路径改用 openSSHTerminal）。
export async function openSSH(connID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.OpenSSH(connID);
}

// openSSHTerminal 在预览区内嵌打开 SSH 终端（每次新开）。错误向上抛。
export async function openSSHTerminal(
  connID: string,
  cols: number,
  rows: number,
): Promise<TerminalInfo> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenSSHTerminal(connID, cols, rows);
}

// upsertConnection 新建（ID 空）或更新 SSH 连接。错误向上抛。
export async function upsertConnection(conn: Partial<SshConnection> & { Host: string }): Promise<SshConnection> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.UpsertConnection({
    ID: conn.ID ?? '',
    Name: conn.Name ?? '',
    Host: conn.Host,
    User: conn.User ?? '',
    Port: conn.Port ?? 22,
    IdentityFile: conn.IdentityFile ?? '',
    Password: conn.Password ?? '',
    Workspace: conn.Workspace ?? '',
    Source: conn.Source ?? '',
    SourceFile: conn.SourceFile ?? '',
    Verified: conn.Verified ?? false,
    AllowAgent: conn.AllowAgent ?? false,
  });
}

// scanSSHClientConfigs 扫描本机 SSH 客户端配置候选（Xshell、PuTTY 等）。
export async function scanSSHClientConfigs(): Promise<SshClientCandidate[]> {
  const a = app();
  if (!a) return [];
  return (await a.ScanSSHClientConfigs()) ?? [];
}

// importSSHConnections 将勾选的候选导入当前工作区连接存储。
export async function importSSHConnections(
  wsPath: string,
  items: SshClientCandidate[],
): Promise<SshConnection[]> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return (await a.ImportSSHConnections(wsPath, items)) ?? [];
}

// deleteConnection 删除指定连接。错误向上抛。
export async function deleteConnection(id: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.DeleteConnection(id);
}

// ExecRemote 在指定连接上非交互执行命令。非 0 退出码不是异常，结果里带 ExitCode。
// 错误（连接不存在、ssh 缺失等）向上抛，由调用方呈现。
export async function execRemote(connID: string, cmd: string): Promise<RemoteResult> {
  const a = app();
  if (!a) return { Stdout: '', Stderr: '', ExitCode: 0, Duration: 0 };
  return a.ExecRemote(connID, cmd);
}

// GetTools 返回最近一次扫描的工具安装状态（含未安装项，前端灰显）
export async function getTools(): Promise<ToolInfo[]> {
  const a = app();
  if (!a) return [];
  return a.GetTools();
}

// checkToolAuth 实时探测工具登录态（in/out/unknown），登录弹窗轮询专用。
// 未知 toolID 返回 unknown 且不报错（后端契约：不打断轮询流程）。
export async function checkToolAuth(toolID: string): Promise<string> {
  const a = app();
  if (!a) return 'unknown';
  return a.CheckToolAuth(toolID);
}

export async function searchSkills(query: string, limit = 20): Promise<SkillSummary[]> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.SearchSkills(query, limit);
}

export async function getSkillDetail(id: string): Promise<SkillDetail> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.GetSkillDetail(id);
}

export async function listSkillTargets(): Promise<SkillTargetInfo[]> {
  const a = app();
  if (!a) return [];
  return a.ListSkillTargets();
}

export async function installSkill(
  id: string,
  toolIDs: string[],
  force = false,
): Promise<InstallSkillResult> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.InstallSkill(id, toolIDs, force);
}

export async function listInstalledSkills(): Promise<InstalledSkillInfo[]> {
  const a = app();
  if (!a) return [];
  return a.ListInstalledSkills();
}

export async function uninstallSkill(id: string, removeEntity: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.UninstallSkill(id, removeEntity);
}

export async function needsAgentSetup(): Promise<boolean> {
  const a = app();
  if (!a) return false;
  return a.NeedsAgentSetup();
}

export async function dismissAgentSetup(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.DismissAgentSetup();
}

// needsProjectSetup 首扫完成后判定是否弹出首次项目选择弹窗（新用户且扫出工作区）
export async function needsProjectSetup(): Promise<boolean> {
  const a = app();
  if (!a) return false;
  return a.NeedsProjectSetup();
}

// dismissProjectSetup 落盘「已引导」，之后不再自动弹出首次项目选择弹窗
export async function dismissProjectSetup(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.DismissProjectSetup();
}

export async function getToolInstallRecipe(id: string): Promise<InstallRecipeView> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.GetToolInstallRecipe(id);
}

export async function installBuiltinTool(id: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.InstallBuiltinTool(id);
}

export async function uninstallBuiltinTool(id: string, purgeConfig: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.UninstallBuiltinTool(id, purgeConfig);
}

export async function getToolInstallJob(): Promise<ToolInstallJobView> {
  const a = app();
  if (!a) {
    return { ToolID: '', Action: '', Running: false, Log: '', Error: '' };
  }
  return a.GetToolInstallJob();
}

export function onToolInstallLog(cb: (p: { toolID: string; text: string }) => void): () => void {
  return EventsOn('tool:install:log', (p: { toolID?: string; text?: string }) =>
    cb({ toolID: p?.toolID ?? '', text: p?.text ?? '' }),
  );
}

export function onToolInstallDone(
  cb: (p: { toolID: string; action: string; ok: boolean; error?: string }) => void,
): () => void {
  return EventsOn('tool:install:done', (p: { toolID?: string; action?: string; ok?: boolean; error?: string }) =>
    cb({ toolID: p?.toolID ?? '', action: p?.action ?? '', ok: Boolean(p?.ok), error: p?.error }),
  );
}

// LoadProvidersYAML 读出当前自定义工具定义全文（文件缺失时 Go 侧回填模板）。
// 错误向上抛，由调用方呈现。
export async function loadProvidersYAML(): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.LoadProvidersYAML();
}

// SaveProvidersYAML 保存自定义工具定义（Go 侧先校验 YAML 再原子写回并热重载）。
export async function saveProvidersYAML(content: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SaveProvidersYAML(content);
}

// ProvidersImportResult 是导入自定义工具定义的汇总：新增/覆盖/跳过的条目数。
export interface ProvidersImportResult {
  Added: number;
  Updated: number;
  Skipped: number;
}

// ExportProvidersTemplate 弹「另存为」把标准接入模板写到用户选的位置；
// 用户取消返回空串。
export async function exportProvidersTemplate(title: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.ExportProvidersTemplate(title);
}

// ImportProvidersFile 导入用户填好的接入模板（Go 侧合并落盘并热重载）。错误向上抛。
export async function importProvidersFile(path: string): Promise<ProvidersImportResult> {
  const a = app();
  if (!a) return { Added: 0, Updated: 0, Skipped: 0 };
  return a.ImportProvidersFile(path);
}

export async function parseProvidersYAML(
  content: string,
): Promise<import('./providersForm').CustomProviderSpec[]> {
  const a = app();
  if (!a) return [];
  const list = await a.ParseProvidersYAML(content);
  return list ?? [];
}

export async function formatProvidersYAML(
  specs: import('./providersForm').CustomProviderSpec[],
): Promise<string> {
  const a = app();
  if (!a) return 'providers: []\n';
  return a.FormatProvidersYAML(specs);
}

export async function pickDirectory(title: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.PickDirectory(title);
}

export async function pickFile(title: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.PickFile(title);
}

// RestartApp 重启应用（Go 侧先启动新实例再走托盘退出路径）。错误向上抛。
export async function restartApp(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RestartApp();
}

export async function getAppVersion(): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.GetAppVersion();
}

// ---- 内嵌帮助文档（internal/appdocs embed）----

// getHelpDoc 读功能使用说明（lang 直接传 i18n.language，后端仅认 zh-CN 其余回退 en）
export async function getHelpDoc(lang: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.GetHelpDoc(lang);
}

// getChangelogDoc 读升级日志
export async function getChangelogDoc(lang: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.GetChangelogDoc(lang);
}

// getLastSeenVersion 读上次「已知新版本」标记（升级弹窗判新增用）；无记录返回空串
export async function getLastSeenVersion(): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.GetLastSeenVersion();
}

// markVersionSeen 记录「已知新版本」标记；无绑定静默跳过（纯浏览器调试场景）
export async function markVersionSeen(version: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.MarkVersionSeen(version);
}

export async function checkForUpdate(): Promise<UpdateInfo> {
  const a = app();
  if (!a) {
    return {
      Current: '',
      Latest: '',
      Notes: '',
      Source: '',
      Available: false,
      Ready: false,
      Skipped: true,
      Reason: ERR_NO_BINDING,
    };
  }
  return a.CheckForUpdate();
}

export async function prepareUpdate(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.PrepareUpdate();
}

export async function applyUpdate(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.ApplyUpdate();
}

export function onUpdateAvailable(cb: (info: UpdateInfo) => void): () => void {
  return EventsOn('update:available', (p: UpdateInfo) => {
    if (p?.Available) cb(p);
  });
}

// ---- 内嵌终端（中心区命令行）----
// 约定：所有终端数据都走 base64，避免任意字节被 JSON/UTF-16 转换破坏
//（xterm 的 onData 可能给出任意字节，Go 侧输出含 ANSI 与半截多字节序列）。

// openSessionTerminal 在中心区打开（或复用）某历史会话的内嵌终端。错误向上抛。
export async function openSessionTerminal(
  sessionId: string,
  cols: number,
  rows: number,
): Promise<TerminalInfo> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenSessionTerminal(sessionId, cols, rows);
}

// openWorkspaceTerminal 在工作区新开一个内嵌终端；toolId 为空串表示由 Go 侧选首选工具。
export async function openWorkspaceTerminal(
  wsPath: string,
  toolId: string,
  cols: number,
  rows: number,
): Promise<TerminalInfo> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenWorkspaceTerminal(wsPath, toolId, cols, rows);
}

// openShellTerminal 在预览区新开一个本地 shell 终端。错误向上抛。
export async function openShellTerminal(
  wsPath: string,
  cols: number,
  rows: number,
): Promise<TerminalInfo> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenShellTerminal(wsPath, cols, rows);
}

// openLoginTerminal 为指定工具打开跑官方交互式登录命令的终端（登录弹窗专用）。
// key 固定 login:<toolID>，同工具全局唯一（运行中重复打开直接复用）。
// 不支持登录（无 LoginCmdProvider / 未装且探测缺失）抛 err.login.unsupported。
export async function openLoginTerminal(
  toolID: string,
  cols: number,
  rows: number,
): Promise<TerminalInfo> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenLoginTerminal(toolID, cols, rows);
}

// ClipboardPaste 原生剪贴板快照（internal/desktop.ClipboardPaste）：路径优先于文本。
export interface ClipboardPaste {
  Text: string;
  Path: string;
}

// readClipboardPaste 读系统剪贴板（文本 / 文件 / 位图落盘路径），供终端 Ctrl+V 注入。
export async function readClipboardPaste(): Promise<ClipboardPaste> {
  const a = app();
  if (!a) return { Text: '', Path: '' };
  return a.ReadClipboardPaste();
}

// writeClipboardFiles 把文件树选中项（relPath 列表）写入系统剪贴板（CF_HDROP），资源管理器可直接粘贴。
export async function writeClipboardFiles(root: string, rels: string[]): Promise<void> {
  const a = app();
  if (!a) return;
  await a.WriteClipboardFiles(root, rels);
}

// PasteSummary 粘贴结果汇总（Go 侧 PasteFiles 返回）。
export interface PasteSummary {
  Moved: number;
  Copied: number;
  Renamed: string[]; // "a.txt → a (1).txt"
  Errors: string[];
}

// pasteFiles 把来源项粘贴进工作区目录 dirRel：
// treeRels 非空走树内剪贴板（move 由调用方决定），否则读系统剪贴板（剪切语义由 Go 侧 DropEffect 判定）。
export async function pasteFiles(
  wsPath: string,
  dirRel: string,
  treeRels: string[],
  move: boolean,
): Promise<PasteSummary> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.PasteFiles(wsPath, dirRel, treeRels, move);
}

// writeTerminal 把键盘输入写进终端（data 为 base64 编码的 UTF-8 字节）。
export async function writeTerminal(id: string, data: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.WriteTerminal(id, data);
  bumpTerminalBusy(id, { force: true });
}

// resizeTerminal 同步终端尺寸（FitAddon 变化时调用）。
export async function resizeTerminal(id: string, cols: number, rows: number): Promise<void> {
  const a = app();
  if (!a) return;
  suppressTerminalBusy(id);
  await a.ResizeTerminal(id, cols, rows);
}

// closeTerminal 关闭终端并结束其进程（幂等）。
export async function closeTerminal(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CloseTerminal(id);
}

// scrollbackTerminal 取终端最近输出的回放数据（base64，Go 侧 256KiB 环形缓冲）。
// 供 TerminalView 重挂载时重建滚动缓冲；未知/未就绪终端由调用方按错误跳过。
export async function scrollbackTerminal(id: string): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.ScrollbackTerminal(id);
}

// listTerminals 返回全部内嵌终端快照（用于重挂载后还原页签）。
export async function listTerminals(): Promise<TerminalInfo[]> {
  const a = app();
  if (!a) return [];
  return a.ListTerminals();
}


// newSessionWithTool 在外部终端窗口新建会话（次要入口）；toolId 为空串等价于 NewSession。
export async function newSessionWithTool(wsPath: string, toolId: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.NewSessionWithTool(wsPath, toolId);
}

// ---- 项目表（新建 / 逻辑删除 / 回收站）----

// createProject 弹出原生目录选择器并登记为新项目（显示名取目录名）。
// 用户取消返回空串（不算错误）；失败（目录不存在等）向上抛。
export async function createProject(): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.CreateProject();
}

// addSSHProject 登记远端目录为 ssh 工作区，返回 FormatSSHRef。
export async function addSSHProject(connID: string, remotePath: string): Promise<string> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.AddSSHProject(connID, remotePath);
}

// listRemoteDir 列出远端目录一层；absDir 空则从远端 $HOME 起步。
export async function listRemoteDir(connID: string, absDir: string): Promise<RemoteDirList> {
  const a = app();
  if (!a) return { dir: '', entries: [] };
  return a.ListRemoteDir(connID, absDir);
}

// hideProject 逻辑删除项目（只从列表隐藏并进回收站，磁盘内容不动）。错误向上抛。
export async function hideProject(path: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.HideProject(path);
}

// restoreProject 从回收站还原项目。错误向上抛。
export async function restoreProject(path: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RestoreProject(path);
}

// getDeletedProjects 返回回收站列表（最近删除的在前）；绑定不可用时返回空数组。
export async function getDeletedProjects(): Promise<DeletedProject[]> {
  const a = app();
  if (!a) return [];
  return a.GetDeletedProjects();
}

// onProjectsChanged 订阅项目表变更（新建/删除/还原），payload 带最新工作区列表，
// 返回取消订阅函数。调用方据此刷新列表或关闭已消失工作区的页签。
export function onProjectsChanged(cb: (payload: { workspaces: Workspace[] }) => void): () => void {
  return EventsOn('projects:changed', (p: { workspaces?: Workspace[] }) =>
    cb({ workspaces: p?.workspaces ?? [] }),
  );
}

// "notify:agent" 事件 payload（internal/agenthook.Payload 的 JSON 形态）；
// event 取值见 lib/agentNotify 的语义归纳（完成 / 等待确认）。
export interface AgentNotifyPayload {
  tool: string;
  event: string;
  /** 终端/聊天 manager 的 key，前端据此切到对应页签；外部窗口为 window:<标题>（无页签可切） */
  termKey: string;
  workspace: string;
  summary: string;
  raw: string;
  ts: number;
}

// onNotifyAgent 订阅 agent 通知事件（hook/OSC/ACP 聊天共用一条通道），返回取消订阅函数
export function onNotifyAgent(cb: (payload: AgentNotifyPayload) => void): () => void {
  return EventsOn('notify:agent', (p: Partial<AgentNotifyPayload>) =>
    cb({
      tool: p?.tool ?? '',
      event: p?.event ?? '',
      termKey: p?.termKey ?? '',
      workspace: p?.workspace ?? '',
      summary: p?.summary ?? '',
      raw: p?.raw ?? '',
      ts: p?.ts ?? 0,
    }),
  );
}

// onNotifyFocus 订阅原生气泡点击后的聚焦请求（Go Emit notify:focus），返回取消订阅函数。
export function onNotifyFocus(cb: (termKey: string) => void): () => void {
  return EventsOn('notify:focus', (p: { termKey?: string } | undefined) =>
    cb(p?.termKey ?? ''),
  );
}

// HubMessage 是 AgentHub 持久历史里的一条消息（internal/hub.Message 的 JSON 形态）。
// kind 取值 "user"（用户发出，气泡在右）/ "agent"（agent 回复，气泡在左）。
// status 仅用户消息使用："" = 已送达，"queued" = 排队中可撤回，"recalled" = 已撤回。
export interface HubMessage {
  id: number;
  kind: string;
  tool?: string;
  chatId?: string;
  termKey?: string;
  workspace?: string;
  // sessionTitle 是落盘时的会话标题快照：会话关闭/重启后 chats 反查不到标题，
  // 归因回退到该字段，避免气泡显示 #<id> 编码。
  sessionTitle?: string;
  // sessionId 是落盘时会话绑定的磁盘会话 ID 快照：会话未激活时「继续」快捷
  // 按钮靠它经 openSessionACP 精确恢复原会话；旧格式记录无此字段。
  sessionId?: string;
  text: string;
  event?: string;
  status?: string;
  // viaHub 标记该 user 消息由 AgentHub 管理者代发（非用户直接 @ 发送）
  viaHub?: boolean;
  // Ask 是管理者反问卡片的持久化载荷（Event=hub_manager_ask 时有值，internal/hub.AskWire）：
  // 前端据此渲染选项按钮；status=answered 表示已答复（按钮置灰）。
  ask?: HubAskWire;
  // Steps 是管理者思考链的工具调用序列（Event=hub_manager_think 时有值，
  // internal/hub.Step 的 JSON 形态，时间正序）：前端按轮分组折叠渲染；
  // 旧消息无此字段走纯 markdown。
  steps?: HubStep[];
  ts: number;
}

// HubAskStepWire 是多步反问中单步的载荷（internal/hub.AskStepWire 的 JSON 形态）。
export interface HubAskStepWire {
  question: string;
  options?: string[];
  mode: string;
}

// HubAskWire 是管理者反问卡片载荷（internal/hub.AskWire 的 JSON 形态）。
// mode 取值 single（单选按钮，缺省）/ multi（多选+确认）/ confirm（是/否）。
// steps 非空（≥2 项）表示多步问卷：用户逐题作答后一次性提交；单步反问只填
// 顶层三字段。
export interface HubAskWire {
  question: string;
  options?: string[];
  mode: string;
  steps?: HubAskStepWire[];
}

// HubStep 是管理者思考链的单步工具调用（internal/hub.Step 的 JSON 形态）。
// tool 为 wire 原名（chips 保持原名供技术用户对照）；round 为管理者循环轮次。
export interface HubStep {
  tool: string;
  round: number;
}

// HubArchiveMonth 是一个归档月份及其条数（internal/hub.ArchiveMonth 的 JSON 形态）。
export interface HubArchiveMonth {
  month: string; // "YYYY-MM"
  count: number;
}

// listHubMessages 拉取 AgentHub 最近的消息历史（live 部分，最多 500 条）。
export async function listHubMessages(): Promise<HubMessage[]> {
  const a = app();
  if (!a) return [];
  return a.ListHubMessages();
}

// listHubArchive 拉取归档月份列表（新在前），供 Hub 的「历史」入口展示。
export async function listHubArchive(): Promise<HubArchiveMonth[]> {
  const a = app();
  if (!a) return [];
  return a.ListHubArchive();
}

// loadHubArchive 读取某月归档全量消息。
export async function loadHubArchive(month: string): Promise<HubMessage[]> {
  const a = app();
  if (!a) return [];
  return a.LoadHubArchive(month);
}

// clearHubMessages 清空 AgentHub 的 live 消息（归档保留）；供 /clear 客户端命令。
export async function clearHubMessages(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.ClearHubMessages();
}

// HubReply 是共享命令层（internal/hub.Reply）的一条回复文本，按序展示。
export interface HubReply {
  Text: string;
  // Sent 标记一次成功投递（当前仅待选编号发送），前端无需处理。
  Sent?: boolean;
}

// HubPickView 是 HubPickTarget / HubSmartSend 的返回（internal/desktop.HubPickView）：
// Pending=true 表示正文已暂存进待选菜单，可清空草稿；false 时（无会话/
// 其他菜单进行中）应保留草稿，避免用户正文丢失。
// Cancelled=true 表示本轮智能路由已被用户中断，调用方既不清草稿也不回落待选。
export interface HubPickView {
  Replies: HubReply[];
  Pending: boolean;
  Cancelled?: boolean;
}

// hubCommand 把输入透传给 Go 侧共享命令层（internal/desktop/weixin.go HubCommand）。
// 微信桥与桌面端 AgentHub 同源同语义；失败抛错由调用方经 backendError 提示。
export async function hubCommand(text: string): Promise<HubReply[]> {
  const a = app();
  if (!a) return [];
  return a.HubCommand(text);
}

// hubPickTarget 在无精确目标时把待发正文交给共享命令层：后端输出编号会话列表并
// 暂存正文，用户回复数字（仍走 hubCommand）完成激活与发送；与微信桥同一语义。
export async function hubPickTarget(text: string): Promise<HubPickView> {
  const a = app();
  if (!a) return { Replies: [], Pending: false };
  return a.HubPickTarget(text);
}

// hubSmartSend 在无精确目标时先试智能路由（internal/desktop/hubroute.go
// HubSmartSend）：成功则执行决策并返回回执；Pending=true 表示未接管（逃生门/
// 菜单挂起/反问超限/未配置/不可执行），调用方回落 hubPickTarget 待选菜单。
// reqID 是本轮请求标识：后端据此推送 hub:progress 里程碑，并支持中途取消。
export async function hubSmartSend(reqID: string, text: string): Promise<HubPickView> {
  const a = app();
  if (!a) return { Replies: [], Pending: true };
  return a.HubSmartSend(reqID, text);
}

// cancelHubSmartSend 中断一轮进行中的智能路由（用户点「中断」按钮）。
// 后端取消 ctx 并让该轮返回 Cancelled，调用方据此不回落待选、不清草稿。
export async function cancelHubSmartSend(reqID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelHubSmartSend(reqID);
}

// hubAskAnswer 答复管理者反问卡片（internal/desktop/ask.go HubAskAnswer）：
// 后端从挂起态续跑管理者循环并把产出落盘（回执/新卡片经 hub:changed 回流），
// 同时把卡片标记为已答复。reqID 与 hubSmartSend 同语义：推送 hub:progress
// 里程碑并支持中途取消。Pending=true = 在途守卫命中（静默回落）；
// 卡片已过期报 err.hub.ask_expired（reject，调用方经 backendError 提示）。
export async function hubAskAnswer(reqID: string, answer: string): Promise<HubPickView> {
  const a = app();
  if (!a) return { Replies: [], Pending: true };
  return a.HubAskAnswer(reqID, answer);
}

// saveHubDefaultCreate 把「默认 agent 工具 + 模型」写穿到后端 config.yaml
//（localStorage 之外的跨端副本），供微信桥 #en 读取；modelId 空 = 工具默认模型。
export async function saveHubDefaultCreate(toolId: string, modelId: string | null): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SaveHubDefaultCreate(toolId, modelId ?? '');
}

// saveHubRouteMode 把路由模式写穿到后端 config.yaml（跨端副本，工具化路由层
// 动态读这里）；纯浏览器调试（无绑定）静默跳过。
export async function saveHubRouteMode(mode: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SaveHubRouteMode(mode);
}

// recallHubMessage 撤回一条排队中的 Hub 用户消息（后端从队列真移除并标记已撤回）。
export async function recallHubMessage(id: number): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RecallHubMessage(id);
}

// onHubChanged 订阅 AgentHub 历史变更（Go 落盘后 Emit hub:changed），返回取消订阅函数。
export function onHubChanged(cb: () => void): () => void {
  return EventsOn('hub:changed', () => cb());
}

// onAgentHubChanged 订阅 AgentHub 配置变更（总开关/参数保存后由后端广播）。
// 载荷带 enabled 时首页直接采用，避免重读失败导致仍显示旧状态。
export function onAgentHubChanged(cb: (enabled?: boolean) => void): () => void {
  return EventsOn('agenthub:changed', (p?: { enabled?: boolean }) => cb(p?.enabled));
}

// onHubBusy 订阅 AgentHub 忙碌状态（Go 激活/新建会话前后 Emit hub:busy true/false），
// 前端据此显示「正在启动 agent」动画；返回取消订阅函数。
export function onHubBusy(cb: (busy: boolean) => void): () => void {
  return EventsOn('hub:busy', (busy: boolean) => cb(!!busy));
}

// HubProgress 是一轮智能路由的进度里程碑（internal/desktop.hubProgress 的 JSON 形态）。
// id 对应 hubSmartSend 的 reqID；step 是稳定 key（ui.hub.thinking_*），前端据此
// 展示当前阶段，让用户在等首 token 期间看到「正在做什么」而不是空白。
// tool/round 是 thinking_tool 帧的扩展字段（循环内一次工具调用；旧帧缺省），
// 前端累积成步骤时间线逐条渲染，不再只显示最后一帧。
export interface HubProgress {
  id: string;
  step: string;
  tool?: string;
  round?: number;
}

// onHubProgress 订阅智能路由进度（Go 侧 Emit hub:progress），返回取消订阅函数。
export function onHubProgress(cb: (p: HubProgress) => void): () => void {
  return EventsOn('hub:progress', (p: HubProgress) => cb(p));
}

// Requirement 是需求列表里的一条（internal/requirements.Item 的 JSON 形态）。
// priority: high | medium | low（Go 侧非法值回退 medium）；
// dispatchedTo 非空表示已派发到该工作区路径；
// status: pending | active | done | archived（Go 侧必出，但旧持久化数据可能缺，
// 声明为可选、使用方兜底 'pending'）；chatId 非空表示已派发的会话 ID；
// sessionTitle 是关联会话标题的落盘快照（会话关闭/重启后仍可展示会话名，
// 实时标题由前端活跃会话镜像覆盖）；archivedAt 为归档时间戳（纳秒，Go UnixNano）。
export interface Requirement {
  id: string;
  text: string;
  priority: 'high' | 'medium' | 'low';
  tags: string[];
  // project 是需求所属项目（工作区路径）；v2 起后端必填，存量迁移可能留空
  project?: string;
  dispatchedTo?: string;
  status?: 'pending' | 'active' | 'done' | 'archived';
  chatId?: string;
  // sessionId 是磁盘会话 ID（跨进程稳定）；旧数据可能缺失
  sessionId?: string;
  sessionTitle?: string;
  archivedAt?: number;
  ts: number;
}

// listRequirements 拉取全部需求条目（最新在前）；绑定不可用时返回空数组。
export async function listRequirements(): Promise<Requirement[]> {
  const a = app();
  if (!a) return [];
  return (await a.ListRequirements()) ?? [];
}

// addRequirement 新增一条需求（project 必填，工作区路径）；错误向上抛，由调用方呈现。
export async function addRequirement(
  project: string,
  text: string,
  priority: string,
  tags: string[],
): Promise<Requirement> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.AddRequirement(project, text, priority, tags);
}

// updateRequirement 修改需求（项目/文本/优先级/标签整体替换）；错误向上抛。
export async function updateRequirement(
  id: string,
  project: string,
  text: string,
  priority: string,
  tags: string[],
): Promise<Requirement> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.UpdateRequirement(id, project, text, priority, tags);
}

// deleteRequirement 删除需求（幂等）；错误向上抛。
export async function deleteRequirement(id: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.DeleteRequirement(id);
}

// markRequirementDispatched 标记需求已派发到某工作区并关联会话 ID 与标题快照；
// title 为该会话当前标题（新建占位或磁盘标题），标题后续变化由 Go 侧回填；
// sessionId 为磁盘会话 ID（跨进程稳定，桌面端重启后据此恢复绑定），可空。
// 错误向上抛。
export async function markRequirementDispatched(
  id: string,
  workspace: string,
  chatID: string,
  title: string,
  sessionId?: string,
): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.MarkRequirementDispatched(id, workspace, chatID, title, sessionId ?? '');
}

// archiveRequirement 归档需求；released 表示关联会话是否已关闭（空闲自动关闭），
// chatId 为关联的会话 ID（无关联为空串）。错误向上抛。
export async function archiveRequirement(id: string): Promise<{ released: boolean; chatId?: string }> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  const r = await a.ArchiveRequirement(id);
  return { released: !!r?.released, chatId: r?.chatId || undefined };
}

// setRequirementStatus 设置需求状态（active | done）；错误向上抛。
export async function setRequirementStatus(id: string, status: 'active' | 'done'): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetRequirementStatus(id, status);
}

// onRequirementsChanged 订阅需求列表变更（写操作后 Go Emit requirements:changed），
// 返回取消订阅函数。调用方据此重拉列表。
export function onRequirementsChanged(cb: () => void): () => void {
  return EventsOn('requirements:changed', () => cb());
}

// onTerminalData 订阅终端输出（data 为 base64），返回取消订阅函数
export function onTerminalData(cb: (payload: { id: string; data: string }) => void): () => void {
  return EventsOn('terminal:data', (p: { id?: string; data?: string }) =>
    cb({ id: p?.id ?? '', data: p?.data ?? '' }),
  );
}

// onTerminalExit 订阅终端退出（进程结束），返回取消订阅函数
export function onTerminalExit(cb: (payload: { id: string; exitCode: number }) => void): () => void {
  return EventsOn('terminal:exit', (p: { id?: string; exitCode?: number }) =>
    cb({ id: p?.id ?? '', exitCode: p?.exitCode ?? 0 }),
  );
}

// ---- 颜色模式 ----

// getAppearance 返回当前模式与解析后的明暗；绑定不可用时返回跟随系统的兜底值。
export async function getAppearance(): Promise<AppearanceInfo> {
  const a = app();
  if (!a) {
    const dark =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-color-scheme: dark)').matches;
    return { mode: 'system', resolved: dark ? 'dark' : 'light', fontSize: 13, showWhitespace: false };
  }
  return a.GetAppearance();
}

// setAppearanceMode 设置颜色模式（写回 config.yaml），错误向上抛。
export async function setAppearanceMode(mode: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetAppearanceMode(mode);
}

// setAppearanceFontSize 设置全局字号（写回 config.yaml），错误向上抛。
export async function setAppearanceFontSize(n: number): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetAppearanceFontSize(n);
}

// setAppearanceShowWhitespace 设置编辑器空白字符显示（写回 config.yaml），错误向上抛。
export async function setAppearanceShowWhitespace(show: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetAppearanceShowWhitespace(show);
}

// onAppearanceChanged 订阅颜色模式/系统明暗变化，返回取消订阅函数。
export function onAppearanceChanged(cb: (info: AppearanceInfo) => void): () => void {
  return EventsOn('appearance:changed', (p: AppearanceInfo) =>
    cb({
      mode: p?.mode ?? 'system',
      resolved: p?.resolved ?? 'dark',
      fontSize: typeof p?.fontSize === 'number' ? p.fontSize : 13,
      showWhitespace: !!p?.showWhitespace,
    }),
  );
}

// ---- 语言 ----

// LanguageInfo 是语言设置的 JSON 形态（internal/desktop/language.go）。
export interface LanguageInfo {
  configured: string; // en | zh-CN | system | 外部 locale 码
  resolved: string; // 解析后的实际语言码（en | zh-CN | 外部码）
}

// getLanguage 返回当前语言配置与解析结果；绑定不可用时兜底内置默认（en）。
export async function getLanguage(): Promise<LanguageInfo> {
  const a = app();
  if (!a) return { configured: 'en', resolved: 'en' };
  return a.GetLanguage();
}

// setLanguage 设置语言（Go 侧校验 + 持久化 + 广播 language:changed），错误向上抛。
export async function setLanguage(lang: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetLanguage(lang);
}

// loadExternalLocales 读取外部语言包（文件名如 ja.json → 文件内容）；无绑定返回空表。
export async function loadExternalLocales(): Promise<Record<string, string>> {
  const a = app();
  if (!a) return {};
  return (await a.LoadExternalLocales()) ?? {};
}

// onLanguageChanged 订阅语言变更（Go 侧 SetLanguage 后广播），返回取消订阅函数。
export function onLanguageChanged(cb: (info: LanguageInfo) => void): () => void {
  return EventsOn('language:changed', (p: LanguageInfo) =>
    cb({ configured: p?.configured ?? 'en', resolved: p?.resolved ?? 'en' }),
  );
}

// ---- 关闭行为 ----

// getCloseBehavior 返回当前关闭行为（tray | exit）；绑定不可用时兜底 tray。
export async function getCloseBehavior(): Promise<string> {
  const a = app();
  if (!a) return 'tray';
  return a.GetCloseBehavior();
}

// setCloseBehavior 设置关闭行为（Go 侧校验并写回 config.yaml），错误向上抛。
export async function setCloseBehavior(mode: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SetCloseBehavior(mode);
}

// ---- 开机自启动 ----

// getAutostartInfo 返回自启动支持与开启状态；绑定缺失或调用抛错（dev 构建 /
// 老后端）一律视为不支持，前端据此整体隐藏该设置区块。
export async function getAutostartInfo(): Promise<AutostartInfoView> {
  const a = app();
  if (!a) return { Supported: false, Enabled: false };
  try {
    return await a.AutostartInfo();
  } catch {
    return { Supported: false, Enabled: false };
  }
}

// setAutostart 切换开机自启动（Go 侧先写注册表再落盘 config，不落半态）；
// 错误向上抛（wire key），由调用方经 backendError 呈现。
export async function setAutostart(on: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetAutostart(on);
}

// ---- 模型配置 ----

// getModelConfig 返回模型注入配置（多平台列表；密钥只回传是否已设置的布尔）；绑定不可用时兜底空配置。
export async function getModelConfig(): Promise<ModelConfigView> {
  const a = app();
  if (!a) {
    return {
      Enabled: false,
      Platforms: [],
      ActivePlatformID: '',
      ActiveModel: '',
    };
  }
  return a.GetModelConfig();
}

// setModelConfig 保存模型注入配置（整体保存：列表不含的平台即删除；
// APIKey 留空不改、ClearAPIKey 为真清除），错误向上抛。
export async function setModelConfig(input: ModelConfigInput): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetModelConfig(input);
}

// ToolSyncView / ToolSyncInput 是按工具定制模型同步的绑定视图。
export interface ClaudeSlots {
  Model: string;
  Sonnet: string;
  Opus: string;
  Haiku: string;
}

export interface ToolSyncView {
  Enabled: boolean;
  Claude: ClaudeSlots;
  // ToolPlatforms 是统一的每工具平台映射（toolID → 平台 ID），取代旧
  // ClaudePlatform/CodeBuddyPlatform 单字段；缺失/悬空由消费方回落第一个平台。
  ToolPlatforms: Record<string, string> | null;
  OpenCode: Record<string, string[]> | null;
  CodeBuddy: string[] | null;
}

export interface ToolSyncInput {
  Enabled: boolean;
  Claude: ClaudeSlots;
  ToolPlatforms: Record<string, string>;
  OpenCode: Record<string, string[]>;
  CodeBuddy: string[];
}

// setModelEnabled 设置模型平台总开关并立即落盘生效（关闭即调度清理同步），错误向上抛。
export async function setModelEnabled(enabled: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetModelEnabled(enabled);
}

// deleteModelPlatform 删除单个平台并立即落盘生效（默认平台回落、悬空默认模型清理），错误向上抛。
export async function deleteModelPlatform(platformID: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.DeleteModelPlatform(platformID);
}

// setActiveModelSelection 成对设置 kshell 当前平台/默认模型并立即落盘生效，错误向上抛。
export async function setActiveModelSelection(platformID: string, model: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetActiveModelSelection(platformID, model);
}

// getToolSyncConfig 返回单个工具的定制模型同步配置；绑定不可用时兜底未启用空配置。
export async function getToolSyncConfig(toolID: string): Promise<ToolSyncView> {
  const a = app();
  if (!a) {
    return {
      Enabled: false,
      Claude: { Model: '', Sonnet: '', Opus: '', Haiku: '' },
      ToolPlatforms: {},
      OpenCode: {},
      CodeBuddy: [],
    };
  }
  return a.GetToolSyncConfig(toolID);
}

// setToolSyncConfig 保存单个工具的定制模型同步配置并立即生效，错误向上抛。
export async function setToolSyncConfig(toolID: string, input: ToolSyncInput): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetToolSyncConfig(toolID, input);
}

export async function listModelPresets(): Promise<ModelPreset[]> {
  const a = app();
  if (!a) return [];
  return a.ListModelPresets();
}

// WorkbuddyModelView 是 WorkBuddy 原生模型候选（导入勾选清单的一行）。
export interface WorkbuddyModelView {
  ID: string;
  Name: string;
  ContextWindow: number;
}

// WorkbuddyScanView 是「从 WorkBuddy 导入」扫描结果：Installed/CredentialOK
// 决定入口可用性，ErrKey 为稳定错误 key（translateBackend 渲染）。
export interface WorkbuddyScanView {
  Installed: boolean;
  CredentialOK: boolean;
  ErrKey: string;
  Region: string;
  Models: WorkbuddyModelView[];
}

// scanWorkbuddyPlatform 扫描本机 WorkBuddy：凭据可用时返回原生模型候选清单。
// 绑定不可用时返回未安装视图（入口隐藏，与后端语义一致）。
export async function scanWorkbuddyPlatform(): Promise<WorkbuddyScanView> {
  const a = app();
  if (!a) {
    return { Installed: false, CredentialOK: false, ErrKey: 'err.workbuddy.not_installed', Region: '', Models: [] };
  }
  return a.ScanWorkbuddyPlatform();
}

// fetchAvailableModels 用表单当前值直拉双端点；platformID 仅作后端日志标识，不参与拉取。
export async function fetchAvailableModels(
  platformID: string,
  openaiURL: string,
  anthropicURL: string,
  apiKey: string,
): Promise<ModelsFetchView> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.FetchAvailableModels(platformID, openaiURL, anthropicURL, apiKey);
}

export async function getSessionMode(): Promise<string> {
  const a = app();
  if (!a) return 'tui';
  return a.GetSessionMode();
}

export async function setSessionMode(mode: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SetSessionMode(mode);
}

export async function getPermissionMode(): Promise<string> {
  const a = app();
  if (!a) return 'default';
  return a.GetPermissionMode();
}

export async function setPermissionMode(mode: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SetPermissionMode(mode);
}

// ---- ACP 聊天 ----

export async function openSession(sessionID: string): Promise<OpenedSession> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenSession(sessionID);
}

export async function openSessionACP(sessionID: string): Promise<OpenedSession> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenSessionACP(sessionID);
}

export async function openWorkspace(wsID: string, toolID: string): Promise<OpenedSession> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenWorkspace(wsID, toolID);
}

export async function openWorkspaceACP(
  wsID: string,
  toolID: string,
  modelID: string | null = null,
): Promise<OpenedSession> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.OpenWorkspaceACP(wsID, toolID, modelID ?? '');
}

export async function sendChatPrompt(id: string, text: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SendChatPrompt(id, text);
}

// sendChatPromptDirect 是 ACP 窗口的直投：跳过 AgentHub 工具化路由（LLM 分发），
// 也不解析 #f 指令——目标会话已确定，用户消息必须立即到达时间线。
export async function sendChatPromptDirect(id: string, text: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SendChatPromptDirect(id, text);
}

export async function sendChatPromptBlocks(id: string, blocks: ChatBlock[]): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SendChatPromptBlocks(id, blocks);
}

export async function listChatModels(id: string): Promise<ChatModelsView | null> {
  const a = app();
  if (!a) return null;
  return a.ListChatModels(id);
}

// listToolPlatformModels 返回某工具在 ACP 模型下拉中出现的 kshell 平台注入模型
// （后端复用 mergeConfigModels，与 ACP 会话窗口下拉口径完全同源；ToolSync 门控
// 在后端）。绑定不可用兜底空数组，调用方回落纯缓存列表。
export async function listToolPlatformModels(toolId: string): Promise<ToolModelOption[]> {
  const a = app();
  if (!a || !toolId) return [];
  const view = await a.ToolPlatformModels(toolId);
  return (view ?? []).map((m) => ({ id: m.ID, name: m.Name || m.ID }));
}

export async function setChatModel(id: string, modelID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SetChatModel(id, modelID);
}

export async function listChatConfigOptions(id: string): Promise<ChatConfigOptionsView | null> {
  const a = app();
  if (!a) return null;
  return a.ListChatConfigOptions(id);
}

export async function setChatConfigOption(id: string, configID: string, value: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.SetChatConfigOption(id, configID, value);
}

export async function respondChatElicitation(id: string, requestID: string, action: ChatElicitationAction, content: Record<string, unknown>): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RespondChatElicitation(id, requestID, action, content);
}

export async function cancelChatElicitation(id: string, requestID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelChatElicitation(id, requestID);
}

export async function listChatCommands(id: string): Promise<ChatCommand[]> {
  const a = app();
  if (!a) return [];
  return a.ListChatCommands(id);
}

export async function cancelChat(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelChat(id);
}

export async function respondChatPermission(id: string, requestID: string, optionID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RespondChatPermission(id, requestID, optionID);
}

export async function cancelChatPermission(id: string, requestID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelChatPermission(id, requestID);
}

export async function closeChat(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CloseChat(id);
}

export async function listChats(): Promise<ChatInfo[]> {
  const a = app();
  if (!a) return [];
  return a.ListChats();
}

export async function chatHistory(id: string): Promise<ChatUpdate[]> {
  const a = app();
  if (!a) return [];
  return a.ChatHistory(id);
}

// listChatQueue 拉取后端待发送队列快照（ChatView 挂载/会话切换时回填）。
export async function listChatQueue(id: string): Promise<ChatQueueItem[]> {
  const a = app();
  if (!a) return [];
  return (await a.ListChatQueue(id)) ?? [];
}

// removeChatQueued 撤销一条后端排队消息（Hub 来源会同步标 recalled）。
export async function removeChatQueued(id: string, itemID: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RemoveChatQueued(id, itemID);
}

export function onTerminalMeta(cb: (info: TerminalInfo) => void): () => void {
  return EventsOn('terminal:meta', (p: TerminalInfo) => {
    if (p?.ID) cb(p);
  });
}

export function onChatMeta(cb: (info: ChatInfo) => void): () => void {
  return EventsOn('chat:meta', (p: ChatInfo) => {
    if (p?.ID) cb(p);
  });
}

export function onArchiveSuggest(cb: (p: { ref: string; summary: string }) => void): () => void {
  return EventsOn('archive:suggest', (p: { ref?: string; summary?: string }) => {
    if (p?.ref) cb({ ref: p.ref, summary: p.summary ?? '' });
  });
}

export function onArchiveChanged(cb: () => void): () => void {
  return EventsOn('archive:changed', () => cb());
}

export async function archivedIDs(): Promise<string[]> {
  const a = app();
  if (!a) return [];
  return (await a.ArchivedIDs()) ?? [];
}

export async function confirmArchive(ref: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.ConfirmArchive(ref);
}

export async function archiveSession(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.ArchiveSession(id);
}

export async function restoreSession(id: string): Promise<void> {
  const a = app();
  if (!a) return;
  await a.RestoreSession(id);
}

// 批量归档/恢复，返回后端实际变更数。
export async function batchArchiveSessions(ids: string[]): Promise<number> {
  const a = app();
  if (!a) return 0;
  return a.BatchArchiveSessions(ids);
}

export async function batchRestoreSessions(ids: string[]): Promise<number> {
  const a = app();
  if (!a) return 0;
  return a.BatchRestoreSessions(ids);
}

export function onChatUpdate(cb: (p: { id: string; update: ChatUpdate }) => void): () => void {
  return EventsOn('chat:update', (p: { id?: string; update?: ChatUpdate }) =>
    cb({ id: p?.id ?? '', update: p?.update as ChatUpdate }),
  );
}

export function onChatPermission(cb: (p: { id: string; request: ChatPermissionRequest }) => void): () => void {
  return EventsOn('chat:permission', (p: { id?: string; request?: ChatPermissionRequest }) =>
    cb({ id: p?.id ?? '', request: p?.request as ChatPermissionRequest }),
  );
}

export function onChatExit(cb: (p: { id: string; exitCode: number; error: string }) => void): () => void {
  return EventsOn('chat:exit', (p: { id?: string; exitCode?: number; error?: string }) =>
    cb({ id: p?.id ?? '', exitCode: p?.exitCode ?? 0, error: p?.error ?? '' }),
  );
}

// chat:status 是后端权威状态推送（running/ready），与时间线 Seq 解耦。
// 前端据此在丢失 turn_done 事件时也能回落，不再永久停在运行中。
export function onChatStatus(cb: (p: { id: string; status: string; seq: number }) => void): () => void {
  return EventsOn('chat:status', (p: { id?: string; status?: string; seq?: number }) =>
    cb({ id: p?.id ?? '', status: p?.status ?? '', seq: p?.seq ?? 0 }),
  );
}

export function onChatCommands(cb: (p: { id: string; commands: ChatCommand[] }) => void): () => void {
  return EventsOn('chat:commands', (p: { id?: string; commands?: ChatCommand[] }) =>
    cb({ id: p?.id ?? '', commands: p?.commands ?? [] }),
  );
}

// onChatQueue 订阅后端待发送队列全量快照（入队/出队/撤销/清空时推送）。
export function onChatQueue(cb: (p: { id: string; items: ChatQueueItem[] }) => void): () => void {
  return EventsOn('chat:queue', (p: { id?: string; items?: ChatQueueItem[] }) =>
    cb({ id: p?.id ?? '', items: p?.items ?? [] }),
  );
}

// onChatModels 订阅 chat:models：chat.Manager Open 完成后补偿推送模型视图，
// 修复握手期 ChatView 挂载拉 ListChatModels 拿空的竞态。
export function onChatModels(cb: (p: { id?: string; models?: ChatModelsView | null }) => void): () => void {
  return EventsOn('chat:models', (p: { id?: string; models?: ChatModelsView | null }) => cb(p ?? {}));
}

// onChatConfig 订阅 chat:config：agent 的 config_option_update 推送，全量替换配置视图。
// 缺 id 或 options 的事件直接丢弃，避免用空视图覆盖已有配置。
export function onChatConfig(cb: (p: { id: string; options: ChatConfigOptionsView }) => void): () => void {
  return EventsOn('chat:config', (p: { id?: string; options?: ChatConfigOptionsView }) => {
    if (!p?.id || !p.options) return;
    cb({ id: p.id, options: p.options });
  });
}

// onChatElicitation 订阅 chat:elicitation：agent 请求用户填写表单。
// 缺 id 或 request 的事件直接丢弃：空表单渲染成弹窗会误导用户。
export function onChatElicitation(cb: (p: { id: string; request: ChatElicitationRequest }) => void): () => void {
  return EventsOn('chat:elicitation', (p: { id?: string; request?: ChatElicitationRequest }) => {
    if (!p?.id || !p.request) return;
    cb({ id: p.id, request: p.request });
  });
}

// 微信桥（internal/desktop/weixin.go）
// WeixinBind 发起扫码绑定，返回二维码内容 URL（前端转二维码图）。
export async function weixinBind(): Promise<string> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.WeixinBind();
}

// WeixinBindStatus 返回绑定状态：idle / pending / ok / expired。
export async function weixinBindStatus(): Promise<string> {
  const a = app();
  if (!a) return 'idle';
  return a.WeixinBindStatus();
}

// WeixinUnbind 解绑并清空凭据。
export async function weixinUnbind(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.WeixinUnbind();
}

// WeixinStatus 返回微信桥状态快照；桥未装配时 Go 返回零值也正常返回，
// 仅调用本身失败（异常）时返回 null，由调用方呈现错误态。
export async function weixinStatus(): Promise<WeixinStatusView | null> {
  const a = app();
  if (!a) return null;
  try {
    return await a.WeixinStatus();
  } catch {
    return null;
  }
}

// WeixinSetSummary 切换「长回复压缩汇总」开关（落盘并即时生效）。
export async function weixinSetSummary(on: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.WeixinSetSummary(on);
}

// GetAgentHubSettings 返回 AgentHub 设置；无绑定时返回默认值（启用、5 分钟、默认直通集）。
export async function getAgentHubSettings(): Promise<AgentHubSettings> {
  const a = app();
  if (!a) {
    return {
      enabled: true,
      heartbeat_minutes: 5,
      direct_patterns: null,
      default_tool: '',
      default_model: '',
      route_mode: '',
    };
  }
  return a.GetAgentHubSettings();
}

// SetAgentHubEnabled 立即翻转启用开关（关闭时 Hub 面板收起、微信扫码门控生效）。
export async function setAgentHubEnabled(enabled: boolean): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetAgentHubEnabled(enabled);
}

// SaveAgentHubSettings 落盘心跳阈值与直通关键词（每行一条，空行/空白剔除由调用方完成）。
export async function saveAgentHubSettings(
  heartbeatMinutes: number,
  directPatterns: string[],
): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SaveAgentHubSettings({ heartbeat_minutes: heartbeatMinutes, direct_patterns: directPatterns });
}

// 本地语音转写（internal/desktop/asr.go）
// GetASRStatus 返回引擎安装状态与持久化配置；无绑定时返回 null，调用本身失败也
// 返回 null（与 weixinStatus 同口径，由调用方呈现错误态）。
export async function getASRStatus(): Promise<ASRStatusView | null> {
  const a = app();
  if (!a) return null;
  try {
    return await a.GetASRStatus();
  } catch {
    return null;
  }
}

// GetASRInstallLog 读取当前/上次安装任务日志（切页恢复进度用）。
export async function getASRInstallLog(): Promise<string> {
  const a = app();
  if (!a) return '';
  return a.GetASRInstallLog();
}

// InstallASRLocal 启动后台安装（下载引擎+模型）。重复点击由后端忙锁兜底。
export async function installASRLocal(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.InstallASRLocal();
}

// UninstallASRLocal 删除本地引擎目录并关闭 asr.enabled。
export async function uninstallASRLocal(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.UninstallASRLocal();
}

// SaveASRSettings 落盘本地转写配置，返回归一化后的最新状态。
export async function saveASRSettings(input: ASRSettingsInput): Promise<ASRStatusView> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.SaveASRSettings(input);
}

// onASRInstallProgress 订阅安装进度（asr:install:progress）：百分比粒度由后端
// 限制在快照变化时，前端直接渲染即可。
export function onASRInstallProgress(cb: (p: ASRProgressView) => void): () => void {
  return EventsOn('asr:install:progress', (p?: Partial<ASRProgressView>) =>
    cb({ phase: p?.phase ?? '', pct: Number(p?.pct ?? 0), overall: Number(p?.overall ?? 0) }),
  );
}

// onASRInstallLog 订阅安装日志行（asr:install:log）。
export function onASRInstallLog(cb: (text: string) => void): () => void {
  return EventsOn('asr:install:log', (p: { text?: string }) => cb(p?.text ?? ''));
}

// onASRInstallDone 订阅安装结束（asr:install:done）：ok=false 时带 error。
export function onASRInstallDone(cb: (p: { ok: boolean; error?: string }) => void): () => void {
  return EventsOn('asr:install:done', (p: { ok?: boolean; error?: string }) =>
    cb({ ok: Boolean(p?.ok), error: p?.error }),
  );
}

// ---- 屏幕抓取（截图 / GIF 录制） ----

export interface CaptureResult {
  Kind: string; // screenshot | gif
  Path: string;
  Bytes: number;
  Width: number;
  Height: number;
  Frames: number;
  Dropped: number;
  DurationMs: number;
  Copied: boolean;
  // Deliver 是结果去向（attach|copy，空=无预览场景），仅 capture:done 事件携带。
  Deliver?: string;
}

export interface GifSettingsView {
  FPS: number;
  MaxSeconds: number;
  MaxWidth: number;
  Colors: number;
  Loop: boolean;
}

export interface HotkeyStatusView {
  Action: string; // toggle_window | screenshot | gif
  Combo: string;
  Registered: boolean;
  ErrorKey?: string;
  Detail?: string;
}

export interface CaptureSettingsView {
  Supported: boolean;
  Enabled: boolean;
  ScreenshotHotkey: string;
  GIFHotkey: string;
  ToggleWindowHotkey: string;
  IncludeCursor: boolean;
  HideWindow: boolean;
  SaveScreenshots: boolean;
  OutputDir: string;
  EffectiveOutputDir: string;
  GIF: GifSettingsView;
  HotkeyStatus: HotkeyStatusView[] | null;
  State: string; // idle | capturing | selecting | recording | finalizing
}

export interface CaptureSettingsInput {
  Enabled: boolean;
  ScreenshotHotkey: string;
  GIFHotkey: string;
  ToggleWindowHotkey: string;
  IncludeCursor: boolean;
  HideWindow: boolean;
  SaveScreenshots: boolean;
  OutputDir: string;
  GIF: GifSettingsView;
}

const CAPTURE_UNSUPPORTED: CaptureSettingsView = {
  Supported: false,
  Enabled: false,
  ScreenshotHotkey: '',
  GIFHotkey: '',
  ToggleWindowHotkey: '',
  IncludeCursor: false,
  HideWindow: false,
  SaveScreenshots: false,
  OutputDir: '',
  EffectiveOutputDir: '',
  GIF: { FPS: 8, MaxSeconds: 15, MaxWidth: 1280, Colors: 256, Loop: true },
  HotkeyStatus: null,
  State: 'idle',
};

export async function captureScreenshot(): Promise<CaptureResult> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.CaptureScreenshot();
}

// captureScreenshotRegion 启动「框选 → 区域截图」异步入口；结果经 capture:done 推送。
export async function captureScreenshotRegion(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.CaptureScreenshotRegion();
}

// cancelCaptureSelection 取消当前框选（截图/录制共用）；无绑定时静默返回。
export async function cancelCaptureSelection(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelCaptureSelection();
}

// readCaptureData 读取最近一次成功抓取结果（PNG/GIF）供预览；无绑定时返回 null。
export async function readCaptureData(path: string): Promise<FileBytes | null> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.ReadCaptureData(path);
}

// revealCapture 在系统文件管理器中定位最近抓取结果；无绑定时抛稳定错误。
export async function revealCapture(path: string): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.RevealCapture(path);
}

export async function captureGifRegion(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.CaptureGifRegion();
}

export async function cancelGifRegion(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelGifRegion();
}

export async function stopGifRecording(): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.StopGifRecording();
}

export async function getCaptureSettings(): Promise<CaptureSettingsView> {
  const a = app();
  if (!a) return CAPTURE_UNSUPPORTED;
  // 调用失败按「不支持」返回：入口隐藏比抛出异常更安全（避免面板/设置页整体报错），
  // 真正的失败细节仍会在 desktop.log 留痕。
  return a.GetCaptureSettings().catch(() => CAPTURE_UNSUPPORTED);
}

export async function setCaptureSettings(input: CaptureSettingsInput): Promise<void> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  await a.SetCaptureSettings(input);
}

export async function openCapturesDir(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.OpenCapturesDir();
}

export function onCaptureStatus(cb: (view: CaptureSettingsView) => void): () => void {
  return EventsOn('capture:status', (view: CaptureSettingsView) => cb(view));
}

export function onCaptureDone(cb: (res: CaptureResult) => void): () => void {
  return EventsOn('capture:done', (res: CaptureResult) => cb(res));
}

// 说明：AgentHubPanel 订阅该事件生成待发送附件 chips 与「最近结果」预览/定位。

export function onCaptureError(cb: (payload: { Key: string; Kind: string }) => void): () => void {
  return EventsOn('capture:error', (payload: { Key: string; Kind: string }) => cb(payload ?? { Key: '', Kind: '' }));
}

/** 截图浮层的元数据：快照尺寸与资源地址（PNG 本身经 URL 取，避免大 base64 过 IPC）。 */
export interface ScreenshotOverlayView {
  Seq: number;
  Width: number;
  Height: number;
  URL: string;
}

/** CaptureStage（原生独立窗口）挂载后主动拉取的当前态：补发在监听注册前可能已派发
 *  而丢失的打开型事件。state=overlay 且 overlaySeq>0 时按截图浮层处理；gifPreview
 *  非空时按 GIF 预览处理。 */
export interface CaptureSnapshot {
  state: string;
  overlaySeq: number;
  overlayWidth: number;
  overlayHeight: number;
  gifPreview: CaptureResult | null;
}

// getCaptureSnapshot 拉取当前待确认/待预览状态；无绑定时返回 null。
export async function getCaptureSnapshot(): Promise<CaptureSnapshot | null> {
  const a = app();
  if (!a || typeof a.GetCaptureSnapshot !== 'function') return null;
  return a.GetCaptureSnapshot();
}

// getScreenshotOverlay 拉取浮层元数据；seq 过期（被新截图覆盖/已取消）时后端返回
// err.capture.edit_expired。
export async function getScreenshotOverlay(seq: number): Promise<ScreenshotOverlayView> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.GetScreenshotOverlay(seq);
}

// commitScreenshotOverlay 提交浮层合成结果：后端落盘 + 写剪贴板 + 推 capture:done。
// deliver 决定结果去向（attach|copy|save）。
export async function commitScreenshotOverlay(seq: number, pngBase64: string, deliver: string): Promise<CaptureResult> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.CommitScreenshotOverlay(seq, pngBase64, deliver);
}

// resizeCaptureEditorWindow 按逻辑像素调整编辑浮窗大小（grip 拖拽时调用）。
export async function resizeCaptureEditorWindow(width: number, height: number): Promise<void> {
  const a = app();
  if (!a || typeof a.ResizeCaptureEditorWindow !== 'function') return;
  await a.ResizeCaptureEditorWindow(width, height);
}

// captureEditorReady 通知后端截图/录制浮窗可以显示了：后端在进入浮窗时只定位、
// 保持隐藏，等前端把编辑器/预览挂载并画出来后才显示，消除「主窗闪一下变小」。
// 等一帧让 WebView 上屏（隐藏窗口的 rAF 可能被节流，最多等 50ms 即继续）；
// 无绑定时静默返回。
export async function captureEditorReady(): Promise<void> {
  const a = app();
  if (!a || typeof a.CaptureEditorReady !== 'function') return;
  await new Promise<void>((resolve) => {
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      resolve();
    };
    if (typeof requestAnimationFrame === 'function') {
      // rAF 回调只代表下一帧开始，再等一个宏任务确保提交的 DOM 已渲染。
      requestAnimationFrame(() => setTimeout(finish, 0));
    }
    setTimeout(finish, 50);
  });
  await a.CaptureEditorReady();
}

// cancelScreenshotOverlay 放弃本次截图（不产生文件、不动剪贴板）；无绑定时静默返回。
export async function cancelScreenshotOverlay(seq: number): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CancelScreenshotOverlay(seq);
}

// onCaptureOverlay 订阅「截屏快照已就绪，等待圈选/标注」事件；payload 只有 seq 与
// 尺寸，图片经 URL 资源地址取（见 ScreenshotOverlayView）。
export function onCaptureOverlay(cb: (p: { Seq: number; Width: number; Height: number }) => void): () => void {
  return EventsOn('capture:overlay', (p: { Seq: number; Width: number; Height: number }) => cb(p));
}

// getGifPreview 拉取待选 GIF 的字节（base64+mime）供 <img> 播放动画；无绑定时返回 null。
export async function getGifPreview(): Promise<FileBytes | null> {
  const a = app();
  if (!a) return null;
  return a.GetGifPreview();
}

// commitGifPreview 提交 GIF 预览去向：写剪贴板 + 推 capture:done（带 Deliver）。
export async function commitGifPreview(deliver: string): Promise<CaptureResult> {
  const a = app();
  if (!a) throw new Error(ERR_NO_BINDING);
  return a.CommitGifPreview(deliver);
}

// closeGifPreview 放弃本次 GIF 预览（文件已落盘，不发 done/toast）；无绑定时静默返回。
export async function closeGifPreview(): Promise<void> {
  const a = app();
  if (!a) return;
  await a.CloseGifPreview();
}

// onCaptureGifPreview 订阅「GIF 已落盘，等待选择去向」事件。
export function onCaptureGifPreview(cb: (res: CaptureResult) => void): () => void {
  return EventsOn('capture:gifpreview', (res: CaptureResult) => cb(res));
}
