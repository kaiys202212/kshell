// App 主框架测试：挂载时调 ListTerminals 重建终端镜像、
// 标题栏「首页/设置/工作区页签」切换与关闭（关闭工作区页签连带结束其内嵌终端）、
// 终端事件总线（terminal:exit 更新镜像并提示）、
// 全局快捷键 Ctrl+K 打开快速切换器 / Ctrl+F 派发聚焦搜索事件。
// api 层整体打桩（vi.mock），与 SessionList.test 同一套模式。
import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import App from './App';
import { playNotifySound } from './lib/notifySound';
import { SETTINGS_TAB_ID, useAppStore } from './state/store';
import { tt } from './test/i18n';
import type { ChatInfo, ChatPermissionRequest, TerminalInfo, Workspace } from './lib/api';

const mocks = vi.hoisted(() => ({
  getWorkspaces: vi.fn(),
  getSessions: vi.fn(),
  getRemoteSessions: vi.fn().mockResolvedValue([]),
  scanRemoteSessions: vi.fn().mockResolvedValue([]),
  isSSHWorkspaceRef: (p: string) => typeof p === 'string' && p.startsWith('ssh://'),
  getSessionPreview: vi.fn(),
  scanSessions: vi.fn(),
  onScanDone: vi.fn(),
  // Home 拉取 AgentHub 启用状态（App 渲染 Home），默认启用
  getAgentHubSettings: vi.fn().mockResolvedValue({ enabled: true, heartbeat_minutes: 5, direct_patterns: null, default_tool: '', default_model: '', route_mode: '' }),
  saveHubDefaultCreate: vi.fn().mockResolvedValue(undefined),
  onToolsUpdated: vi.fn(),
  onHubBusy: vi.fn(() => () => {}),
  onHubProgress: vi.fn(() => () => {}),
  onWindowClosed: vi.fn(),
  listFiles: vi.fn(),
  previewFile: vi.fn(),
  listConnections: vi.fn(),
  openSSH: vi.fn(),
  execRemote: vi.fn(),
  getTools: vi.fn(),
  needsAgentSetup: vi.fn(),
  dismissAgentSetup: vi.fn(),
  getToolInstallRecipe: vi.fn(),
  installBuiltinTool: vi.fn(),
  uninstallBuiltinTool: vi.fn(),
  getToolInstallJob: vi.fn(),
  onToolInstallLog: vi.fn(() => () => {}),
  onToolInstallDone: vi.fn(() => () => {}),
  loadProvidersYAML: vi.fn(),
  saveProvidersYAML: vi.fn(),
  restartApp: vi.fn(),
  getAppVersion: vi.fn().mockResolvedValue('dev'),
  getLastSeenVersion: vi.fn().mockResolvedValue(''),
  markVersionSeen: vi.fn().mockResolvedValue(undefined),
  getChangelogDoc: vi.fn(),
  checkForUpdate: vi.fn(),
  applyUpdate: vi.fn(),
  openSessionTerminal: vi.fn(),
  openWorkspaceTerminal: vi.fn(),
  writeTerminal: vi.fn(),
  resizeTerminal: vi.fn(),
  closeTerminal: vi.fn(),
  listTerminals: vi.fn(),
  newSessionWithTool: vi.fn(),
  onTerminalData: vi.fn(),
  onTerminalExit: vi.fn(),
  onTerminalMeta: vi.fn((_cb: (info: TerminalInfo) => void) => () => {}),
  onNotifyAgent: vi.fn((_cb: (p: Record<string, string>) => void) => () => {}),
  onNotifyFocus: vi.fn((_cb: (termKey: string) => void) => () => {}),
  listHubMessages: vi.fn().mockResolvedValue([]),
  listHubArchive: vi.fn().mockResolvedValue([]),
  loadHubArchive: vi.fn().mockResolvedValue([]),
  clearHubMessages: vi.fn().mockResolvedValue(undefined),
  // 首页左列 RequirementList 依赖的 api（App 渲染 Home）
  listRequirements: vi.fn().mockResolvedValue([]),
  addRequirement: vi.fn(),
  updateRequirement: vi.fn(),
  deleteRequirement: vi.fn(),
  markRequirementDispatched: vi.fn(),
  onRequirementsChanged: vi.fn(() => () => {}),
  onHubChanged: vi.fn(() => () => {}),
  onAgentHubChanged: vi.fn(() => () => {}),
  onChatMeta: vi.fn(() => () => {}),
  onArchiveSuggest: vi.fn(() => () => {}),
  onArchiveChanged: vi.fn(() => () => {}),
  archivedIDs: vi.fn().mockResolvedValue([]),
  confirmArchive: vi.fn().mockResolvedValue(undefined),
  archiveSession: vi.fn().mockResolvedValue(undefined),
  restoreSession: vi.fn().mockResolvedValue(undefined),
  createProject: vi.fn(),
  hideProject: vi.fn(),
  restoreProject: vi.fn(),
  getDeletedProjects: vi.fn(),
  onProjectsChanged: vi.fn(),
  getAppearance: vi.fn(),
  onAppearanceChanged: vi.fn(),
  onUpdateAvailable: vi.fn((_cb: unknown) => () => {}),
  getCloseBehavior: vi.fn(),
  setCloseBehavior: vi.fn(),
  // Settings 页自启动查询：默认不支持（区块隐藏），不影响 App 层用例
  getAutostartInfo: vi.fn().mockResolvedValue({ Supported: false, Enabled: false }),
  setAutostart: vi.fn(),
  getModelConfig: vi.fn(),
  setModelConfig: vi.fn(),
  // Settings 工具分区的平台模型同步开关：App 层用例不关心，兜底空列表
  getModelSyncOffTools: vi.fn().mockResolvedValue([]),
  setToolModelSync: vi.fn().mockResolvedValue(undefined),
  listModelPresets: vi.fn(),
  getSessionMode: vi.fn(),
  setSessionMode: vi.fn(),
  getPermissionMode: vi.fn(),
  setPermissionMode: vi.fn(),
  openSession: vi.fn(),
  openSessionACP: vi.fn(),
  openWorkspace: vi.fn(),
  openWorkspaceACP: vi.fn(),
  closeChat: vi.fn(),
  listChats: vi.fn(),
  chatHistory: vi.fn(),
  onChatUpdate: vi.fn(),
  onChatPermission: vi.fn(),
  onChatExit: vi.fn(),
  onChatStatus: vi.fn((_cb: (p: { id: string; status: string; seq: number }) => void) => () => {}),
  onChatCommands: vi.fn(),
  onChatConfig: vi.fn(),
  onChatElicitation: vi.fn(),
  onChatModels: vi.fn(),
  onChatQueue: vi.fn(() => () => {}),
  listChatModels: vi.fn().mockResolvedValue(null),
  listChatCommands: vi.fn().mockResolvedValue([]),
  refreshFiles: vi.fn().mockResolvedValue(undefined),
  startFileWatch: vi.fn().mockResolvedValue(undefined),
  stopFileWatch: vi.fn(),
  onFilesChanged: vi.fn(() => () => {}),
  onGitChanged: vi.fn(() => () => {}),
  revealInExplorer: vi.fn().mockResolvedValue(undefined),
  openExternalURL: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('./lib/api', () => ({
  ...mocks,
  // 抓取入口：这些用例不覆盖截图/录制，统一给「不支持」空实现。
  getCaptureSettings: async () => ({ Supported: false, State: 'idle' }),
  onCaptureStatus: () => () => {},
  onCaptureError: () => () => {},
  onCaptureDone: () => () => {},
  onCaptureOverlay: () => () => {},
  onCaptureGifPreview: () => () => {},
  getCaptureSnapshot: async () => null,
  getScreenshotOverlay: async () => ({ Seq: 0, Width: 0, Height: 0, URL: '' }),
  commitScreenshotOverlay: async () => ({}),
  cancelScreenshotOverlay: async () => {},
  resizeCaptureEditorWindow: async () => {},
  getGifPreview: async () => null,
  commitGifPreview: async () => ({}),
  closeGifPreview: async () => {},
  captureScreenshot: async () => ({}),
  captureScreenshotRegion: async () => {},
  cancelCaptureSelection: async () => {},
  readCaptureData: async () => null,
  revealCapture: async () => {},
  sendChatPromptBlocks: async () => {},
  captureGifRegion: async () => {},
  cancelGifRegion: async () => {},
  stopGifRecording: async () => {},
  setCaptureSettings: async () => {},
  openCapturesDir: async () => {},
}));

// 提示音整体打桩：jsdom 无 AudioContext，本文件只关心「何时以哪个音色触发」
vi.mock('./lib/notifySound', () => ({ playNotifySound: vi.fn() }));

// wailsjs runtime：jsdom 下无 window.runtime，OnFileDrop 会直接抛 TypeError，必须打桩
const runtimeMocks = vi.hoisted(() => ({
  OnFileDrop: vi.fn(),
  OnFileDropOff: vi.fn(),
}));
vi.mock('../wailsjs/runtime/runtime', () => runtimeMocks);

// xterm 在 jsdom 下跑不了（无 matchMedia/布局）：这里只验证「页签常挂载 + 激活态」，
// 终端本体的行为由 TerminalView.test 覆盖
vi.mock('./components/TerminalView', () => ({
  default: ({ term, active }: { term: TerminalInfo; active: boolean }) => (
    <div data-testid={`terminal-${term.ID}`} data-active={String(active)} />
  ),
}));
vi.mock('./components/PdfPreview', () => ({
  default: () => null,
}));

// 页签内容常挂载（非激活只是 hidden），断言可见性要看包裹层的 class。
// 用属性值精确比较而不是 CSS 选择器：工作区 id 是 Windows 路径，反斜杠在
// 属性选择器里会被当成转义序列。
function pane(name: string): HTMLElement {
  const el = Array.from(document.querySelectorAll('[data-pane]')).find(
    (node) => node.getAttribute('data-pane') === name,
  );
  if (!el) throw new Error(`pane not found: ${name}`);
  return el as HTMLElement;
}

const term: TerminalInfo = {
  ID: 't1',
  Kind: 'session',
  SessionID: 's1',
  Workspace: 'D:\\proj-a',
  Title: '修登录页',
  ToolID: 'claude',
  Status: 'running',
  ExitCode: 0,
  Cols: 80,
  Rows: 24,
};

const chat: ChatInfo = {
  ID: 'c1',
  Kind: 'new',
  SessionID: 's1',
  Workspace: 'D:\\proj-a',
  Title: '新会话',
  ToolID: 'claude',
  Status: 'ready',
  ExitCode: 0,
  Error: '',
};

const permission: ChatPermissionRequest = {
  RequestID: 'r1',
  SessionID: 's1',
  ToolCall: { ToolCallID: 'tc1' },
  Options: [],
};

afterEach(cleanup);

beforeEach(() => {
  vi.clearAllMocks();
  mocks.getWorkspaces.mockResolvedValue([]);
  mocks.getSessions.mockResolvedValue([]);
  mocks.getSessionPreview.mockResolvedValue({ Markdown: '' });
  mocks.scanSessions.mockResolvedValue(undefined);
  mocks.onScanDone.mockImplementation(() => () => {});
  mocks.onToolsUpdated.mockImplementation(() => () => {});
  mocks.onWindowClosed.mockImplementation(() => () => {});
  mocks.onTerminalData.mockImplementation(() => () => {});
  mocks.onTerminalExit.mockImplementation(() => () => {});
  mocks.onTerminalMeta.mockImplementation(() => () => {});
  mocks.onChatMeta.mockImplementation(() => () => {});
  mocks.onChatModels.mockImplementation(() => () => {});
  mocks.onChatConfig.mockImplementation(() => () => {});
  mocks.onChatElicitation.mockImplementation(() => () => {});
  mocks.onArchiveSuggest.mockImplementation(() => () => {});
  mocks.onArchiveChanged.mockImplementation(() => () => {});
  mocks.archivedIDs.mockResolvedValue([]);
  mocks.getTools.mockResolvedValue([]);
  mocks.needsAgentSetup.mockResolvedValue(false);
  mocks.dismissAgentSetup.mockResolvedValue(undefined);
  mocks.getToolInstallRecipe.mockRejectedValue(new Error('install not supported'));
  mocks.getToolInstallJob.mockResolvedValue({
    ToolID: '',
    Action: '',
    Running: false,
    Log: '',
    Error: '',
  });
  mocks.onToolInstallLog.mockImplementation(() => () => {});
  mocks.onToolInstallDone.mockImplementation(() => () => {});
  mocks.loadProvidersYAML.mockResolvedValue('');
  mocks.listFiles.mockResolvedValue([]);
  mocks.listConnections.mockResolvedValue([]);
  mocks.listTerminals.mockResolvedValue([]);
  mocks.closeTerminal.mockResolvedValue(undefined);
  mocks.getDeletedProjects.mockResolvedValue([]);
  mocks.createProject.mockResolvedValue('');
  mocks.hideProject.mockResolvedValue(undefined);
  mocks.restoreProject.mockResolvedValue(undefined);
  mocks.onProjectsChanged.mockImplementation(() => () => {});
  mocks.getAppearance.mockResolvedValue({ mode: 'system', resolved: 'dark', fontSize: 13 });
  mocks.onAppearanceChanged.mockReturnValue(() => {});
  mocks.onUpdateAvailable.mockReturnValue(() => {});
  mocks.getCloseBehavior.mockResolvedValue('tray');
  mocks.setCloseBehavior.mockResolvedValue(undefined);
  mocks.getLastSeenVersion.mockResolvedValue('');
  mocks.markVersionSeen.mockResolvedValue(undefined);
  mocks.getChangelogDoc.mockResolvedValue('# Changelog');
  mocks.getModelConfig.mockResolvedValue({
    Enabled: false,
    Platforms: [],
    ActivePlatformID: '',
    ActiveModel: '',
  });
  mocks.setModelConfig.mockResolvedValue(undefined);
  mocks.listModelPresets.mockResolvedValue([]);
  mocks.getSessionMode.mockResolvedValue('tui');
  mocks.setSessionMode.mockResolvedValue(undefined);
  mocks.getPermissionMode.mockResolvedValue('default');
  mocks.setPermissionMode.mockResolvedValue(undefined);
  mocks.closeChat.mockResolvedValue(undefined);
  mocks.listChats.mockResolvedValue([]);
  mocks.chatHistory.mockResolvedValue([]);
  mocks.onChatUpdate.mockImplementation(() => () => {});
  mocks.onChatPermission.mockImplementation(() => () => {});
  mocks.onChatExit.mockImplementation(() => () => {});
  mocks.onChatCommands.mockImplementation(() => () => {});
  useAppStore.setState({
    openTabs: [],
    activeTabId: null,
    toasts: [],
    windowStatus: {},
    scanState: 'idle',
    terminals: [],
    chats: [],
    archivedIDs: [],
    archivePrompt: null,
    agentNotices: [],
    hubMessages: [],
    chatItems: {},
    chatSeq: {},
    chatPermissions: {},
    chatModels: {},
    chatCommands: {},
    chatConfigs: {},
    chatElicitations: {},
    layout: { session: 288, files: 300, center: 480 },
  });
});

describe('App', () => {
  it('NeedsAgentSetup 为 true 时弹出首次工具向导', async () => {
    mocks.needsAgentSetup.mockResolvedValue(true);
    mocks.getTools.mockResolvedValue([
      {
        ID: 'gemini',
        Name: 'Gemini CLI',
        BinPath: '',
        Version: '',
        Installed: false,
        Source: '',
      },
    ]);
    mocks.getToolInstallRecipe.mockResolvedValue({
      ToolID: 'gemini',
      Name: 'Gemini CLI',
      InstallCmd: 'npm i -g @google/gemini-cli',
      UninstallCmd: '',
      PurgeDirs: [],
      CanPurge: false,
    });
    render(<App />);
    expect(await screen.findByRole('dialog')).toHaveTextContent(tt('ui.agent_setup.title'));
  });

  it('terminal:meta 立刻更新页签标题', async () => {
    let meta: (info: TerminalInfo) => void = () => {};
    mocks.onTerminalMeta.mockImplementation((cb: (info: TerminalInfo) => void) => {
      meta = cb;
      return () => {};
    });
    mocks.listTerminals.mockResolvedValue([{ ...term, Kind: 'new', SessionID: '', Title: '占位' }]);
    render(<App />);
    await waitFor(() => {
      expect(useAppStore.getState().terminals[0]?.Title).toBe('占位');
    });
    act(() => {
      meta({ ...term, Kind: 'new', SessionID: '', Title: '修复登录空指针', Prompted: true });
    });
    expect(useAppStore.getState().terminals[0]?.Title).toBe('修复登录空指针');
    expect(useAppStore.getState().terminals[0]?.Prompted).toBe(true);
  });

  it('挂载时调 ListTerminals 重建终端镜像（前端重载后 Go 侧终端仍在跑）', async () => {
    mocks.listTerminals.mockResolvedValue([term]);
    render(<App />);

    await waitFor(() => {
      expect(useAppStore.getState().terminals).toEqual([term]);
    });
    expect(mocks.listTerminals).toHaveBeenCalledTimes(1);
  });

  // ⚙ 默认设置单一事实源：localStorage defaultCreate 缓存退役，启动时迁移+清键。
  const DEFAULT_CREATE_KEY = 'kshell.agenthub.defaultCreate';

  it('启动同步：后端有值时清除本地残留键，不写穿', async () => {
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: true, heartbeat_minutes: 5, direct_patterns: null,
      default_tool: 'codebuddy', default_model: 'm1', route_mode: 'auto',
    });
    localStorage.setItem(DEFAULT_CREATE_KEY, JSON.stringify({ toolId: 'claude', modelId: 'm-local' }));
    render(<App />);
    await waitFor(() => expect(localStorage.getItem(DEFAULT_CREATE_KEY)).toBeNull());
    expect(mocks.saveHubDefaultCreate).not.toHaveBeenCalled();
  });

  it('启动同步：后端空且本地有旧值时迁移写穿并清键', async () => {
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: true, heartbeat_minutes: 5, direct_patterns: null,
      default_tool: '', default_model: '', route_mode: 'auto',
    });
    localStorage.setItem(DEFAULT_CREATE_KEY, JSON.stringify({ toolId: 'claude', modelId: 'm-local' }));
    render(<App />);
    await waitFor(() => expect(mocks.saveHubDefaultCreate).toHaveBeenCalledWith('claude', 'm-local'));
    await waitFor(() => expect(localStorage.getItem(DEFAULT_CREATE_KEY)).toBeNull());
  });

  it('启动同步：迁移写穿失败时本地键保留待下次重试', async () => {
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: true, heartbeat_minutes: 5, direct_patterns: null,
      default_tool: '', default_model: '', route_mode: 'auto',
    });
    mocks.saveHubDefaultCreate.mockRejectedValueOnce(new Error('boom'));
    localStorage.setItem(DEFAULT_CREATE_KEY, JSON.stringify({ toolId: 'claude', modelId: 'm-local' }));
    render(<App />);
    await waitFor(() => expect(mocks.saveHubDefaultCreate).toHaveBeenCalled());
    // 让 reject 的 .then(clear) 不执行、.catch 吞掉：键应保留
    await act(async () => {});
    expect(localStorage.getItem(DEFAULT_CREATE_KEY)).not.toBeNull();
  });

  it('启动同步：后端空且本地无残留时无写穿', async () => {
    // 前序用例（迁移失败保留键）可能残留：显式清场
    localStorage.clear();
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: true, heartbeat_minutes: 5, direct_patterns: null,
      default_tool: '', default_model: '', route_mode: 'auto',
    });
    render(<App />);
    await waitFor(() => expect(mocks.getAgentHubSettings).toHaveBeenCalled());
    expect(mocks.saveHubDefaultCreate).not.toHaveBeenCalled();
    expect(localStorage.getItem(DEFAULT_CREATE_KEY)).toBeNull();
  });

  it('标题栏有固定的「设置」页签，点击切换到设置页，再点「首页」切回', async () => {
    render(<App />);

    // 初始：首页可见、设置页已挂载但隐藏
    expect(pane('home').className).not.toContain('hidden');
    expect(pane('settings').className).toContain('hidden');

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.settings') }));
    await waitFor(() => {
      expect(useAppStore.getState().activeTabId).toBe(SETTINGS_TAB_ID);
    });
    expect(pane('settings').className).not.toContain('hidden');
    expect(pane('home').className).toContain('hidden');
    // 设置页左导航分区（通用为默认选中）
    expect(
      pane('settings').querySelector(`[aria-label="${tt('ui.settings.nav.aria')}"]`),
    ).toBeTruthy();
    expect(screen.getByRole('button', { name: tt('ui.settings.nav.general') })).toHaveAttribute(
      'aria-current',
      'page',
    );

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.home') }));
    expect(useAppStore.getState().activeTabId).toBeNull();
    expect(pane('home').className).not.toContain('hidden');
  });

  it('工作区页签常挂载：切到首页后会话列表仍在 DOM（hidden 而非卸载）', async () => {
    useAppStore.setState({ openTabs: [{ id: 'D:\\proj-a', name: 'proj-a' }], activeTabId: 'D:\\proj-a' });
    render(<App />);
    // 工作区页签内的文件面板可见（空工作区仍有虚拟根，不再用整页空态文案）
    expect(await screen.findByRole('tree', { name: tt('ui.files.tree_aria') })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.home') }));
    expect(pane('home').className).not.toContain('hidden');
    // 工作区页签内容没有卸载（只是 hidden），文件面板仍在 DOM 里
    expect(pane('D:\\proj-a').className).toContain('hidden');
    expect(screen.getByRole('tree', { name: tt('ui.files.tree_aria') })).toBeInTheDocument();
  });

  it('终端退出事件：更新镜像状态并给出提示', async () => {
    let exitCb: ((p: { id: string; exitCode: number }) => void) | undefined;
    mocks.onTerminalExit.mockImplementation((cb: (p: { id: string; exitCode: number }) => void) => {
      exitCb = cb;
      return () => {};
    });
    mocks.listTerminals.mockResolvedValue([term]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().terminals).toHaveLength(1));

    act(() => {
      exitCb?.({ id: 't1', exitCode: 3 });
    });

    expect(useAppStore.getState().terminals[0].Status).toBe('exited');
    expect(useAppStore.getState().terminals[0].ExitCode).toBe(3);
    expect(
      useAppStore
        .getState()
        .toasts.some((t) => t.title.includes(tt('ui.notify.terminal_exited_code').replace('{{0}}', '3'))),
    ).toBe(true);
  });

  it('终端 data 事件 bump terminalBusy；exit 清除', async () => {
    let dataCb: ((p: { id: string; data: string }) => void) | undefined;
    let exitCb: ((p: { id: string; exitCode: number }) => void) | undefined;
    mocks.onTerminalData.mockImplementation((cb: (p: { id: string; data: string }) => void) => {
      dataCb = cb;
      return () => {};
    });
    mocks.onTerminalExit.mockImplementation((cb: (p: { id: string; exitCode: number }) => void) => {
      exitCb = cb;
      return () => {};
    });
    useAppStore.setState({ terminalBusy: {} });
    render(<App />);

    act(() => {
      dataCb?.({ id: 't1', data: 'QQ==' });
    });
    expect(useAppStore.getState().terminalBusy.t1).toBe(true);

    act(() => {
      exitCb?.({ id: 't1', exitCode: 0 });
    });
    expect(useAppStore.getState().terminalBusy.t1).toBeUndefined();
  });

  it('关闭工作区页签会连带关闭该工作区的内嵌终端（进程不留后台）', async () => {
    // 挂载时会用 ListTerminals 重建镜像：这里让它返回同一份，避免把预置状态冲掉
    mocks.listTerminals.mockResolvedValue([term]);
    useAppStore.setState({
      openTabs: [{ id: 'D:\\proj-a', name: 'proj-a' }],
      activeTabId: 'D:\\proj-a',
      terminals: [term],
    });
    render(<App />);

    fireEvent.click(
      screen.getByRole('button', { name: tt('ui.titlebar.close_tab').replace('{{name}}', 'proj-a') }),
    );

    expect(useAppStore.getState().openTabs).toHaveLength(0);
    expect(useAppStore.getState().terminals).toHaveLength(0);
    await waitFor(() => expect(mocks.closeTerminal).toHaveBeenCalledWith('t1'));
  });

  it('Ctrl+K 打开快速切换器（大小写 K 均可触发）', () => {
    // 本文件 store 无工作区/页签数据：面板打开后应显示引导空态
    render(<App />);

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.getByLabelText(tt('ui.switcher.search_aria'))).toBeInTheDocument();
    expect(screen.getByText(tt('ui.switcher.empty_all'))).toBeInTheDocument();
  });

  it('Ctrl+F 仅在工作区页签内派发 kshell:focus-search（首页/设置页不派发）', () => {
    const spy = vi.fn();
    window.addEventListener('kshell:focus-search', spy);

    render(<App />);
    fireEvent.keyDown(window, { key: 'f', ctrlKey: true }); // 首页
    fireEvent.keyDown(window, { key: 'f', ctrlKey: true }); // 设置页
    expect(spy).not.toHaveBeenCalled();

    // 激活工作区页签后再按：派发一次
    act(() => {
      useAppStore.setState({ activeTabId: 'D:\\proj-a' });
    });
    fireEvent.keyDown(window, { key: 'f', ctrlKey: true });
    expect(spy).toHaveBeenCalledTimes(1);

    window.removeEventListener('kshell:focus-search', spy);
  });

  it('工作区页签中键（button=1）关闭，左键不关闭', () => {
    useAppStore.setState({ openTabs: [{ id: 'D:\\proj-a', name: 'proj-a' }], activeTabId: null });
    render(<App />);

    // RTL 无 auxClick 快捷方法，直接派生 MouseEvent（须冒泡到 React 根监听）
    const auxClick = (el: Element, button: number) =>
      fireEvent(el, new MouseEvent('auxclick', { button, bubbles: true }));

    // 页签容器 div（含关闭钮的父级）
    const tab = screen.getByText('proj-a').closest('div.group')!;
    auxClick(tab, 1);
    expect(useAppStore.getState().openTabs).toHaveLength(0);

    // 左键 auxclick 不触发关闭（act 包裹保证同步重渲染后再查询）
    act(() => {
      useAppStore.setState({ openTabs: [{ id: 'D:\\proj-a', name: 'proj-a' }] });
    });
    const tab2 = screen.getByText('proj-a').closest('div.group')!;
    auxClick(tab2, 0);
    expect(useAppStore.getState().openTabs).toHaveLength(1);
  });

  it('projects:changed：同步最新工作区列表并关闭已消失项目的页签', async () => {
    // App 与 Home 各订阅一份（Home 负责重拉列表，App 负责关页签）：全部触发
    const cbs: Array<(p: { workspaces: Workspace[] }) => void> = [];
    mocks.onProjectsChanged.mockImplementation((fn: (p: { workspaces: Workspace[] }) => void) => {
      cbs.push(fn);
      return () => {};
    });

    const wsB: Workspace = {
      Path: 'D:\\proj-b',
      Name: 'proj-b',
      LastUsed: '',
      SessionCount: 0,
      ToolCounts: {},
      Source: 'sessions',
    };
    mocks.getWorkspaces.mockResolvedValue([wsB]);
    useAppStore.setState({
      openTabs: [
        { id: 'D:\\proj-a', name: 'proj-a' },
        { id: 'D:\\proj-b', name: 'proj-b' },
      ],
      activeTabId: 'D:\\proj-a',
    });
    render(<App />);
    await waitFor(() => expect(cbs.length).toBeGreaterThan(0));

    act(() => {
      for (const fn of cbs) fn({ workspaces: [wsB] });
    });

    // proj-a 已不在列表：页签被关闭；store 同步为最新列表
    expect(useAppStore.getState().openTabs.map((t) => t.id)).toEqual(['D:\\proj-b']);
    expect(useAppStore.getState().workspaces).toEqual([wsB]);
  });

  it('外部文件拖入：挂载注册 OnFileDrop 回调（不带 Wails 遮罩），卸载时 OnFileDropOff 注销', () => {
    const { unmount } = render(<App />);

    expect(runtimeMocks.OnFileDrop).toHaveBeenCalledTimes(1);
    const [cb, useDropTarget] = runtimeMocks.OnFileDrop.mock.calls[0];
    expect(typeof cb).toBe('function');
    expect(useDropTarget).toBe(false);

    unmount();
    expect(runtimeMocks.OnFileDropOff).toHaveBeenCalledTimes(1);
  });

  it('chat:update 事件写入时间线（历史已落位后直接 apply）', async () => {
    let updateCb: ((p: { id: string; update: { Seq: number; Type: string; MessageID?: string; Text?: string } }) => void) | undefined;
    mocks.onChatUpdate.mockImplementation((cb: typeof updateCb) => {
      updateCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);

    // chatHistory 默认返回 []：落位后 chatSeq.c1 === 0，说明已 seeded
    await waitFor(() => expect(useAppStore.getState().chatSeq.c1).toBe(0));

    act(() => {
      updateCb?.({ id: 'c1', update: { Seq: 1, Type: 'assistant', MessageID: 'm1', Text: 'hi' } });
    });
    expect(useAppStore.getState().chatItems.c1?.some((it) => it.text === 'hi')).toBe(true);
  });

  it('chat:status 事件把后端权威状态写回镜像（丢失 turn_done 也能回落）', async () => {
    let statusCb: ((p: { id: string; status: string; seq: number }) => void) | undefined;
    mocks.onChatStatus.mockImplementation((cb: typeof statusCb) => {
      statusCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([{ ...chat, Status: 'running' }]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats[0]?.Status).toBe('running'));

    act(() => {
      statusCb?.({ id: 'c1', status: 'ready', seq: 1 });
    });
    expect(useAppStore.getState().chats[0]?.Status).toBe('ready');
  });

  // 种子落位（setChatItems 的 reduce / store 动作）一旦抛异常，挂载回放循环
  // 若不收口 pending 窗口，该聊天的实时更新会被永久缓冲——时间线冻结而后台
  // agent 照跑（ACP 长任务「界面不再输出」的成因之一）。
  it('挂载种子落位异常后窗口必须关闭：实时更新不被永久缓冲', async () => {
    let updateCb: ((p: { id: string; update: { Seq: number; Type: string; MessageID?: string; Text?: string } }) => void) | undefined;
    mocks.onChatUpdate.mockImplementation((cb: typeof updateCb) => {
      updateCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    // 历史含 null 载荷：applyChatUpdate 访问 u.Type 时抛 TypeError，模拟落位失败
    mocks.chatHistory.mockResolvedValue([null as unknown as { Seq: number; Type: string }]);
    render(<App />);
    await waitFor(() => expect(mocks.chatHistory).toHaveBeenCalledWith('c1'));
    // 让落位失败的拒绝链路（catch/finally）跑完
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    act(() => {
      updateCb?.({ id: 'c1', update: { Seq: 1, Type: 'assistant', MessageID: 'm1', Text: 'live' } });
    });
    expect(useAppStore.getState().chatItems.c1?.some((it) => it.text === 'live')).toBe(true);
  });

  it('chat:commands 事件写入 store', async () => {
    let cmdCb: ((p: { id: string; commands: { Name: string; Description?: string }[] }) => void) | undefined;
    mocks.onChatCommands.mockImplementation((cb: typeof cmdCb) => {
      cmdCb = cb;
      return () => {};
    });
    render(<App />);
    act(() => {
      cmdCb?.({ id: 'c1', commands: [{ Name: 'plan', Description: 'P' }] });
    });
    expect(useAppStore.getState().chatCommands.c1?.[0]?.Name).toBe('plan');
    expect(useAppStore.getState().chatCommands.c1?.[0]?.Description).toBe('P');
  });

  it('chat:models 事件写入 store', async () => {
    let mdlCb: ((p: { id: string; models: unknown }) => void) | undefined;
    mocks.onChatModels.mockImplementation((cb: typeof mdlCb) => {
      mdlCb = cb;
      return () => {};
    });
    render(<App />);
    const view = { Current: 'm1', Models: [{ ID: 'm1', Name: 'One' }] };
    act(() => {
      mdlCb?.({ id: 'c1', models: view });
    });
    expect(useAppStore.getState().chatModels.c1).toEqual(view);
  });

  it('chat:config 事件写入 store', async () => {
    let cfgCb: ((p: { id: string; options: { Options: unknown[] } }) => void) | undefined;
    mocks.onChatConfig.mockImplementation((cb: typeof cfgCb) => {
      cfgCb = cb;
      return () => {};
    });
    // 迟到事件防护要求聊天已在镜像：先让 listChats 落位 c1
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    const options = {
      Options: [{ ID: 'model', Name: 'Model', Type: 'select', Current: 'm1', Options: [] }],
    };
    act(() => {
      cfgCb?.({ id: 'c1', options });
    });
    expect(useAppStore.getState().chatConfigs.c1).toEqual(options);
  });

  it('chat:elicitation 事件写入 store', async () => {
    let eliCb: ((p: { id: string; request: { RequestID: string; SessionID: string; Message: string; Fields: unknown[] } }) => void) | undefined;
    mocks.onChatElicitation.mockImplementation((cb: typeof eliCb) => {
      eliCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    const request = { RequestID: 'r1', SessionID: 's1', Message: 'Q', Fields: [] };
    act(() => {
      eliCb?.({ id: 'c1', request });
    });
    expect(useAppStore.getState().chatElicitations.c1?.RequestID).toBe('r1');
  });

  it('chat:update turn_done 清除未应答的 elicitation', async () => {
    let updateCb: ((p: { id: string; update: { Seq: number; Type: string } }) => void) | undefined;
    mocks.onChatUpdate.mockImplementation((cb: typeof updateCb) => {
      updateCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    act(() => {
      useAppStore.getState().setChatElicitation('c1', {
        RequestID: 'r1', SessionID: 's1', Message: 'Q', Fields: [],
      });
    });
    expect(useAppStore.getState().chatElicitations.c1?.RequestID).toBe('r1');

    act(() => {
      updateCb?.({ id: 'c1', update: { Seq: 1, Type: 'turn_done' } });
    });
    expect(useAppStore.getState().chatElicitations.c1).toBeUndefined();
  });

  it('chat:models 事件按会话 ToolID 回写工具模型缓存', async () => {
    localStorage.clear();
    let mdlCb: ((p: { id: string; models: unknown }) => void) | undefined;
    mocks.onChatModels.mockImplementation((cb: typeof mdlCb) => {
      mdlCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([{ ...chat, ToolID: 'cursor' }]);
    render(<App />);
    await act(async () => {});
    act(() => {
      mdlCb?.({ id: 'c1', models: { Current: 'default[]', Models: [{ ID: 'default[]', Name: 'Auto' }] } });
    });
    expect(JSON.parse(localStorage.getItem('kshell.agenthub.models.cursor') ?? '[]')).toEqual([
      { id: 'default[]', name: 'Auto' },
    ]);
    // 未注册会话的推送不抛错也不写缓存
    expect(() => {
      act(() => {
        mdlCb?.({ id: 'ghost', models: { Current: '', Models: [{ ID: 'g', Name: 'G' }] } });
      });
    }).not.toThrow();
    expect(localStorage.getItem('kshell.agenthub.models.ghost')).toBeNull();
  });

  it('chat:update 早于历史回放时先入缓冲，补放后历史前缀不丢', async () => {
    let updateCb: ((p: { id: string; update: { Seq: number; Type: string; MessageID?: string; Text?: string } }) => void) | undefined;
    let resolveHist: ((h: unknown[]) => void) | undefined;
    mocks.onChatUpdate.mockImplementation((cb: typeof updateCb) => {
      updateCb = cb;
      return () => {};
    });
    mocks.chatHistory.mockImplementation(
      () => new Promise<unknown[]>((res) => { resolveHist = res; }),
    );
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);

    await waitFor(() => expect(resolveHist).toBeTypeOf('function'));

    // 历史尚未返回，实时高 Seq 更新先入缓冲、不得落位
    act(() => {
      updateCb?.({ id: 'c1', update: { Seq: 9, Type: 'assistant', MessageID: 'm9', Text: 'live' } });
    });
    expect(useAppStore.getState().chatItems.c1 ?? []).toHaveLength(0);

    // 历史（Seq 1）返回后再补放缓冲的 Seq 9：前缀与实时更新都在，Seq 取最大
    await act(async () => {
      resolveHist?.([{ Seq: 1, Type: 'assistant', MessageID: 'm1', Text: 'old' }]);
    });
    expect((useAppStore.getState().chatItems.c1 ?? []).map((it) => it.text)).toEqual(['old', 'live']);
    expect(useAppStore.getState().chatSeq.c1).toBe(9);
  });

  it('chat:permission 事件写入待回应权限', async () => {
    let permCb: ((p: { id: string; request: ChatPermissionRequest }) => void) | undefined;
    mocks.onChatPermission.mockImplementation((cb: typeof permCb) => {
      permCb = cb;
      return () => {};
    });
    // 权限防护要求聊天已在镜像：先让 listChats 落位 c1
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    act(() => {
      permCb?.({ id: 'c1', request: permission });
    });
    expect(useAppStore.getState().chatPermissions.c1?.RequestID).toBe('r1');
  });

  it('chat:exit 事件标记聊天退出并清除权限', async () => {
    let exitCb: ((p: { id: string; exitCode: number; error: string }) => void) | undefined;
    mocks.onChatExit.mockImplementation((cb: typeof exitCb) => {
      exitCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    act(() => {
      useAppStore.getState().setChatPermission('c1', permission);
      useAppStore.getState().setChatElicitation('c1', {
        RequestID: 'r1', SessionID: 's1', Message: 'Q', Fields: [],
      });
    });
    act(() => {
      exitCb?.({ id: 'c1', exitCode: 3, error: '' });
    });

    const c = useAppStore.getState().chats.find((x) => x.ID === 'c1');
    expect(c?.Status).toBe('exited');
    expect(c?.ExitCode).toBe(3);
    expect(useAppStore.getState().chatPermissions.c1).toBeUndefined();
    expect(useAppStore.getState().chatElicitations.c1).toBeUndefined();
    expect(
      useAppStore
        .getState()
        .toasts.some((t) => t.title.includes(tt('ui.notify.session_exited').replace('{{0}}', '3'))),
    ).toBe(true);
  });

  it('chat:exit 裸错误（非 wire key）用本地化前缀包装', async () => {
    let exitCb: ((p: { id: string; exitCode: number; error: string }) => void) | undefined;
    mocks.onChatExit.mockImplementation((cb: typeof exitCb) => {
      exitCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([chat]);
    render(<App />);
    await waitFor(() => expect(useAppStore.getState().chats).toHaveLength(1));

    act(() => {
      exitCb?.({ id: 'c1', exitCode: 1, error: 'exit status 1' });
    });

    const expected = tt('ui.notify.session_exited_err').replace('{{err}}', 'exit status 1');
    expect(
      useAppStore.getState().toasts.some((t) => t.title === expected),
    ).toBe(true);
  });

  it('挂载时回放 chatHistory：时间线落位且 chatSeq 取历史最大 Seq', async () => {
    mocks.listChats.mockResolvedValue([chat]);
    mocks.chatHistory.mockResolvedValue([
      { Seq: 1, Type: 'assistant', MessageID: 'm1', Text: 'old' },
    ]);
    render(<App />);

    await waitFor(() => {
      expect(useAppStore.getState().chatItems.c1?.[0]?.text).toBe('old');
    });
    expect(useAppStore.getState().chatSeq.c1).toBe(1);
  });

  it('挂载后新建的聊天（不在初始 listChats）的 chat:update 立即应用，不被永久缓冲', async () => {
    let updateCb: ((p: { id: string; update: { Seq: number; Type: string; MessageID?: string; Text?: string } }) => void) | undefined;
    mocks.onChatUpdate.mockImplementation((cb: typeof updateCb) => {
      updateCb = cb;
      return () => {};
    });
    mocks.listChats.mockResolvedValue([]); // 初始无聊天：'late' 只会通过 openSession/openWorkspace 出现
    render(<App />);
    await act(async () => {}); // 让 listChats 落位

    act(() => {
      updateCb?.({ id: 'late', update: { Seq: 1, Type: 'assistant', MessageID: 'm1', Text: 'late-hi' } });
    });
    expect(useAppStore.getState().chatItems.late?.some((it) => it.text === 'late-hi')).toBe(true);
  });

  it('收到 update:available 时弹出升级对话框', async () => {
    useAppStore.setState({ toasts: [] });
    let avail: ((info: { Latest: string; Available: boolean; Ready?: boolean; Current?: string; Notes?: string }) => void) | undefined;
    mocks.onUpdateAvailable.mockImplementation((cb: unknown) => {
      avail = cb as typeof avail;
      return () => {};
    });
    mocks.applyUpdate.mockResolvedValue(undefined);
    render(<App />);
    act(() => {
      avail?.({ Latest: 'v0.2.0', Available: true, Ready: true, Current: 'v0.1.0', Notes: '' });
    });
    expect(
      screen.getByRole('heading', {
        name: tt('ui.update_prompt.ready_title').replace('{{version}}', 'v0.2.0'),
      }),
    ).toBeInTheDocument();
    expect(useAppStore.getState().toasts.some((t) => t.title.includes(tt('ui.titlebar.settings')))).toBe(
      false,
    );
    fireEvent.click(screen.getByRole('button', { name: tt('ui.update_prompt.later') }));
    const updateHeading = (n: string) => n.startsWith(tt('ui.update_prompt.ready_title').split('{{')[0]);
    expect(screen.queryByRole('heading', { name: updateHeading })).not.toBeInTheDocument();
    act(() => {
      avail?.({ Latest: 'v0.2.0', Available: true, Ready: true, Current: 'v0.1.0', Notes: '' });
    });
    expect(screen.queryByRole('heading', { name: updateHeading })).not.toBeInTheDocument();
  });

  it('升级弹窗立即升级调用 applyUpdate', async () => {
    let avail: ((info: { Latest: string; Available: boolean; Ready?: boolean }) => void) | undefined;
    mocks.onUpdateAvailable.mockImplementation((cb: unknown) => {
      avail = cb as typeof avail;
      return () => {};
    });
    mocks.applyUpdate.mockResolvedValue(undefined);
    render(<App />);
    act(() => {
      avail?.({ Latest: 'v0.2.0', Available: true, Ready: true });
    });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.update_prompt.install_restart') }));
    await waitFor(() => expect(mocks.applyUpdate).toHaveBeenCalledTimes(1));
  });

  it('applyUpdate 成功但进程未重启时 busy 复位、升级按钮恢复可点', async () => {
    let avail: ((info: { Latest: string; Available: boolean; Ready?: boolean }) => void) | undefined;
    mocks.onUpdateAvailable.mockImplementation((cb: unknown) => {
      avail = cb as typeof avail;
      return () => {};
    });
    // 后端更新失败/重启被拦截：Promise 正常 resolve 而进程没退出
    mocks.applyUpdate.mockResolvedValue(undefined);
    render(<App />);
    act(() => {
      avail?.({ Latest: 'v0.2.0', Available: true, Ready: true });
    });
    const upgradeBtn = screen.getByRole('button', { name: tt('ui.update_prompt.install_restart') });
    fireEvent.click(upgradeBtn);
    await waitFor(() => expect(mocks.applyUpdate).toHaveBeenCalledTimes(1));
    // resolve 后 busy 必须复位：按钮回到可点状态，用户可重试或点「稍后」
    await waitFor(() =>
      expect(screen.getByRole('button', { name: tt('ui.update_prompt.install_restart') })).toBeEnabled(),
    );
  });

  it('捕获页面内 a 点击并交给系统打开', () => {
    render(<App />);
    const a = document.createElement('a');
    a.setAttribute('href', 'https://example.com/app');
    a.textContent = 'ext';
    document.body.appendChild(a);
    fireEvent.click(a);
    expect(mocks.openExternalURL).toHaveBeenCalledWith('https://example.com/app');
    a.remove();
  });

  // 终端聚焦时 Ctrl+K 必须让行给 shell（xterm 已把按键写入 pty），
  // 否则一次按键双效应：shell 收到 kill-line + 快速切换器弹出。
  function mountFakeXtermFocus(): HTMLElement {
    const holder = document.createElement('div');
    holder.className = 'xterm';
    const textarea = document.createElement('textarea');
    textarea.className = 'xterm-helper-textarea';
    holder.appendChild(textarea);
    document.body.appendChild(holder);
    textarea.focus();
    return holder;
  }

  it('终端聚焦时 Ctrl+K 不弹快速切换器（让行给 shell）', () => {
    render(<App />);
    const holder = mountFakeXtermFocus();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    // 切换器未打开：没有搜索框
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    holder.remove();
  });

  it('焦点不在终端时 Ctrl+K 照常打开快速切换器', () => {
    render(<App />);
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  });

  it('scan:done 全局刷新终端/聊天镜像（一次订阅，页签不再各自重复拉取）', async () => {
    let scanCb: ((p?: unknown) => void) | undefined;
    mocks.onScanDone.mockImplementation((cb: typeof scanCb) => {
      scanCb = cb;
      return () => {};
    });
    mocks.listTerminals.mockResolvedValue([]);
    mocks.listChats.mockResolvedValue([]);
    render(<App />);
    await act(async () => {}); // 挂载期初始拉取落位
    const initTerms = mocks.listTerminals.mock.calls.length;
    const initChats = mocks.listChats.mock.calls.length;

    await act(async () => {
      scanCb?.({});
    });
    expect(mocks.listTerminals.mock.calls.length).toBe(initTerms + 1);
    expect(mocks.listChats.mock.calls.length).toBe(initChats + 1);
  });

  it('agent 通知：入队并按事件语义响提示音（完成轻音 / 等待确认与出错重音）', () => {
    let notifyCb: ((p: Record<string, string>) => void) | null = null;
    mocks.onNotifyAgent.mockImplementation((cb: (p: Record<string, string>) => void) => {
      notifyCb = cb;
      return () => {};
    });
    render(<App />);
    vi.mocked(playNotifySound).mockClear();

    act(() => {
      notifyCb!({
        tool: 'claude',
        event: 'Stop',
        termKey: 'session:s1',
        workspace: 'D:\\proj-a',
        summary: '完成',
      });
    });
    expect(useAppStore.getState().agentNotices).toHaveLength(1);
    expect(playNotifySound).toHaveBeenCalledWith('light');

    act(() => {
      notifyCb!({
        tool: 'claude',
        event: 'Notification',
        termKey: 'session:s1',
        workspace: 'D:\\proj-a',
        summary: '待确认',
      });
    });
    expect(playNotifySound).toHaveBeenLastCalledWith('attention');

    act(() => {
      notifyCb!({
        tool: 'claude',
        event: 'error',
        termKey: 'session:s1',
        workspace: 'D:\\proj-a',
        summary: '崩溃',
      });
    });
    expect(playNotifySound).toHaveBeenLastCalledWith('attention');
    expect(useAppStore.getState().agentNotices).toHaveLength(3);
  });

  it('版本与上次已确认版本不一致时弹出升级日志弹窗', async () => {
    mocks.getAppVersion.mockResolvedValue('v0.1.17');
    mocks.getLastSeenVersion.mockResolvedValue('v0.1.16');
    mocks.getChangelogDoc.mockResolvedValue('# Changelog EN');
    render(<App />);
    expect(await screen.findByRole('dialog')).toHaveTextContent(
      tt('ui.whatsNew.title').replace('{{version}}', 'v0.1.17'),
    );
    expect(await screen.findByText('Changelog EN')).toBeInTheDocument();
  });

  it('点「我知道了」写已读标记并关闭弹窗', async () => {
    mocks.getAppVersion.mockResolvedValue('v0.1.17');
    mocks.getLastSeenVersion.mockResolvedValue('v0.1.16');
    mocks.getChangelogDoc.mockResolvedValue('# Changelog EN');
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.whatsNew.confirm') }));
    await waitFor(() => expect(mocks.markVersionSeen).toHaveBeenCalledWith('v0.1.17'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('dev 版本不弹升级弹窗', async () => {
    mocks.getAppVersion.mockResolvedValue('dev');
    mocks.getLastSeenVersion.mockResolvedValue('');
    render(<App />);
    await act(async () => {}); // 挂载期版本比对落位
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(mocks.markVersionSeen).not.toHaveBeenCalled();
  });

  it('getAppVersion 失败时按 dev 处理不弹', async () => {
    mocks.getAppVersion.mockRejectedValue(new Error('boom'));
    render(<App />);
    await act(async () => {});
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('版本一致时不弹升级弹窗', async () => {
    mocks.getAppVersion.mockResolvedValue('v0.1.17');
    mocks.getLastSeenVersion.mockResolvedValue('v0.1.17');
    render(<App />);
    await act(async () => {});
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });
});
