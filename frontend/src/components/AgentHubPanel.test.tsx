// AgentHubPanel：跨项目汇总运行中的 ACP agent，@ 指定目标发消息、跳转定位、新建 agent、粘贴。
import '@testing-library/jest-dom/vitest';
import { act, cleanup, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ChatInfo, HubAskWire, HubPickView, TerminalInfo, ToolInfo } from '../lib/api';
import enLocale from '../locales/en.json';
import zhLocale from '../locales/zh-CN.json';
import { useAppStore } from '../state/store';
import '../test/i18n';
import { tt } from '../test/i18n';
import {
  loadLastCreate,
  loadPerToolLastModel,
  loadToolModelOptions,
  saveLastCreate,
  saveToolModels,
} from '../lib/agenthubDefaults';
import { REQUIREMENT_MIME } from './RequirementList';
import AgentHubPanel from './AgentHubPanel';

// capture:done 订阅回调（beforeEach 装配）：用例手动触发模拟后端推送结果。
let captureCb: ((res: unknown) => void) | null = null;

const api = vi.hoisted(() => ({
  sendChatPrompt: vi.fn(),
  openWorkspaceACP: vi.fn(),
  openSessionACP: vi.fn(),
  getSessions: vi.fn(),
  getTools: vi.fn(),
  onToolsUpdated: vi.fn(),
  onHubBusy: vi.fn(() => () => {}),
  listToolPlatformModels: vi.fn(),
  readClipboardPaste: vi.fn(),
  listChatCommands: vi.fn(),
  listChatModels: vi.fn(),
  setChatModel: vi.fn(),
  cancelChat: vi.fn(),
  closeChat: vi.fn(),
  listHubMessages: vi.fn(),
  listHubArchive: vi.fn(),
  loadHubArchive: vi.fn(),
  clearHubMessages: vi.fn(),
  recallHubMessage: vi.fn(),
  hubCommand: vi.fn(),
  hubPickTarget: vi.fn(),
  hubSmartSend: vi.fn(),
  hubAskAnswer: vi.fn(),
  saveHubDefaultCreate: vi.fn().mockResolvedValue(undefined),
  getAgentHubSettings: vi.fn().mockResolvedValue({ enabled: true, heartbeat_minutes: 5, direct_patterns: null, default_tool: '', default_model: '', route_mode: 'auto' }),
  saveHubRouteMode: vi.fn().mockResolvedValue(undefined),
  cancelHubSmartSend: vi.fn().mockResolvedValue(undefined),
  onHubProgress: vi.fn((_cb: (p: { id: string; step: string; tool?: string; round?: number }) => void) => () => {}),
  listRequirements: vi.fn(),
  markRequirementDispatched: vi.fn(),
  sendChatPromptBlocks: vi.fn(),
  onCaptureDone: vi.fn((_cb: (res: unknown) => void) => () => {}),
  readCaptureData: vi.fn(),
  revealCapture: vi.fn(),
}));
vi.mock('../lib/api', () => ({
  ...api,
  // 抓取入口默认不可用：本套用例不覆盖截图/录制，避免真实绑定缺失报错。
  getCaptureSettings: async () => ({ Supported: false, State: 'idle' }),
  onCaptureStatus: () => () => {},
  captureScreenshot: async () => ({}),
  captureScreenshotRegion: async () => {},
  cancelCaptureSelection: async () => {},
  captureGifRegion: async () => {},
  cancelGifRegion: async () => {},
  stopGifRecording: async () => {},
}));

// dispatchRequirement 整体 mock：面板 drop 派发断言参数即可，流程细节在 lib 单测覆盖
const dispatchRequirement = vi.hoisted(() => vi.fn());
vi.mock('../lib/dispatchRequirement', () => ({ dispatchRequirement }));

function chat(over: Partial<ChatInfo>): ChatInfo {
  return {
    ID: 'c1',
    Key: 'new:1',
    Kind: 'new',
    SessionID: '',
    Workspace: 'D:\\ws\\a',
    Title: '重构认证',
    ToolID: 'claude',
    Status: 'ready',
    ExitCode: 0,
    Error: '',
    Prompted: true,
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  api.sendChatPrompt.mockResolvedValue(undefined);
  api.openWorkspaceACP.mockResolvedValue({ Kind: 'chat' });
  api.openSessionACP.mockResolvedValue({ Kind: 'chat' });
  api.getSessions.mockResolvedValue([]);
  // 默认给可回复工具集：既有快捷按钮/激活用例假定 claude/cursor/codex 均可回复；
  // 只读语义用例自行覆盖 getTools（返回空列表或非 ACP 工具）。
  api.getTools.mockResolvedValue([
    acpTool(),
    { ...acpTool('cursor'), Name: 'Cursor' },
    { ...acpTool('codex'), Name: 'Codex' },
  ]);
  // ⚙ 默认设置默认为空：需要已存默认值的用例用 seedBackendDefaults 覆盖
  api.getAgentHubSettings.mockResolvedValue({ enabled: true, heartbeat_minutes: 5, direct_patterns: null, default_tool: '', default_model: '', route_mode: 'auto' });
  api.onToolsUpdated.mockImplementation(() => () => {});
  // 平台注入模型默认为空：需要注入模型的用例自行覆盖
  api.listToolPlatformModels.mockResolvedValue([]);
  api.readClipboardPaste.mockResolvedValue({ Text: '', Path: '' });
  api.listChatCommands.mockResolvedValue([]);
  api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
  api.setChatModel.mockResolvedValue(undefined);
  api.cancelChat.mockResolvedValue(undefined);
  api.closeChat.mockResolvedValue(undefined);
  // 回显 store 当前 hubMessages：挂载 effect 会用 listHubMessages() 覆盖 setState
  // 预置值，回显让「预置 + act 刷新（等 tools 加载）」的用例不被清空。
  api.listHubMessages.mockImplementation(async () => useAppStore.getState().hubMessages);
  api.listHubArchive.mockResolvedValue([]);
  api.loadHubArchive.mockResolvedValue([]);
  api.clearHubMessages.mockResolvedValue(undefined);
  api.recallHubMessage.mockResolvedValue(undefined);
  api.hubCommand.mockResolvedValue([]);
  api.hubPickTarget.mockResolvedValue({ Replies: [], Pending: false });
  // 默认智能路由不接管：既有用例继续走待选菜单回落路径。
  api.hubSmartSend.mockResolvedValue({ Replies: [], Pending: true });
  // 默认反问答复成功收尾：回执由落盘回流，前端不本地推送。
  api.hubAskAnswer.mockResolvedValue({ Replies: [], Pending: false });
  api.listRequirements.mockResolvedValue([]);
  api.markRequirementDispatched.mockResolvedValue(undefined);
  api.sendChatPromptBlocks.mockResolvedValue(undefined);
  api.readCaptureData.mockResolvedValue({ Base64: 'AAAA', Mime: 'image/png', Size: 4, AbsPath: '' });
  api.revealCapture.mockResolvedValue(undefined);
  captureCb = null;
  api.onCaptureDone.mockImplementation((cb: (res: unknown) => void) => {
    captureCb = cb;
    return () => {};
  });
  dispatchRequirement.mockResolvedValue(undefined);
  useAppStore.setState({
    chats: [],
    agentNotices: [],
    hubMessages: [],
    workspaces: [],
    openTabs: [],
    activeTabId: null,
    lastAgentId: null,
    focusTermKey: null,
    terminals: [],
    toasts: [],
    selectedProject: null,
  });
});

afterEach(() => {
  cleanup();
  // 清掉用例写入的 lastCreate/模型缓存等 localStorage，消除用例间的默认值泄漏耦合
  localStorage.clear();
});

// seedBackendDefaults 种后端 ⚙ 默认设置（单一事实源：弹窗/easynew/派发读 getAgentHubSettings）。
function seedBackendDefaults(toolId: string, modelId: string | null) {
  api.getAgentHubSettings.mockResolvedValue({
    enabled: true,
    heartbeat_minutes: 5,
    direct_patterns: null,
    default_tool: toolId,
    default_model: modelId ?? '',
    route_mode: 'auto',
  });
}

const acpTool = (id = 'claude'): ToolInfo => ({
  ID: id,
  Name: 'Claude Code',
  BinPath: '',
  Version: '',
  Installed: true,
  Source: 'path',
  ACP: { Available: true, Source: 'builtin' },
});

// 终端在册条目工厂：Key 为终端 manager 的 key（session:<id> / new:<n>）
const term = (over: Partial<TerminalInfo> & Pick<TerminalInfo, 'Key'>): TerminalInfo => ({
  ID: 't1',
  Kind: 'session',
  SessionID: '',
  Workspace: 'D:\\ws\\a',
  Title: 'x',
  ToolID: 'claude',
  Status: 'running',
  ExitCode: 0,
  Cols: 80,
  Rows: 24,
  ...over,
});

const workspaceA = {
  Path: 'D:\\ws\\a',
  Name: 'a',
  LastUsed: '',
  SessionCount: 0,
  ToolCounts: {},
  Source: 'manual' as const,
};

describe('AgentHubPanel', () => {
  it('无会话时 chips 区不渲染空文案（2026-10-20 反馈：留空不提示）', () => {
    useAppStore.setState({ chats: [] });
    render(<AgentHubPanel />);
    expect(screen.getByTestId('hub-session-chips')).toHaveTextContent('');
    expect(screen.queryByText(tt('ui.hub.empty'))).toBeNull();
  });

  it('传 onCollapse 时头部出现折叠按钮，点击触发回调；不传则不渲染', () => {
    useAppStore.setState({ chats: [] });
    const onCollapse = vi.fn();
    const { rerender } = render(<AgentHubPanel onCollapse={onCollapse} />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.collapse_aria') }));
    expect(onCollapse).toHaveBeenCalledTimes(1);

    rerender(<AgentHubPanel />);
    expect(screen.queryByRole('button', { name: tt('ui.hub.collapse_aria') })).toBeNull();
  });

  it('hidden 传 true 时面板隐藏（hidden 属性）但保持挂载；默认可见', () => {
    useAppStore.setState({ chats: [] });
    const { rerender } = render(<AgentHubPanel hidden />);
    const panel = screen.getByTestId('hub-panel');
    expect(panel).toHaveAttribute('hidden');

    rerender(<AgentHubPanel />);
    expect(screen.getByTestId('hub-panel')).not.toHaveAttribute('hidden');
  });

  it('标题旁问号按钮：打开使用说明，列出 ACP 工具与平台模型注入状态', () => {
    useAppStore.setState({ chats: [] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.help_aria') }));
    expect(screen.getByText(tt('ui.hub.help_title'))).toBeInTheDocument();
    for (const tool of ['Claude Code', 'CodeBuddy', 'TRAE CLI', 'Cursor', 'OpenCode']) {
      expect(screen.getByText(tool)).toBeInTheDocument();
    }
    expect(screen.getAllByText(tt('ui.hub.help_model_yes'))).toHaveLength(3);
    expect(screen.getAllByText(tt('ui.hub.help_model_no'))).toHaveLength(2);
  });

  it('会话 chips 位于输入区上方（与 textarea 同容器）', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const chips = screen.getByTestId('hub-session-chips');
    const inputArea = chips.closest('[data-testid="hub-input-area"]');
    expect(inputArea).not.toBeNull();
    // 结构意图：chips 区紧邻输入框上方，与 textarea 同属输入区容器
    expect(inputArea?.querySelector('textarea')).not.toBeNull();
  });

  it('有会话时 chips 常驻平铺渲染：无需展开即可见每枚 chip（状态点+标题+工具图标）', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', Title: '重构认证', ToolID: 'claude', Status: 'ready' }),
        chat({ ID: 'c2', Title: '乙', ToolID: 'cursor', Status: 'running', Workspace: 'D:\\ws\\b' }),
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    const chips = screen.getByTestId('hub-session-chips');
    // 每个会话一枚 chip，常驻可见；文案始终带项目前两字前缀
    expect(within(chips).getByText('a · 重构认证')).toBeTruthy();
    expect(within(chips).getByText('b · 乙')).toBeTruthy();
    // 标题旁用工具图标，悬停仍能看到工具名
    expect(chips.querySelector('[data-tool="claude"]')).toBeTruthy();
    expect(chips.querySelector('[data-tool="cursor"]')).toBeTruthy();
    expect(within(chips).getByTitle('Claude Code')).toBeTruthy();
    expect(within(chips).getByTitle('Cursor')).toBeTruthy();
    // 状态点存在（aria-hidden 装饰，用样式类断言运行中主色点）
    expect(chips.querySelectorAll('.bg-primary').length).toBeGreaterThan(0);
  });

  it('authenticating 状态与 starting 同类：chip 计入 busy（主色点、无关闭按钮）', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', Title: '登录中', ToolID: 'cursor', Status: 'authenticating' }),
        chat({ ID: 'c2', Title: '对照组', ToolID: 'cursor', Status: 'ready', Workspace: 'D:\\ws\\b' }),
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    const chips = screen.getByTestId('hub-session-chips');
    // authenticating chip 状态点为主色（与 starting/running 同类）
    const busyChip = within(chips).getByRole('button', { name: /登录中/ });
    expect(busyChip.querySelector('.bg-primary')).not.toBeNull();
    // busy 会话不提供关闭按钮；非 busy 对照组仍有关闭入口（关闭按钮按会话枚举）
    expect(within(chips).getAllByRole('button', { name: tt('ui.hub.close_session') }).length).toBe(1);
  });

  it('点击 chip 主体：草稿保留式追加 @ 标签并聚焦输入框', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '帮我看看' } });
    const chips = screen.getByTestId('hub-session-chips');
    // chip 主体按钮（aria-current 标注高亮态，名称含标题+工具名）
    const main = within(chips).getByRole('button', { name: /重构认证/ });
    fireEvent.click(main);
    // 尾随空格便于继续输入
    expect(box.value).toBe('帮我看看 @Claude Code#重构认证 ');
    expect(document.activeElement).toBe(box);
  });

  it('chip 高亮只认 @ 提及：无 @ 时无高亮；草稿含 @ 提及时提及目标高亮', async () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', Title: '甲', ToolID: 'claude' }),
        chat({ ID: 'c2', Title: '乙', ToolID: 'cursor', Workspace: 'D:\\ws\\b' }),
      ],
      hubMessages: [{ id: 1, kind: 'agent', chatId: 'c1', tool: 'claude', event: 'Stop', text: 'hi', ts: 1 }],
      lastAgentId: 'c2',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const chips = screen.getByTestId('hub-session-chips');
    const chipOf = (id: string) =>
      within(chips).getByRole('button', { name: new RegExp(id === 'c1' ? '甲' : '乙') });
    // 无 @：不再回落「最后可归因会话」，无任何默认高亮（即便 hub 里最近是 c1）
    expect(chipOf('c1')).not.toHaveAttribute('aria-current');
    expect(chipOf('c2')).not.toHaveAttribute('aria-current');
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Cursor#c2 看看' } });
    expect(chipOf('c2')).toHaveAttribute('aria-current', 'true');
    expect(chipOf('c1')).not.toHaveAttribute('aria-current');
  });

  it('Hub 实时消息流气泡里的百分号编码文件名展示时还原为中文', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Title: '甲', ToolID: 'claude' })],
      hubMessages: [
        { id: 1, kind: 'user', chatId: 'c1', text: '合并 %E6%A8%A1%E5%9D%97.md', ts: 1 },
        { id: 2, kind: 'agent', chatId: 'c1', tool: 'claude', event: 'Stop', text: '见 %E6%B8%85%E5%8D%95.md', ts: 2 },
      ],
    });
    render(<AgentHubPanel />);
    await act(async () => {});

    expect(screen.getByText('合并 模块.md')).toBeInTheDocument();
    expect(screen.getByText('见 清单.md')).toBeInTheDocument();
    expect(screen.queryByText(/%E6%A8%A1/)).not.toBeInTheDocument();
  });

  it('chip 主体带 mention_session 悬停提示（title），点击即 @ 无独立图标按钮', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const main = within(screen.getByTestId('hub-session-chips')).getByRole('button', {
      name: /重构认证/,
    });
    expect(main).toHaveAttribute('title', tt('ui.hub.mention_session'));
  });

  it('点空闲会话的 ×：该 chip 从 chips 区消失；忙碌 chip 无 ×', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1' }), chat({ ID: 'c2', Title: '乙', Status: 'running' })],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    // chips 常驻：无需展开
    const chips = screen.getByTestId('hub-session-chips');
    // 仅空闲的 c1 有关闭按钮（c2 running 无）
    const closes = screen.getAllByRole('button', { name: tt('ui.hub.close_session') });
    expect(closes).toHaveLength(1);
    fireEvent.click(closes[0]);
    // 断言结果而非实现：c1 chip 消失，c2 仍在，chips 区常驻
    await waitFor(() => expect(within(chips).queryByText('a · 重构认证')).toBeNull());
    expect(within(chips).getByText('a · 乙')).toBeTruthy();
    // 后端 Manager.Close 已被调用（幂等），不再调 cancelChat（那只会取消当前轮）
    await waitFor(() => expect(api.closeChat).toHaveBeenCalledWith('c1'));
    expect(api.cancelChat).not.toHaveBeenCalled();
  });

  it('关闭会话失败时提示 close_session_failed 且 chip 不消失', async () => {
    api.closeChat.mockRejectedValue(new Error('boom'));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.close_session') }));
    await waitFor(() =>
      expect(
        useAppStore
          .getState()
          .toasts.some((t) => t.title === tt('ui.hub.close_session_failed').replace('{{err}}', 'boom')),
      ).toBe(true),
    );
    // 失败不摘除：chip 仍在 chips 区，可重试
    expect(screen.getByTestId('hub-session-chips')).toHaveTextContent('a · 重构认证');
  });

  it('chip 可拖拽：dragStart 写入 @ 标签到 dataTransfer', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const chips = screen.getByTestId('hub-session-chips');
    // chip 容器 div：含标题文本的可拖拽节点
    const chip = within(chips).getByText('a · 重构认证').closest('div[draggable="true"]')!;
    const dt = {
      data: {} as Record<string, string>,
      setData(k: string, v: string) {
        this.data[k] = v;
      },
      getData(k: string) {
        return this.data[k];
      },
      effectAllowed: '',
    };
    fireEvent.dragStart(chip, { dataTransfer: dt });
    expect(dt.getData('text/plain')).toBe('@Claude Code#重构认证');
    expect(dt.effectAllowed).toBe('copy');
  });

  it('输入框接收拖放：已有草稿时 trimEnd 后追加 @ 目标', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '帮我看看  ' } });
    const dt = {
      types: ['text/plain'],
      data: { 'text/plain': '@Claude Code#c1' } as Record<string, string>,
      setData(k: string, v: string) {
        this.data[k] = v;
      },
      getData(k: string) {
        return this.data[k];
      },
    };
    fireEvent.drop(box, { dataTransfer: dt });
    expect((box as HTMLTextAreaElement).value).toBe('帮我看看 @Claude Code#c1');
  });

  it('输入框接收拖放：空草稿直接设为 @ 目标', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    const dt = {
      types: ['text/plain'],
      data: { 'text/plain': '@Claude Code#c1' } as Record<string, string>,
      setData(k: string, v: string) {
        this.data[k] = v;
      },
      getData(k: string) {
        return this.data[k];
      },
    };
    fireEvent.drop(box, { dataTransfer: dt });
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#c1');
  });

  it('chip 主体点击后草稿追加 @ 标签（原 @ 图标行为并入主体），归档展开不影响 chips', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const chips = screen.getByTestId('hub-session-chips');
    fireEvent.click(within(chips).getByRole('button', { name: /重构认证/ }));
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder')) as HTMLTextAreaElement;
    expect(box.value).toBe('@Claude Code#重构认证 ');
    // 归档展开不影响 chips
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.history') }));
    expect(screen.getByTestId('hub-session-chips')).toBeTruthy();
  });

  it('chip 点跳转图标：打开工作区页签并按 chat.Key 定位会话对话页', () => {
    const openTab = vi.spyOn(useAppStore.getState(), 'openTab');
    const focus = vi.spyOn(useAppStore.getState(), 'requestFocusTerm');
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Key: 'new:1', Workspace: 'D:\\ws\\a' })],
      workspaces: [workspaceA],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.jump_session') }));
    expect(openTab).toHaveBeenCalledWith(workspaceA);
    expect(focus).toHaveBeenCalledWith('new:1');
  });

  it('跳转图标：工作区不在列表时手工构造页签打开（Key 缺失只开页签不定位）', () => {
    const openTab = vi.spyOn(useAppStore.getState(), 'openTab');
    const focus = vi.spyOn(useAppStore.getState(), 'requestFocusTerm');
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Key: '', Workspace: 'D:\\ws\\x' })],
      workspaces: [],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.jump_session') }));
    expect(openTab).toHaveBeenCalledWith(expect.objectContaining({ Path: 'D:\\ws\\x', Name: 'x' }));
    expect(focus).not.toHaveBeenCalled();
  });

  it('@ 指定目标发送：投递到该 agent 并记录 lastAgentId', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '重构认证' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#c1 帮我看下' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '帮我看下'));
    expect(useAppStore.getState().lastAgentId).toBe('c1');
    expect((box as HTMLTextAreaElement).value).toBe('');
  });

  it('未 @ 且无最后交互：调用 hubPickTarget 列出会话、清空草稿且不发送', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '随便看看' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('随便看看'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''));
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '未精确匹配到会话——回复编号')).toBe(true),
    );
  });

  it('发送受理即清空输入框（不等智能路由返回）', async () => {
    // 永不返回的智能路由：草稿仍应在受理后立刻清空（原话已进本地气泡与落盘）
    api.hubSmartSend.mockImplementation(() => new Promise(() => {}));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect((box as HTMLTextAreaElement).value).toBe('');
    // 用户原话以本地气泡即时可见
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === '发给大家'),
    ).toBe(true);
  });

  it('无精确目标：智能路由命中（Pending=false）回显回执、清空草稿且不进待选', async () => {
    api.hubSmartSend.mockResolvedValue({ Replies: [{ Text: '已发送给 2 个会话' }], Pending: false });
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    // 等挂载时的历史拉取落定：本地乐观气泡在推送后不能被更早的历史快照覆盖
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '发给大家'));
    expect(api.hubPickTarget).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''));
    // 回执由 Go 侧落盘（hub_manager_reply）经 hub:changed 回流，前端不再本地瞬态推送
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '已发送给 2 个会话'),
    ).toBe(false);
    // 命中分支也要回显用户原话（与待选回落路径同口径）
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === '发给大家'),
    ).toBe(true);
  });

  it('无精确目标：智能路由未接管（Pending=true）回落待选菜单', async () => {
    api.hubSmartSend.mockResolvedValue({ Replies: [], Pending: true });
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '这句给谁' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('这句给谁'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''));
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '未精确匹配到会话——回复编号')).toBe(true),
    );
  });

  it('无精确目标：智能路由调用失败也回落待选菜单', async () => {
    api.hubSmartSend.mockRejectedValue(new Error('route boom'));
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '请选编号' }],
      Pending: true,
    });
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '别丢' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('别丢'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '请选编号')).toBe(true),
    );
  });

  it('待选列表未能建立（Pending=false）：草稿已在受理时清空，正文由本地气泡保留', async () => {
    api.hubPickTarget.mockResolvedValue({ Replies: [{ Text: '请先完成当前选择' }], Pending: false });
    useAppStore.setState({ chats: [], lastAgentId: null });
    render(<AgentHubPanel />);
    // 等挂载时的历史拉取落定：本地乐观气泡不能被更早的历史快照覆盖
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '别弄丢我' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('别弄丢我'));
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '请先完成当前选择')).toBe(true),
    );
    expect((box as HTMLTextAreaElement).value).toBe('');
    // 正文不丢：用户原话仍在本地气泡里
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === '别弄丢我'),
    ).toBe(true);
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('未 @ 但最后可归因为已激活会话：不再默认直发，走智能路由', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c9' })],
      hubMessages: [{ id: 1, kind: 'user', chatId: 'c9', text: '先前', ts: 1 }],
      lastAgentId: null,
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 默认选中已删除：无 @ 一律智能路由，绝不按 hub 归因直发
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('新命令别名 #l：透传 HubCommand、清空输入框且不投给 agent', async () => {
    api.hubCommand.mockResolvedValue([{ Text: '会话列表' }]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#l' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubCommand).toHaveBeenCalledWith('#l'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect((box as HTMLTextAreaElement).value).toBe('');
    // 回复文本作为系统提示渲染进 hub 消息流
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '会话列表')).toBe(true),
    );
  });

  it('带参数新命令 #f claude：完整原文透传', async () => {
    api.hubCommand.mockResolvedValue([]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#f claude' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubCommand).toHaveBeenCalledWith('#f claude'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('纯数字输入 3：同样透传 HubCommand（编号切换/菜单选择）', async () => {
    api.hubCommand.mockResolvedValue([{ Text: '已切换' }]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '3' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubCommand).toHaveBeenCalledWith('3'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('裸数字先试智能路由（管理者反问续轮），Pending 才回落 HubCommand', async () => {
    api.hubCommand.mockResolvedValue([{ Text: '编号不存在，#l 查看' }]);
    render(<AgentHubPanel />);
    // 排干挂载 effect 的 listHubMessages 回填（同步 act 不 flush 其微任务，
    // 滞留到交互后的首个 await 才 setHubMessages，会冲掉受理时推的用户气泡）。
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '2' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 数字先进智能路由：后端按语境分流（反问续轮 / 让位命令层）。
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '2'));
    // 默认 mock Pending=true：回落命令层，现状语义不变。
    await waitFor(() => expect(api.hubCommand).toHaveBeenCalledWith('2'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    // 用户数字气泡即时可见（瞬态，与待选路径同款）。
    expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === '2')).toBe(true);
  });

  it('智能路由接管数字（续轮语境）：不回落 HubCommand、思考态清除', async () => {
    api.hubSmartSend.mockResolvedValue({ Replies: [{ Text: '已用 codebuddy 新建会话。' }], Pending: false });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '2' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '2'));
    // 接管：回执由后端落盘回流，命令层不感知。
    await waitFor(() => expect(useAppStore.getState().hubPendingSend).toBeNull());
    expect(api.hubCommand).not.toHaveBeenCalled();
    expect(api.hubPickTarget).not.toHaveBeenCalled();
  });

  it('智能路由取消数字轮次：草稿塞回', async () => {
    api.hubSmartSend.mockResolvedValue({ Replies: [], Pending: false, Cancelled: true });
    render(<AgentHubPanel />);
    // 排干挂载回填（同上，防止滞留的 setHubMessages 冲掉本地气泡）。
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '2' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === tt('ui.hub.thinking_cancelled'))).toBe(true),
    );
    expect((box as HTMLTextAreaElement).value).toBe('2');
    expect(api.hubCommand).not.toHaveBeenCalled();
  });

  it('旧命令 #new 优先命中，不走 HubCommand', () => {
    useAppStore.setState({ chats: [], workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#new' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 旧路径命中：打开新建 agent 对话框（输入清空），绝不透传 HubCommand
    expect(api.hubCommand).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect((box as HTMLTextAreaElement).value).toBe('');
    expect(screen.getByRole('dialog')).toBeTruthy();
  });

  it('未 @ 时不回落 hub 消息里最近一次 agent 回复的会话（也非 store.lastAgentId），走智能路由', async () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'claude', Title: '乙', Workspace: 'D:\\ws\\b' }),
      ],
      hubMessages: [
        { id: 1, kind: 'user', chatId: 'c1', workspace: 'D:\\ws\\a', text: '给甲的', ts: 1 },
        { id: 2, kind: 'agent', chatId: 'c2', tool: 'claude', event: 'Stop', workspace: 'D:\\ws\\b', text: '乙的回复', ts: 2 },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('未 @ 时最后一条是 user 消息同样不回落，走智能路由', async () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙', Workspace: 'D:\\ws\\b' }),
      ],
      hubMessages: [
        { id: 1, kind: 'user', chatId: 'c1', workspace: 'D:\\ws\\a', text: '给甲的', ts: 1 },
        { id: 2, kind: 'user', chatId: 'c2', workspace: 'D:\\ws\\b', text: '给乙的', ts: 2 },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('hub 消息经 termKey 反查 chat 也不再参与默认投递回落，走智能路由', async () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'claude', Title: '乙', Key: 'new:2' }),
      ],
      hubMessages: [{ id: 1, kind: 'agent', tool: 'claude', event: 'Stop', termKey: 'new:2', text: '乙的回复', ts: 1 }],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('hub 消息只有 workspace 归因：不再模糊猜同项目会话，改为列会话待选', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'claude', Title: '乙', Workspace: 'D:\\ws\\b' }),
      ],
      // 消息 workspace 小写 + 正斜杠：旧逻辑会归并到乙，现要求精确归因，不得猜。
      hubMessages: [{ id: 1, kind: 'agent', tool: 'claude', event: 'Stop', workspace: 'd:/ws/b', text: '乙的回复', ts: 1 }],
      lastAgentId: null,
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('hub 消息不可投递时不回落 store.lastAgentId，改为列会话待选', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    // 工具表覆盖：codex 无 ACP → replyState=tool，最后可归因但不可投递
    api.getTools.mockResolvedValue([acpTool(), { ID: 'codex', Name: 'Codex', Installed: true }]);
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [
        {
          id: 1,
          kind: 'agent',
          tool: 'codex',
          event: 'Stop',
          workspace: 'D:\\ws\\gone',
          sessionId: 'sess-gone',
          text: '旧回复',
          ts: 1,
        },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('无 hub 归因且仅有无效 lastAgentId：列会话待选', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [],
      lastAgentId: 'c-gone',
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('最新 agent 回复未激活时走待选，不自动激活、不误投同 workspace 会话', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号\n\n1. [a] claude 甲\n2. en — 快速新建' }],
      Pending: true,
    });
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [
        {
          id: 1,
          kind: 'agent',
          tool: 'claude',
          event: 'Stop',
          workspace: 'D:\\ws\\a',
          sessionId: 'sess-9',
          sessionTitle: 'strategy',
          text: 'strategy 的回复',
          ts: 2,
        },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.openSessionACP).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('最新 agent 仅带 session: termKey 未激活时同样走待选', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [
        {
          id: 1,
          kind: 'agent',
          tool: 'claude',
          event: 'Stop',
          workspace: 'D:\\ws\\a',
          termKey: 'session:sess-8',
          text: '回复',
          ts: 1,
        },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.openSessionACP).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('渲染持久历史中的用户消息与 agent 回复', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'user', chatId: 'c1', text: '帮我修复', ts: 1 },
      { id: 2, kind: 'agent', tool: 'codex', event: 'Stop', text: '已完成重构', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByText('已完成重构')).toBeTruthy();
    expect(screen.getByText(/Codex/)).toBeTruthy();
    expect(screen.getByText('帮我修复')).toBeTruthy();
  });

  it('agent 回复正文按 markdown 渲染（加粗/列表），用户消息保持纯文本', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'user', text: '**不是加粗**', ts: 1 },
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', text: '**加粗** 与\n\n- 条目一\n- 条目二', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    // agent 正文渲染出 strong / li
    expect(await screen.findByText('加粗').then((el) => el.closest('strong'))).toBeTruthy();
    expect(screen.getAllByRole('listitem').length).toBe(2);
    // 用户气泡不含 strong（markdown 未渲染）
    const user = screen.getByText('**不是加粗**');
    expect(user.closest('strong')).toBeNull();
  });

  it('后端欢迎词 wire key 经 translateBackend 渲染成自然语言，普通回复原样展示', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'agent', tool: 'claude', event: 'done', chatId: 'n1', text: 'hub.welcome|Claude Code', ts: 1 },
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', text: '普通回复正文', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    // wire key 被翻译：出现 en 资源里的欢迎词（带工具名插值，tt 不做插值故手动替换），
    // 不再有 key 字面量
    expect(await screen.findByText(tt('hub.welcome').replace('{{0}}', 'Claude Code'))).toBeTruthy();
    expect(screen.queryByText('hub.welcome|Claude Code')).toBeNull();
    // 未注册 key 的普通正文不被破坏
    expect(screen.getByText('普通回复正文')).toBeTruthy();
  });

  it('欢迎词气泡不显示 Continue / Quote（合成就绪提示无任务可续）', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c-cur', Key: 'new:1', ToolID: 'cursor', Title: 'kshell · Cursor' })],
    });
    api.listHubMessages.mockResolvedValue([
      {
        id: 1,
        kind: 'agent',
        tool: 'cursor',
        chatId: 'c-cur',
        termKey: 'new:1',
        text: 'hub.welcome|Cursor',
        ts: 1,
      },
      { id: 2, kind: 'agent', tool: 'cursor', chatId: 'c-cur', event: 'Stop', text: '任务完成', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByText(tt('hub.welcome').replace('{{0}}', 'Cursor'))).toBeTruthy();
    // 普通完成气泡仍有快捷按钮；欢迎词气泡不得有（各一个，不是各两个）
    expect(screen.getAllByRole('button', { name: tt('ui.hub.quick_continue') })).toHaveLength(1);
    expect(screen.getAllByRole('button', { name: tt('ui.hub.quote_reply') })).toHaveLength(1);
  });

  it('agent 回复归因：气泡头部展示 工具 · 项目 · 会话标题', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Workspace: 'D:\\ws\\alpha', Title: '重构认证' })],
    });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', workspace: 'D:\\ws\\alpha', text: '完成', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByText('Claude Code · alpha · 重构认证')).toBeTruthy();
  });

  it('旧消息缺 chats 反查：归因回退 #chatId；用户消息归因行在气泡上方', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'user', chatId: 'cX', workspace: 'D:\\ws\\beta', text: '在吗', ts: 1 },
      { id: 2, kind: 'agent', tool: 'codex', event: 'Stop', chatId: 'cX', workspace: 'D:\\ws\\beta', text: '在', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByText('Codex · beta · #cX')).toBeTruthy();
    expect(screen.getByText('beta · #cX')).toBeTruthy();
  });

  it('归档旧消息同样走归因与 markdown 渲染', async () => {
    api.listHubArchive.mockResolvedValue([{ month: '2026-09', count: 1 }]);
    api.loadHubArchive.mockResolvedValue([
      { id: 1, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', workspace: 'D:\\ws\\alpha', text: '- 旧消息', ts: 1 },
    ]);
    useAppStore.setState({ chats: [chat({ ID: 'c1', Workspace: 'D:\\ws\\alpha', Title: '重构认证' })] });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.history') }));
    fireEvent.click(await screen.findByRole('button', { name: /2026-09/ }));
    expect(await screen.findByText('Claude Code · alpha · 重构认证')).toBeTruthy();
    expect(screen.getAllByRole('listitem').length).toBeGreaterThan(0);
  });

  it('用户气泡：文字在卡片内居左，卡片整体仍靠右；长串可断行不溢出', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'user', chatId: 'c1', text: '很长的一条无空格长路径D:\\a\\b\\c\\d\\e\\f\\g', ts: 1 },
    ]);
    render(<AgentHubPanel />);
    const bubble = await screen.findByText(/很长的一条无空格长路径/);
    // 卡片容器：inline-block 且靠右（外层 text-right），但卡内文字居左且可断行
    const card = bubble.closest('div.selectable');
    expect(card).not.toBeNull();
    expect(card!.className).toContain('text-left');
    expect(card!.className).toContain('break-words');
    expect(card!.className).toContain('overflow-hidden');
  });

  it('消息流容器：带水平内边距防气泡贴滚动条，垂直间距拉开', async () => {
    useAppStore.setState({
      hubMessages: [{ id: 1, kind: 'user', text: '你好', ts: 1 }],
    });
    render(<AgentHubPanel />);
    const log = screen.getByRole('log');
    expect(log.className).toContain('px-3');
    expect(log.className).toContain('py-2');
    expect(log.className).toContain('gap-3');
    expect(log.className).not.toContain('gap-1');
  });

  it('agent 回复不随通知气泡（agentNotices）消失而消失', async () => {
    useAppStore.setState({
      agentNotices: [{ id: 9, tool: 'codex', event: 'Stop', termKey: 'k', workspace: 'D:\\ws\\a', summary: '气泡正文' }],
      hubMessages: [{ id: 2, kind: 'agent', tool: 'codex', event: 'Stop', text: '持久正文', ts: 2 }],
    });
    render(<AgentHubPanel />);
    expect(screen.getByText('持久正文')).toBeTruthy();
    // 气泡 10s 后被 dismiss（清空 agentNotices）——Hub 消息必须仍在
    useAppStore.getState().clearAgentNotices();
    expect(useAppStore.getState().agentNotices).toHaveLength(0);
    expect(screen.getByText('持久正文')).toBeTruthy();
  });

  it('拉取失败不阻塞：无会话时 chips 区不渲染空文案', async () => {
    api.listHubMessages.mockRejectedValue(new Error('boom'));
    render(<AgentHubPanel />);
    expect(screen.queryByText(tt('ui.hub.empty'))).toBeNull();
  });

  it('历史入口：展开归档月份并加载旧消息', async () => {
    api.listHubArchive.mockResolvedValue([{ month: '2026-09', count: 3 }]);
    api.loadHubArchive.mockResolvedValue([
      { id: 1, kind: 'agent', tool: 'claude', event: 'Stop', text: '上月的旧消息', ts: 1 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.history') }));
    const monthBtn = await screen.findByRole('button', { name: /2026-09/ });
    fireEvent.click(monthBtn);
    await waitFor(() => expect(api.loadHubArchive).toHaveBeenCalledWith('2026-09'));
    expect(await screen.findByText('上月的旧消息')).toBeTruthy();
  });

  it('粘贴图片路径追加进草稿（含空格加引号）', async () => {
    api.readClipboardPaste.mockResolvedValue({ Text: '', Path: 'D:\\ws\\a b\\pic.png' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.paste(box);
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe('"D:\\ws\\a b\\pic.png"'));
  });

  it('粘贴拦截原生默认行为（防原生插入与 handlePaste 双写）', () => {
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    const evt = createEvent.paste(box);
    const spy = vi.spyOn(evt, 'preventDefault');
    fireEvent(box, evt);
    expect(spy).toHaveBeenCalled();
  });

  it('输入 @ 显示补全候选，点击补全为完整标签', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Cur' } });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.mention_aria') });
    expect(list).toHaveTextContent('@Cursor#乙');
    // 第二行展示项目 · 会话标题
    expect(list).toHaveTextContent('a · 乙');
    // 候选为 role=option 的 li（与 # 弹层结构一致），mousedown 选中
    const option = within(list).getByText('@Cursor#乙').closest('li')!;
    fireEvent.mouseDown(option);
    expect((box as HTMLTextAreaElement).value).toBe('@Cursor#乙 ');
  });

  it('@ 补全键盘导航：ArrowDown/ArrowUp 切换高亮并夹取边界，Enter 填入不发送', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@' } });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.mention_aria') });
    const options = within(list).getAllByRole('option');
    expect(options).toHaveLength(2);
    // 初始高亮第一项
    expect(options[0]).toHaveAttribute('aria-selected', 'true');
    // 下移到第二项
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    expect(options[1]).toHaveAttribute('aria-selected', 'true');
    expect(options[0]).toHaveAttribute('aria-selected', 'false');
    // 已到底再下移：夹取不越界
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    expect(options[1]).toHaveAttribute('aria-selected', 'true');
    // 上移两步：夹回第一项
    fireEvent.keyDown(box, { key: 'ArrowUp' });
    fireEvent.keyDown(box, { key: 'ArrowUp' });
    expect(options[0]).toHaveAttribute('aria-selected', 'true');
    // Enter 填入高亮项对应 label，不发送
    fireEvent.keyDown(box, { key: 'Enter' });
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#甲 ');
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('@ 补全 Tab 同样填入高亮项', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@' } });
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    fireEvent.keyDown(box, { key: 'Tab' });
    expect((box as HTMLTextAreaElement).value).toBe('@Cursor#乙 ');
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('弹层开着时 chats 后台收缩：高亮下标夹回最后一项，Enter 仍填入可见候选', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@' } });
    // 高亮移到第二项后，后台 scan:done 使候选收缩为 1 个（act 包住触发同步重渲染）
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    act(() => {
      useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })] });
    });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.mention_aria') });
    const options = within(list).getAllByRole('option');
    expect(options).toHaveLength(1);
    // 唯一候选保持高亮（不出现 aria-selected 全 false 的列表）
    expect(options[0]).toHaveAttribute('aria-selected', 'true');
    fireEvent.keyDown(box, { key: 'Enter' });
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#甲 ');
  });

  it('@ 补全 Esc 关闭后，Enter 恢复发送语义（无精确 @ 命中走智能路由）', async () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
      hubMessages: [{ id: 1, kind: 'user', chatId: 'c2', text: '先前', ts: 1 }],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@' } });
    expect(screen.getByRole('listbox', { name: tt('ui.hub.mention_aria') })).toBeTruthy();
    fireEvent.keyDown(box, { key: 'Escape' });
    expect(screen.queryByRole('listbox', { name: tt('ui.hub.mention_aria') })).toBeNull();
    fireEvent.keyDown(box, { key: 'Enter' });
    // 裸 @ 不构成精确目标：不再回落 c2，走智能路由
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledWith(expect.any(String), '@'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('@ 补全键盘切换时高亮项 scrollIntoView 跟随（保持可见）', () => {
    useAppStore.setState({
      chats: [
        chat({ ID: 'c1', ToolID: 'claude', Title: '甲' }),
        chat({ ID: 'c2', ToolID: 'cursor', Title: '乙' }),
      ],
    });
    const spy = vi.fn();
    const proto = HTMLElement.prototype as unknown as { scrollIntoView?: unknown };
    const prev = proto.scrollIntoView;
    proto.scrollIntoView = spy;
    try {
      render(<AgentHubPanel />);
      const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
      fireEvent.change(box, { target: { value: '@' } });
      fireEvent.keyDown(box, { key: 'ArrowDown' });
      expect(spy).toHaveBeenCalledWith({ block: 'nearest' });
      // 高亮的是第二项：scrollIntoView 的 this 是该 li
      const list = screen.getByRole('listbox', { name: tt('ui.hub.mention_aria') });
      const second = within(list).getAllByRole('option')[1];
      expect(spy.mock.contexts).toContain(second);
    } finally {
      proto.scrollIntoView = prev;
    }
  });

  it('# 弹层键盘切换时高亮项 scrollIntoView 跟随（保持可见）', () => {
    const spy = vi.fn();
    const proto = HTMLElement.prototype as unknown as { scrollIntoView?: unknown };
    const prev = proto.scrollIntoView;
    proto.scrollIntoView = spy;
    try {
      render(<AgentHubPanel />);
      const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
      fireEvent.change(box, { target: { value: '#' } });
      fireEvent.keyDown(box, { key: 'ArrowDown' });
      expect(spy).toHaveBeenCalledWith({ block: 'nearest' });
      const list = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
      const second = within(list).getAllByRole('option')[1];
      expect(spy.mock.contexts).toContain(second);
    } finally {
      proto.scrollIntoView = prev;
    }
  });

  it('无标题会话在 chip 兜底显示项目基名', () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Title: '', Workspace: 'D:\\ws\\gamma' })],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    // chip 主体兜底显示项目基名（chips 常驻，无需展开）
    expect(screen.getByTestId('hub-session-chips')).toHaveTextContent('gamma');
  });

  it('新建 agent：选项目与 ACP 工具后调用 openWorkspaceACP 并登记新 chat', async () => {
    const tools: ToolInfo[] = [
      { ID: 'claude', Name: 'Claude Code', BinPath: '', Version: '', Installed: true, Source: 'path', ACP: { Available: true, Source: 'builtin' } },
      { ID: 'legacy', Name: 'Legacy', BinPath: '', Version: '', Installed: true, Source: 'path' },
    ];
    api.getTools.mockResolvedValue(tools);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n1', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    useAppStore.setState({
      workspaces: [{ Path: 'D:\\ws\\a', Name: 'a', LastUsed: '', SessionCount: 0, ToolCounts: {}, Source: 'manual' }],
    });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_project')), { target: { value: 'D:\\ws\\a' } });
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_tool')), { target: { value: 'claude' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    await waitFor(() => expect(useAppStore.getState().chats.some((c) => c.ID === 'n1')).toBe(true));
    expect(useAppStore.getState().lastAgentId).toBe('n1');
  });

  it('新建 agent：模型下拉合并平台注入模型并去重（与 ACP 窗口同源）', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.listToolPlatformModels.mockResolvedValue([
      { id: 'glm-5.3-flash', name: '智谱: glm-5.3-flash' },
      { id: 'deepseek-v4.1-flash', name: '智谱: deepseek-v4.1-flash' },
    ]);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const select = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    // 头部恒有「默认模型」空选项，其后列注入模型
    await waitFor(() => expect(select.options).toHaveLength(3));
    const values = Array.from(select.options).map((o) => o.value);
    expect(values[0]).toBe('');
    expect(values).toContain('glm-5.3-flash');
    expect(values).toContain('deepseek-v4.1-flash');
    expect(values[1]).toBe('glm-5.3-flash'); // 注入模型在前；value 仍为裸 ID
    // 展示名带平台前缀，不得把平台名写进 value
    expect(select.options[1].textContent).toBe('智谱: glm-5.3-flash');
    expect(select.options[2].textContent).toBe('智谱: deepseek-v4.1-flash');
    // 缓存模型与注入模型重复时去重：缓存 m1 与注入 glm 重名（用不同 key 模拟不重复）
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.cancel') }));
    saveToolModels('claude', ['glm-5.3-flash', 'cache-only']);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const refreshed = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    await waitFor(() => expect(refreshed.options).toHaveLength(4)); // 空默认 + 2 注入 + cache-only，glm 去重
    const merged = Array.from(refreshed.options).map((o) => o.value).filter(Boolean);
    expect(new Set(merged).size).toBe(merged.length);
    expect(merged[0]).toBe('glm-5.3-flash'); // 注入模型在前
    expect(merged).toContain('cache-only');
    const glmOpt = Array.from(refreshed.options).find((o) => o.value === 'glm-5.3-flash');
    expect(glmOpt?.textContent).toBe('智谱: glm-5.3-flash');
  });

  it('新建 agent：listToolPlatformModels 失败时静默回退仅默认选项', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.listToolPlatformModels.mockRejectedValue(new Error('no binding'));
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const select = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    await waitFor(() => expect(select.options).toHaveLength(1)); // 仅「默认模型」
    expect(select.value).toBe('');
  });

  it('新建 agent：切换工具后按新工具拉取注入模型，旧选项不残留', async () => {
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('cursor'), Name: 'Cursor' }]);
    api.listToolPlatformModels.mockImplementation(async (toolId: string) =>
      toolId === 'claude' ? [{ id: 'a1', name: 'Alpha: a1' }] : [],
    );
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const toolSel = await screen.findByLabelText(tt('ui.hub.field_tool'));
    await waitFor(() => {
      const sel = screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement;
      expect(Array.from(sel.options).some((o) => o.value === 'a1')).toBe(true);
    });
    fireEvent.change(toolSel, { target: { value: 'cursor' } });
    await waitFor(() => {
      const sel = screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement;
      expect(Array.from(sel.options).some((o) => o.value === 'a1')).toBe(false);
    });
  });

  it('新建 agent：模型下拉文案用 Name，value 仍为 ID（Cursor Auto→default[]）', async () => {
    api.getTools.mockResolvedValue([{ ...acpTool('cursor'), Name: 'Cursor' }]);
    saveToolModels('cursor', [
      { id: 'default[]', name: 'Auto' },
      { id: 'grok-4.7[fast=true]', name: 'grok-4.7' },
    ]);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('cursor');
    });
    const select = screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement;
    const auto = Array.from(select.options).find((o) => o.value === 'default[]');
    expect(auto).toBeTruthy();
    expect(auto!.textContent).toBe('Auto');
    const grok = Array.from(select.options).find((o) => o.value === 'grok-4.7[fast=true]');
    expect(grok!.textContent).toBe('grok-4.7');
  });

  it('新建 agent：创建成功后按 listChatModels 的 Name 落缓存', async () => {
    api.getTools.mockResolvedValue([{ ...acpTool('cursor'), Name: 'Cursor' }]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n-auto', Workspace: 'D:\\ws\\a', ToolID: 'cursor' }),
    });
    api.listChatModels.mockResolvedValue({
      Current: 'default[]',
      Models: [
        { ID: 'default[]', Name: 'Auto' },
        { ID: 'm2', Name: 'Two' },
      ],
    });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('cursor');
    });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.listChatModels).toHaveBeenCalledWith('n-auto'));
    await waitFor(() =>
      expect(loadToolModelOptions('cursor')).toEqual([
        { id: 'default[]', name: 'Auto' },
        { id: 'm2', name: 'Two' },
      ]),
    );
  });

  it('新建 agent：单窗体含项目/工具/模型三字段，选模型创建后自动切换', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n1', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [
        { ID: 'm1', Name: 'Model One' },
        { ID: 'm2', Name: 'Model Two' },
      ],
    });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    // 三字段同屏
    expect(await screen.findByLabelText(tt('ui.hub.field_project'))).toBeTruthy();
    expect(screen.getByLabelText(tt('ui.hub.field_tool'))).toBeTruthy();
    expect(screen.getByLabelText(tt('ui.hub.field_model'))).toBeTruthy();
    // 无本地缓存时只有「默认模型」空选项
    const modelSelect = screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement;
    expect(modelSelect.value).toBe('');
    expect(modelSelect.options).toHaveLength(1);
    // 缓存了模型列表后重开：模型下拉出现缓存选项（渲染期直接读缓存，重开即刷新）
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.cancel') }));
    saveToolModels('claude', ['m1', 'm2']);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const refreshed = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    await waitFor(() => expect(refreshed.options).toHaveLength(3));
    // 无 lastCreate.modelId 预选：modelId 状态仍为空串（建会话后不触发 SetModel）；
    // 头部恒有空「默认模型」选项，与空状态一致
    expect(refreshed.value).toBe('');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    await waitFor(() => expect(api.setChatModel).not.toHaveBeenCalled());
    expect(useAppStore.getState().chats.some((c) => c.ID === 'n1')).toBe(true);
  });

  it('新建 agent：选择非当前模型时创建后自动 SetModel', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n4', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [
        { ID: 'm1', Name: 'Model One' },
        { ID: 'm2', Name: 'Model Two' },
      ],
    });
    saveToolModels('claude', ['m1', 'm2']);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_project')), { target: { value: 'D:\\ws\\a' } });
    fireEvent.change(screen.getByLabelText(tt('ui.hub.field_model')), { target: { value: 'm2' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('n4', 'm2'));
    expect(useAppStore.getState().chats.some((c) => c.ID === 'n4')).toBe(true);
  });

  it('新建 agent：⚙ 默认模型不在任何清单时预填回落「默认模型」，不提交失效模型', async () => {
    // 平台/模型配置已改：⚙ 默认模型在 agent 上报列表中已不存在。
    // 降级 = 会话保持 agent 默认模型，静默不切、不弹「模型切换失败」。
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n-gone', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Model One' }],
    });
    seedBackendDefaults('claude', 'gone-model');
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('claude'));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    // 新口径：清单外模型不被预填（回落「默认模型」），create 提交 null——
    // 降级在提交前完成，比旧口径（提交后靠 SetModel 失败降级）更干净。
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    expect(api.setChatModel).not.toHaveBeenCalled();
    expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(false);
    expect(useAppStore.getState().chats.some((c) => c.ID === 'n-gone')).toBe(true);
  });

  it('新建 agent：listChatModels 失败（null）时仍照切创建模型', async () => {
    // view 拉取失败无法校验：维持握手竞态兜底口径，照切不降级。
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n-null', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockRejectedValue(new Error('boom'));
    seedBackendDefaults('claude', 'm2');
    saveToolModels('claude', ['m1', 'm2']); // 预填校验需模型在缓存清单中
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('claude'));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('n-null', 'm2'));
  });

  it('新建 agent：claude 历史记忆里的 default 不注入模型，且不留显式记忆', async () => {
    // 事故回归：Claude ACP 自报的 "default" 被记成「上次模型」后，新建时作为
    // 显式 ANTHROPIC_MODEL 下发，OpenCode Go 网关 400。归一后必须传 null。
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n-def', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({
      Current: 'default',
      Models: [
        { ID: 'default', Name: 'Default (recommended)' },
        { ID: 'glm-5.3-flash', Name: 'glm-5.3-flash' },
      ],
    });
    saveToolModels('claude', [
      { id: 'default', name: 'Default (recommended)' },
      { id: 'glm-5.3-flash', name: 'glm-5.3-flash' },
    ]);
    // 直接造旧版本遗留的原始存储（rememberPerToolLastModel 现在会删除，无法模拟）
    localStorage.setItem(
      'kshell.agenthub.perToolLastModel',
      JSON.stringify({ claude: { modelId: 'default' } }),
    );
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'default' });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const sel = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    // 历史 default 被过滤：回落到空「默认模型」，不作为显式选中项
    await waitFor(() => expect(sel.value).toBe(''));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    expect(api.setChatModel).not.toHaveBeenCalled();
    // default 不写进两种记忆：按工具记忆被清，lastCreate 同工具置 null
    expect(loadPerToolLastModel('claude')).toBeNull();
    expect(loadLastCreate()).toEqual({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: null });
  });

  it('新建 agent：⚙ 默认模型为注入侧裸名、缓存为 custom-local: 形态时仍预填（回归）', async () => {
    api.getTools.mockResolvedValue([{ ...acpTool('codebuddy'), Name: 'CodeBuddy' }]);
    seedBackendDefaults('codebuddy', 'deepseek-v4.1-flash-1017');
    saveToolModels('codebuddy', [{ id: 'custom-local:deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' }]);
    api.listToolPlatformModels.mockResolvedValue([
      { id: 'deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' },
    ]);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('codebuddy');
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('deepseek-v4.1-flash-1017');
    });
  });

  it('新建 agent：默认工具与模型取默认设置（不读 lastCreate），创建成功后保存模型缓存', async () => {
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('codex'), Name: 'Codex' }]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n5', Workspace: 'D:\\ws\\a', ToolID: 'codex' }),
    });
    api.listChatModels.mockResolvedValue({ Current: 'm-x', Models: [{ ID: 'm-x', Name: 'X' }] });
    // 默认设置（右上角齿轮）显式配置 codex + m-x；lastCreate 的 claude/m9 不得参与预填
    seedBackendDefaults('codex', 'm-x');
    saveToolModels('codex', ['m-x', 'm-y']);
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm9' });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\a');
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('codex');
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('m-x');
    });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'codex', 'm-x'));
    // listChatModels 拉到的模型列表落缓存，供下次预填
    await waitFor(() => expect(useAppStore.getState().chats.some((c) => c.ID === 'n5')).toBe(true));
  });

  it('新建 agent：无默认设置时工具回落首个可用 ACP 工具、模型为空；项目取最近新建会话', async () => {
    // 最近新建会话来自任意入口（这里模拟 CLI/其他入口写入的会话扫描结果），
    // 其项目必须优先于 selectedProject 与 lastCreate。
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('codex'), Name: 'Codex' }]);
    api.getSessions.mockResolvedValue([
      { ID: 's-old', ToolID: 'claude', Workspace: 'D:\\ws\\a', CreatedAt: '2026-11-15T10:00:00Z' },
      { ID: 's-new', ToolID: 'codex', Workspace: 'D:\\ws\\b', CreatedAt: '2026-11-17T10:00:00Z' },
    ]);
    const workspaceB = { ...workspaceA, Path: 'D:\\ws\\b', Name: 'b' };
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'codex', modelId: 'm9' });
    useAppStore.setState({ workspaces: [workspaceA, workspaceB], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\b');
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('claude');
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('');
    });
  });

  it('新建 agent：最近新建会话的项目已不在工作区列表时回落 selectedProject', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    const workspaceB = { ...workspaceA, Path: 'D:\\ws\\b', Name: 'b' };
    api.getSessions.mockResolvedValue([
      { ID: 's-new', ToolID: 'claude', Workspace: 'D:\\ws\\gone', CreatedAt: '2026-11-17T10:00:00Z' },
    ]);
    useAppStore.setState({ workspaces: [workspaceA, workspaceB], selectedProject: 'D:\\ws\\b' });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\b');
    });
  });

  it('新建 agent：无会话且无选中项目时回落工作区首项', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    saveLastCreate({ wsPath: 'D:\\ws\\gone', toolId: 'claude', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\a');
    });
  });

  it('新建 agent：selectedProject 在无会话时仍是默认项目；失效则回落工作区首项', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    const workspaceB = { ...workspaceA, Path: 'D:\\ws\\b', Name: 'b' };
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA, workspaceB], selectedProject: 'D:\\ws\\b' });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\b');
    });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.cancel') }));
    useAppStore.setState({ selectedProject: 'D:\\ws\\gone' });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_project')) as HTMLSelectElement).value).toBe('D:\\ws\\a');
    });
  });

  it('新建 agent：确定未登录（Auth=out）的工具不进下拉，unknown 保守放行', async () => {
    // codebuddy out（确定未登录）、codex unknown（探测不稳）、claude 缺省（老快照形态）
    api.getTools.mockResolvedValue([
      { ...acpTool('codebuddy'), Name: 'CodeBuddy', Auth: 'out' },
      { ...acpTool('codex'), Name: 'Codex', Auth: 'unknown' },
      acpTool(),
    ]);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    const toolSelect = (await screen.findByLabelText(tt('ui.hub.field_tool'))) as HTMLSelectElement;
    const ids = Array.from(toolSelect.options).map((o) => o.value);
    expect(ids).toContain('codex'); // unknown 保守放行
    expect(ids).toContain('claude'); // Auth 缺省（unknown 同义）放行
    expect(ids).not.toContain('codebuddy'); // out 隐藏：登录入口收敛到设置页工具分区
  });

  it('默认设置：齿轮按钮打开对话框，选工具保存后写穿后端（不写 localStorage）', async () => {
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('codex'), Name: 'Codex' }]);
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    expect(await screen.findByText(tt('ui.hub.default_settings_title'))).toBeTruthy();
    fireEvent.change(screen.getByLabelText(tt('ui.hub.field_tool')), { target: { value: 'claude' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.save') }));
    await waitFor(() => expect(api.saveHubDefaultCreate).toHaveBeenCalledWith('claude', null));
    // localStorage defaultCreate 已退役：业务保存不再写该键
    expect(localStorage.getItem('kshell.agenthub.defaultCreate')).toBeNull();
    // 保存后对话框关闭
    expect(screen.queryByText(tt('ui.hub.default_settings_title'))).toBeNull();
  });

  it('默认设置：打开时按已存设置预填工具与模型', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    seedBackendDefaults('claude', 'm1');
    saveToolModels('claude', ['m1', 'm2']);
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('claude');
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('m1');
    });
  });

  it('默认设置：已存裸名模型在缓存为 custom-local: 形态、注入清单含裸名时仍预填（回归）', async () => {
    // 2026-11-25 分叉修复回归：⚙ 存的是注入侧裸名，agent 自报缓存是
    // custom-local: 前缀形态——旧代码 includes 精确匹配必失败，每次打开都被
    // 重置为「默认模型」；宽松匹配（缓存 ∪ 注入）后必须保持预填。
    api.getTools.mockResolvedValue([{ ...acpTool('codebuddy'), Name: 'CodeBuddy' }]);
    seedBackendDefaults('codebuddy', 'deepseek-v4.1-flash-1017');
    saveToolModels('codebuddy', [{ id: 'custom-local:deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' }]);
    api.listToolPlatformModels.mockResolvedValue([
      { id: 'deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' },
    ]);
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_tool')) as HTMLSelectElement).value).toBe('codebuddy');
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('deepseek-v4.1-flash-1017');
    });
  });

  it('默认设置：注入清单早于设置返回且缓存为空时，已存裸名模型仍能预填', async () => {
    // 评审场景：toolId 跨开合残留 → open 翻转即拉注入（先返回），settings 后到。
    // settings.then 必须把已就绪的注入 ids 纳入判定域，否则裸名只在注入侧时显示不出。
    api.getTools.mockResolvedValue([{ ...acpTool('codebuddy'), Name: 'CodeBuddy' }]);
    api.listToolPlatformModels.mockResolvedValue([
      { id: 'deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' },
    ]);
    // 缓存为空：只有注入侧能命中裸名
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    // 第一轮：正常打开关闭，让 toolId 残留为 codebuddy
    seedBackendDefaults('codebuddy', 'deepseek-v4.1-flash-1017');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() =>
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('deepseek-v4.1-flash-1017'),
    );
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.cancel') }));
    // 第二轮：settings 挂起，注入先返回
    let resolveSettings!: (v: { enabled: boolean; heartbeat_minutes: number; direct_patterns: null; default_tool: string; default_model: string; route_mode: string }) => void;
    api.getAgentHubSettings.mockImplementation(
      () =>
        new Promise((res) => {
          resolveSettings = res;
        }),
    );
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() => expect(screen.getByText(tt('ui.hub.default_settings_title'))).toBeTruthy());
    resolveSettings({
      enabled: true,
      heartbeat_minutes: 5,
      direct_patterns: null,
      default_tool: 'codebuddy',
      default_model: 'deepseek-v4.1-flash-1017',
      route_mode: 'auto',
    });
    await waitFor(() =>
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('deepseek-v4.1-flash-1017'),
    );
  });

  it('默认设置：注入清单失败时按缓存宽松匹配预填', async () => {
    api.getTools.mockResolvedValue([{ ...acpTool('codebuddy'), Name: 'CodeBuddy' }]);
    seedBackendDefaults('codebuddy', 'deepseek-v4.1-flash-1017');
    // 缓存同时含 custom-local: 形态与裸名副本（合并视图去重名差异时可出现）
    saveToolModels('codebuddy', [
      { id: 'custom-local:deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017' },
      { id: 'deepseek-v4.1-flash-1017', name: 'minekuai: deepseek-v4.1-flash-1017 (bare)' },
    ]);
    api.listToolPlatformModels.mockRejectedValue(new Error('not ready'));
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() => {
      expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('deepseek-v4.1-flash-1017');
    });
  });

  it('默认设置：保存失败提示 ui.hub.default_save_failed 且弹窗不关', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.saveHubDefaultCreate.mockRejectedValueOnce(new Error('boom'));
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    expect(await screen.findByText(tt('ui.hub.default_settings_title'))).toBeTruthy();
    fireEvent.change(screen.getByLabelText(tt('ui.hub.field_tool')), { target: { value: 'claude' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.save') }));
    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.default_save_failed').replace('{{err}}', 'boom')),
      ).toBe(true),
    );
    // 弹窗保持打开，用户所见表单不被重置诱导重存
    expect(screen.queryByText(tt('ui.hub.default_settings_title'))).not.toBeNull();
  });

  it('默认设置：无已存设置时打开为空选择，工具未选前保存不可用', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    await waitFor(() => expect(screen.getByText(tt('ui.hub.default_settings_title'))).toBeTruthy());
    // 无已存设置时 toolId 状态为空（真实浏览器中 select 显示空白；jsdom 会归一化到首项，
    // 故以「保存按钮禁用」断言空选择语义而非 select.value）
    expect(screen.getByRole('button', { name: tt('ui.hub.save') })).toHaveAttribute('disabled');
    // 模型空值即「默认模型」空选项
    expect((screen.getByLabelText(tt('ui.hub.field_model')) as HTMLSelectElement).value).toBe('');
    // 选上工具后保存变为可用
    fireEvent.change(screen.getByLabelText(tt('ui.hub.field_tool')), { target: { value: 'claude' } });
    expect(screen.getByRole('button', { name: tt('ui.hub.save') })).not.toHaveAttribute('disabled');
  });

  it('busy 创建中：显示加载覆盖层与 loading 按钮，防重复点击', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockReturnValue(new Promise(() => {})); // 挂起，保持 busy
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_project')), { target: { value: 'D:\\ws\\a' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    // busy 期间：spinner 文案出现，创建按钮 disabled 且变成 loading 文案
    expect(await screen.findByText(tt('ui.hub.creating'))).toBeTruthy();
    const busyBtn = screen.getByRole('button', { name: tt('ui.hub.creating') });
    expect(busyBtn).toHaveAttribute('disabled');
    expect(screen.queryByRole('button', { name: tt('ui.hub.create') })).toBeNull();
  });

  it('#easynew：有有效默认值时不弹窗直接创建，创建结束即清提示', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    // 挂起建会话：观察提示出现 → 创建结束（resolve）→ 提示立即清除（不等问题欢迎词）
    let resolveOpen: (v: unknown) => void = () => {};
    api.openWorkspaceACP.mockReturnValue(
      new Promise((res) => {
        resolveOpen = res;
      }),
    );
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 不弹窗，创建进行中显示提示
    expect(screen.queryByLabelText(tt('ui.hub.field_project'))).toBeNull();
    expect(await screen.findByText(tt('ui.hub.easynew_running'))).toBeTruthy();
    resolveOpen({ Kind: 'chat', Chat: chat({ ID: 'n6', Workspace: 'D:\\ws\\a', ToolID: 'claude' }) });
    // 创建结束提示立即清除（spinner 使命已结束，欢迎词随后由后端写入）
    await waitFor(() => expect(screen.queryByText(tt('ui.hub.easynew_running'))).toBeNull());
    await waitFor(() => expect(useAppStore.getState().chats.some((c) => c.ID === 'n6')).toBe(true));
  });

  it('#easynew：默认值失效时打开新建弹窗让用户补选', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    saveLastCreate({ wsPath: 'D:\\ws\\gone', toolId: 'gone-tool', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 弹窗打开，不直接创建
    expect(await screen.findByLabelText(tt('ui.hub.field_project'))).toBeTruthy();
    expect(api.openWorkspaceACP).not.toHaveBeenCalled();
  });

  it('键入 # 展示客户端命令，并可按前缀过滤', () => {
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#' } });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
    expect(list).toHaveTextContent('#new');
    expect(list).toHaveTextContent('#stop');
    expect(list).toHaveTextContent('#model');
    expect(list).toHaveTextContent('#clear');
    expect(list).toHaveTextContent('#easynew');
    fireEvent.change(box, { target: { value: '#cl' } });
    const filtered = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
    expect(filtered).toHaveTextContent('#clear');
    expect(filtered).not.toHaveTextContent('#new');
  });

  it('/ 补全不再混入客户端命令（/ 前缀只留给 agent 技能）', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    // @ 提及在前：slash 技能补全需要精确目标（技能按目标会话拉取）
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /' } });
    await waitFor(() => expect(api.listChatCommands).toHaveBeenCalledWith('c1'));
    // 无 agent 技能时 slash 模式无候选，补全面板不出现（client 命令已迁到 # 模式）
    expect(screen.queryByRole('listbox', { name: tt('ui.hub.cmd_aria') })).toBeNull();
  });

  it('选中 #clear：清空本地 Hub 消息流与 agent 通知，且不投递后端', async () => {
    // 显式空列表：挂载 effect 的 listHubMessages 不能回显预置消息，否则清空后被再次写回
    api.listHubMessages.mockResolvedValue([]);
    useAppStore.setState({
      chats: [chat({ ID: 'c1' })],
      lastAgentId: 'c1',
      agentNotices: [{ id: 1, tool: 'codex', event: 'Stop', termKey: 'k', workspace: 'D:\\ws\\a', summary: '已完成' }],
      hubMessages: [{ id: 1, kind: 'agent', tool: 'codex', event: 'Stop', text: '旧消息', ts: 1 }],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#clear' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText('旧消息')).toBeNull());
    expect(useAppStore.getState().agentNotices).toHaveLength(0);
    expect(useAppStore.getState().hubMessages).toHaveLength(0);
  });

  it('agent 技能与客户端命令同名时不去重也不冲突（/ 只列 agent 技能）', async () => {
    api.listChatCommands.mockResolvedValue([{ Name: 'Clear', Description: 'agent clear' }]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /' } });
    await waitFor(() => expect(api.listChatCommands).toHaveBeenCalledWith('c1'));
    // slash 模式只列 agent 技能：agent 的 Clear 原样出现（不再被客户端命令过滤）
    await waitFor(() => {
      const list = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
      expect(within(list).getAllByText(/^\/clear$/i)).toHaveLength(1);
    });
  });

  it('选中 #stop：对 @ 提及目标调 cancelChat', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    // #stop 需要精确目标：@ 标签在前时命令探测剥标签、目标按提及解析
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 #stop' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.cancelChat).toHaveBeenCalledWith('c1'));
  });

  it('#stop 无目标时提示 need_target_drag', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#stop' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.cancelChat).not.toHaveBeenCalled();
    expect(useAppStore.getState().toasts.some((t) => t.title === tt('ui.hub.need_target_drag'))).toBe(true);
    // 无目标时不消费输入，草稿保留
    expect((box as HTMLTextAreaElement).value).toBe('#stop');
  });

  it('发送未知 # 命令：提示 unknown_cmd，保留草稿，不投递', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#nope' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect(
      useAppStore
        .getState()
        .toasts.some((t) => t.title === tt('ui.hub.unknown_cmd').replace('{{cmd}}', '#nope')),
    ).toBe(true);
    expect((box as HTMLTextAreaElement).value).toBe('#nope');
  });

  it('正文中间的 @ 提及剥离标签，行中 # 词仍原样投递', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '看下 @Claude Code#c1 #nope rest' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '看下 #nope rest');
    expect(
      useAppStore
        .getState()
        .toasts.some((t) => t.title === tt('ui.hub.unknown_cmd').replace('{{cmd}}', '#nope')),
    ).toBe(false);
  });

  it('行中 # 词（颜色值）不拦截：正常投递给 agent', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 把按钮颜色改成 #333' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '把按钮颜色改成 #333'));
    expect(
      useAppStore
        .getState()
        .toasts.some((t) => t.title === tt('ui.hub.unknown_cmd').replace('{{cmd}}', '#333')),
    ).toBe(false);
  });

  it('空 hub 仅有 lastAgentId：不直发，走待选', async () => {
    api.hubPickTarget.mockResolvedValue({
      Replies: [{ Text: '未精确匹配到会话——回复编号' }],
      Pending: true,
    });
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], hubMessages: [], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '继续' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubPickTarget).toHaveBeenCalledWith('继续'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('发送 #stop（带尾空格）无 @ 目标：不再按最后可归因会话执行，提示 need_target_drag', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1' })],
      hubMessages: [{ id: 1, kind: 'user', chatId: 'c1', text: '先前', ts: 1 }],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#stop ' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 默认选中已删除：无 @ 提及时 #stop 无目标，提示且不激活、不 cancelChat
    expect(api.cancelChat).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.need_target_drag'))).toBe(true),
    );
  });

  it('#stop 在无默认目标（未激活最后消息）时提示无目标且不激活', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [
        { id: 1, kind: 'agent', tool: 'claude', event: 'Stop', workspace: 'D:\\ws\\a', sessionId: 'sess-9', sessionTitle: 'strategy', text: '回复', ts: 1 },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#stop ' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.openSessionACP).not.toHaveBeenCalled();
    expect(api.cancelChat).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.need_target_drag'))).toBe(true),
    );
    expect(api.cancelChat).not.toHaveBeenCalled();
  });

  it('#model 在无默认目标（未激活最后消息）时提示 need_target_drag', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '甲' })],
      hubMessages: [
        { id: 1, kind: 'agent', tool: 'claude', event: 'Stop', workspace: 'D:\\ws\\a', sessionId: 'sess-9', sessionTitle: 'strategy', text: '回复', ts: 1 },
      ],
      lastAgentId: 'c1',
    });
    render(<AgentHubPanel />);
    await act(async () => {});
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#model ' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.openSessionACP).not.toHaveBeenCalled();
    expect(api.listChatModels).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.need_target_drag'))).toBe(true),
    );
  });

  it('#model 菜单切换成功后把所切模型记为该工具的上次模型（lastCreate 回写）', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [
        { ID: 'm1', Name: 'Model One' },
        { ID: 'm2', Name: 'Model Two' },
      ],
    });
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm1' });
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Workspace: 'D:\\ws\\a' })],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    // #model 需要精确目标：@ 提及在前，命令探测剥标签后按提及解析目标
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 #model' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.listChatModels).toHaveBeenCalledWith('c1'));
    // 模型菜单出现，点选 Model Two
    const menu = await screen.findByRole('list', { name: tt('ui.hub.model_label') });
    fireEvent.click(within(menu).getByRole('button', { name: 'Model Two' }));
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('c1', 'm2'));
    // 成功后回写 lastCreate：同工具原地更新 modelId，wsPath 保留
    await waitFor(() =>
      expect(loadLastCreate()).toEqual({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm2' }),
    );
  });

  it('#model 菜单切换失败时不回写 lastCreate', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [
        { ID: 'm1', Name: 'Model One' },
        { ID: 'm2', Name: 'Model Two' },
      ],
    });
    api.setChatModel.mockRejectedValueOnce(new Error('model boom'));
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm1' });
    useAppStore.setState({
      chats: [chat({ ID: 'c1', ToolID: 'claude', Workspace: 'D:\\ws\\a' })],
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 #model' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    const menu = await screen.findByRole('list', { name: tt('ui.hub.model_label') });
    fireEvent.click(within(menu).getByRole('button', { name: 'Model Two' }));
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('c1', 'm2'));
    expect(loadLastCreate()).toEqual({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm1' });
  });

  it('hash 补全大小写不敏感过滤（#ST 只匹配 stop）', () => {
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#ST' } });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
    expect(list).toHaveTextContent('#stop');
    expect(list).not.toHaveTextContent('#new');
  });

  it('hash 补全键盘导航：# → ArrowDown×2 选中 stop，Enter 执行（无 @ 目标则提示）', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#' } });
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    fireEvent.keyDown(box, { key: 'ArrowDown' });
    fireEvent.keyDown(box, { key: 'Enter' });
    // 默认选中已删除：无 @ 目标时 stop 不再按最后可归因会话执行
    expect(api.cancelChat).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.need_target_drag'))).toBe(true),
    );
  });

  it('agent 技能出现在命令列表，选中后切入草稿并可投递', async () => {
    api.listChatCommands.mockResolvedValue([{ Name: 'commit', Description: 'Commit changes' }]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /' } });
    await waitFor(() =>
      expect(screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') })).toHaveTextContent('/commit'),
    );
    fireEvent.keyDown(box, { key: 'Enter' });
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#重构认证 /commit ');
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /commit fix bug' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '/commit fix bug'));
  });

  it('@ 目标后输入 / 仍弹技能补全：选中只替换尾部词，发送时去掉 @ 前缀', async () => {
    api.listChatCommands.mockResolvedValue([{ Name: 'commit', Description: 'Commit changes' }]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /' } });
    await waitFor(() =>
      expect(screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') })).toHaveTextContent('/commit'),
    );
    fireEvent.keyDown(box, { key: 'Enter' });
    // @ 目标保留，仅尾部 / 词替换成技能
    expect(box.value).toBe('@Claude Code#重构认证 /commit ');
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '/commit'));
  });

  it('@ 目标的普通消息：投递正文不含路由标签', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 帮我修复' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '帮我修复'));
  });

  it('@ 目标后的 # 命令仍按客户端命令执行（标签不参与命令探测）', async () => {
    api.hubCommand.mockResolvedValue([]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 #l' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubCommand).toHaveBeenCalledWith('#l'));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('@ 目标后的纯数字按正文投递，不当菜单编号命令', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 3' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '3'));
    expect(api.hubCommand).not.toHaveBeenCalled();
  });

  it('只有 @ 标签时不投递：提示并保留草稿', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 ' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect(
      useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.empty_message')),
    ).toBe(true);
    expect(box.value).toBe('@Claude Code#重构认证 ');
  });

  it('历史用户消息气泡不展示 @ 路由标签', () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1' })],
      hubMessages: [{ id: 1, kind: 'user', chatId: 'c1', text: '@Claude Code#c1 旧消息', ts: 1 }],
    });
    render(<AgentHubPanel />);
    expect(screen.getByText('旧消息')).toBeTruthy();
    expect(screen.queryByText(/@Claude Code#/)).toBeNull();
  });

  it('/ 前有普通文字时不弹技能补全（"/" 不在正文首字符，技能不会执行）', async () => {
    api.listChatCommands.mockResolvedValue([{ Name: 'commit', Description: 'Commit changes' }]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '看看 /' } });
    await waitFor(() => expect(api.listChatCommands).not.toHaveBeenCalled());
    expect(screen.queryByRole('listbox', { name: tt('ui.hub.cmd_aria') })).toBeNull();
  });

  it('/ 开头但不匹配任何 agent 技能：不拦截，原样发送给 agent', async () => {
    api.listChatCommands.mockResolvedValue([]);
    useAppStore.setState({ chats: [chat({ ID: 'c1' })] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    // @ 提及在前保证精确目标；slash 补全因无候选不弹层，Enter 原样投递
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 /agent-only-cmd arg' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '/agent-only-cmd arg'));
  });

  it('新建 agent：agent 无模型报告时直接登记', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n2', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_project')), { target: { value: 'D:\\ws\\a' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    await waitFor(() => expect(useAppStore.getState().chats.some((c) => c.ID === 'n2')).toBe(true));
    expect(api.setChatModel).not.toHaveBeenCalled();
  });

  it('新建期间取消：会话仍登记，再次打开回第一步', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    // 让 openWorkspaceACP 挂起，模拟建会话期间的关闭
    let resolveOpen: (v: unknown) => void = () => {};
    api.openWorkspaceACP.mockReturnValue(
      new Promise((res) => {
        resolveOpen = res;
      }),
    );
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    fireEvent.change(await screen.findByLabelText(tt('ui.hub.field_project')), { target: { value: 'D:\\ws\\a' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.create') }));
    // 关闭对话框（Cancel），随后在途的 openWorkspaceACP 才 resolve
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.cancel') }));
    resolveOpen({ Kind: 'chat', Chat: chat({ ID: 'n3', Workspace: 'D:\\ws\\a', ToolID: 'claude' }) });
    await waitFor(() => expect(useAppStore.getState().chats.some((c) => c.ID === 'n3')).toBe(true));
    // 再次打开应回到第一步（表单字段仍在）
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.new_agent') }));
    expect(await screen.findByLabelText(tt('ui.hub.field_project'))).toBeTruthy();
  });

  it('agent 卡片快捷回复常显：「继续」「引用」，无「好的」，且无需 hover', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1', Key: 'new:1', ToolID: 'claude' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') })).toBeTruthy();
    expect(screen.getByRole('button', { name: tt('ui.hub.quote_reply') })).toBeTruthy();
    // 快捷操作只剩两项：Explain differently/换个说法 已移除
    expect(screen.queryByRole('button', { name: /^(Explain differently|换个说法|重新说明)$/ })).toBeNull();
    // quick_ok 死 key 已删，无法走 tt；按字面文案断言不存在「好的」按钮
    expect(screen.queryByRole('button', { name: /^(好的|Sounds good)$/ })).toBeNull();
    // 容器常显：不再依赖 group-hover（hidden/absolute 移除）
    const quoteBtn = screen.getByRole('button', { name: tt('ui.hub.quote_reply') });
    const container = quoteBtn.parentElement as HTMLElement;
    expect(container.className).toContain('flex');
    expect(container.className).not.toContain('hidden');
  });

  it('agent 卡片点「引用」：草稿覆盖为仅 @ 目标并聚焦，不发送', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '重构认证' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    const btn = await screen.findByRole('button', { name: tt('ui.hub.quote_reply') });
    // 先写好草稿再点引用：覆盖为仅 @ 目标（不顺延原草稿）
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '已有草稿' } });
    fireEvent.click(btn);
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#重构认证 ');
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(box);
  });

  it('agent 卡片点「引用」后补写正文发送：走 @ 目标精确直投', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '重构认证' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quote_reply') }));
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '@Claude Code#重构认证 就这个方案展开说说' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', '就这个方案展开说说'));
  });

  it('「引用」目标未激活时先激活会话再覆盖草稿为 @ 标签，不发送', async () => {
    // 记录的 chatId 不在 chats（会话已关闭/重启后未恢复）：走激活路径
    api.listHubMessages.mockResolvedValue([
      { id: 13, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c-dead', termKey: 'session:s-q1', text: 'ok', ts: 13 },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c-q1', Key: 'session:s-q1', Kind: 'session', SessionID: 's-q1' }),
    });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quote_reply') }));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s-q1'));
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#重构认证 '));
    expect(document.activeElement).toBe(box);
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('agent 卡片点「继续」：直接发送 quick_continue_text 到归因 agent', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1', Key: 'new:1', ToolID: 'claude' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    const btn = await screen.findByRole('button', { name: tt('ui.hub.quick_continue') });
    fireEvent.click(btn);
    // 发送的是 quick_continue_text（给 agent 的实际文本），而非按钮显示文案 quick_continue
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c1', tt('ui.hub.quick_continue_text')));
    expect(useAppStore.getState().lastAgentId).toBe('c1');
  });

  it('agent 卡片缺 chatId 时按 termKey 反查 chat ID', async () => {
    useAppStore.setState({ chats: [chat({ ID: 'c2', Key: 'new:7', ToolID: 'cursor' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 3, kind: 'agent', tool: 'cursor', event: 'Stop', termKey: 'new:7', text: 'ok', ts: 3 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c2', tt('ui.hub.quick_continue_text')));
  });

  it('「继续」目标未激活时先激活再发送（termKey session: 前缀 resume）', async () => {
    // 记录的 chatId 不在 chats（会话已关闭/重启后未恢复）：走激活路径
    api.listHubMessages.mockResolvedValue([
      { id: 5, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c-dead', termKey: 'session:s-9', text: 'ok', ts: 5 },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c-new', Key: 'session:s-9', Kind: 'session', SessionID: 's-9' }),
    });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s-9'));
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c-new', tt('ui.hub.quick_continue_text')));
    // 激活后的会话登记进 store，后续消息可直达
    expect(useAppStore.getState().chats.some((c) => c.ID === 'c-new')).toBe(true);
  });

  it('「继续」目标未激活时优先用 sessionId 快照激活', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 6, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c-dead', sessionId: 's-snap', text: 'ok', ts: 6 },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c-new2', Key: 'session:s-snap', Kind: 'session', SessionID: 's-snap' }),
    });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s-snap'));
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c-new2', tt('ui.hub.quick_continue_text')));
  });

  it('「继续」无 sessionId/termKey 前缀时按 workspace+tool+标题匹配发现会话激活', async () => {
    // 存量记录（旧格式，无 sessionId；termKey 为 new:N 无磁盘会话 ID）
    api.listHubMessages.mockResolvedValue([
      { id: 7, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c-dead', termKey: 'new:2', workspace: 'D:\\ws\\a', sessionTitle: '重构认证', text: 'ok', ts: 7 },
    ]);
    api.getSessions.mockResolvedValue([
      { ID: 's-legacy', ToolID: 'claude', Workspace: 'D:\\ws\\a', Title: '重构认证', CreatedAt: '', UpdatedAt: '', Messages: 3, Path: '' },
      { ID: 's-other', ToolID: 'claude', Workspace: 'D:\\ws\\a', Title: '别的会话', CreatedAt: '', UpdatedAt: '', Messages: 1, Path: '' },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c-legacy', Key: 'session:s-legacy', Kind: 'session', SessionID: 's-legacy' }),
    });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s-legacy'));
    await waitFor(() => expect(api.sendChatPrompt).toHaveBeenCalledWith('c-legacy', tt('ui.hub.quick_continue_text')));
  });

  it('「继续」目标未激活且无法恢复会话时提示 need_target 且不发送', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 8, kind: 'agent', tool: 'codex', event: 'Stop', text: 'x', ts: 8 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((t) => t.title === tt('ui.hub.need_target'))).toBe(true),
    );
    expect(api.openSessionACP).not.toHaveBeenCalled();
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('「继续」激活失败时报 find_activate_failed 且不发送', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 9, kind: 'agent', tool: 'claude', event: 'Stop', termKey: 'session:s-err', text: 'ok', ts: 9 },
    ]);
    api.openSessionACP.mockRejectedValue(new Error('boom'));
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quick_continue') }));
    await waitFor(() =>
      expect(
        useAppStore
          .getState()
          .toasts.some((t) => t.title === tt('ui.hub.find_activate_failed').replace('{{err}}', 'boom')),
      ).toBe(true),
    );
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('非 ACP 工具的 agent 气泡：只读徽标 + 隐藏快捷按钮（规则1）', async () => {
    // codex 无 ACP 探测 → replyState 'tool'：永久只读
    api.getTools.mockResolvedValue([{ ...acpTool('codex'), Name: 'Codex', ACP: undefined }]);
    useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'codex' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'codex', event: 'Stop', chatId: 'c1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    await screen.findByText('done');
    expect(screen.getAllByText(tt('ui.hub.readonly_badge'))).toHaveLength(1);
    expect(screen.queryByRole('button', { name: tt('ui.hub.quick_continue') })).toBeNull();
    expect(screen.queryByRole('button', { name: tt('ui.hub.quote_reply') })).toBeNull();
    expect(screen.queryByRole('button', { name: tt('ui.hub.quote_reply') })).toBeNull();
  });

  it('终端激活态的 agent 气泡：只读徽标 + 隐藏快捷按钮（规则2）', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c1', Key: 'session:s1', ToolID: 'claude' })],
      terminals: [term({ Key: 'session:s1' })],
    });
    api.listHubMessages.mockResolvedValue([
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', chatId: 'c1', termKey: 'session:s1', text: 'done', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    await screen.findByText('done');
    expect(screen.getAllByText(tt('ui.hub.readonly_badge'))).toHaveLength(1);
    expect(screen.queryByRole('button', { name: tt('ui.hub.quick_continue') })).toBeNull();
    expect(screen.queryByRole('button', { name: tt('ui.hub.quote_reply') })).toBeNull();
    expect(screen.queryByRole('button', { name: tt('ui.hub.quote_reply') })).toBeNull();
  });

  it('终端在册 + 消息仅 sessionId（termKey 为 new:N）：只读，不调 openSessionACP', async () => {
    // 历史 ACP 欢迎词常带 new:N；扫描回填 sessionId 后用户又以 TUI 打开同会话
    useAppStore.setState({ terminals: [term({ Key: 'session:s1' })] });
    api.listHubMessages.mockResolvedValue([
      {
        id: 2,
        kind: 'agent',
        tool: 'claude',
        event: 'Stop',
        chatId: 'c-dead',
        termKey: 'new:3',
        sessionId: 's1',
        text: 'done',
        ts: 2,
      },
    ]);
    render(<AgentHubPanel />);
    await screen.findByText('done');
    expect(screen.getAllByText(tt('ui.hub.readonly_badge'))).toHaveLength(1);
    expect(screen.queryByRole('button', { name: tt('ui.hub.quick_continue') })).toBeNull();
    expect(api.openSessionACP).not.toHaveBeenCalled();
  });

  it('离线 ACP 气泡不受只读影响：终端激活条带徽标，离线条按钮照常（规则3）', async () => {
    useAppStore.setState({ terminals: [term({ Key: 'session:s1' })] });
    api.listHubMessages.mockResolvedValue([
      { id: 1, kind: 'agent', tool: 'claude', event: 'Stop', termKey: 'session:s1', text: 'term', ts: 1 },
      { id: 2, kind: 'agent', tool: 'claude', event: 'Stop', termKey: 'session:s-off', text: 'off', ts: 2 },
    ]);
    render(<AgentHubPanel />);
    await screen.findByText('off');
    // 仅终端激活那条带徽标；离线那条快捷按钮照常
    expect(screen.getAllByText(tt('ui.hub.readonly_badge'))).toHaveLength(1);
    expect(screen.getAllByRole('button', { name: tt('ui.hub.quick_continue') })).toHaveLength(1);
    expect(screen.getAllByRole('button', { name: tt('ui.hub.quote_reply') })).toHaveLength(1);
  });

  it('快速回复无目标 agent 时提示 need_target 且不发送', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 4, kind: 'agent', tool: 'codex', event: 'Stop', text: 'x', ts: 4 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quote_reply') }));
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((t) => t.title === tt('ui.hub.need_target'))).toBe(true),
    );
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('「引用」激活成功但 options 暂无新 chat 时按会话标题构造 @ 标签', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 11, kind: 'agent', tool: 'cursor', event: 'Stop', chatId: 'c-dead', sessionId: 's-r2', text: 'ok', ts: 11 },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c-r2', Key: 'session:s-r2', Kind: 'session', SessionID: 's-r2', ToolID: 'cursor' }),
    });
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quote_reply') }));
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe('@Cursor#重构认证 '));
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('「引用」目标未激活且激活链路解析不到会话时提示 need_target 且不填入', async () => {
    // 无 sessionId / termKey 前缀 / workspace+标题：三级解析全落空
    api.listHubMessages.mockResolvedValue([
      { id: 12, kind: 'agent', tool: 'codex', event: 'Stop', text: 'x', ts: 12 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.quote_reply') }));
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((t) => t.title === tt('ui.hub.need_target'))).toBe(true),
    );
    expect(api.openSessionACP).not.toHaveBeenCalled();
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    expect((box as HTMLTextAreaElement).value).toBe('');
  });

  it('queued 用户消息撤回按钮直接可见（无需 hover），点击后乐观标记已撤回', async () => {
    // 经 listHubMessages 回流（挂载 effect 会用拉取结果覆盖 store，直塞 state 会被清掉）
    api.listHubMessages.mockResolvedValue([
      { id: 7, kind: 'user', chatId: 'c1', text: '排队消息', status: 'queued', ts: 1 },
    ]);
    render(<AgentHubPanel />);
    fireEvent.click(await screen.findByRole('button', { name: tt('ui.hub.recall') }));
    await waitFor(() => expect(api.recallHubMessage).toHaveBeenCalledWith(7));
    await waitFor(() => expect(useAppStore.getState().hubMessages[0].status).toBe('recalled'));
    expect(screen.getByText(tt('ui.hub.recalled'))).toBeTruthy();
  });

  it('recalled 用户气泡灰显并带已撤回标签，原文保留', () => {
    useAppStore.setState({
      hubMessages: [{ id: 7, kind: 'user', chatId: 'c1', text: '旧消息', status: 'recalled', ts: 1 }],
    });
    render(<AgentHubPanel />);
    expect(screen.getByText(tt('ui.hub.recalled'))).toBeTruthy();
    expect(screen.getByText('旧消息')).toBeTruthy();
  });

  it('ack wire key 经 translateBackend 翻译展示', async () => {
    api.listHubMessages.mockResolvedValue([
      { id: 3, kind: 'agent', tool: 'claude', event: 'ui.hub.ack_queued', chatId: 'c1', text: 'ui.hub.ack_queued', ts: 3 },
    ]);
    render(<AgentHubPanel />);
    expect(await screen.findByText(tt('ui.hub.ack_queued'))).toBeTruthy();
  });

  // ---- easynew 默认设置接入 ----

  it('#easynew：默认设置的工具/模型优先于 lastCreate，项目取选中项目', async () => {
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('codex'), Name: 'Codex' }]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n7', Workspace: 'D:\\ws\\a', ToolID: 'codex' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    seedBackendDefaults('codex', 'm2');
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm1' });
    useAppStore.setState({ workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'codex', 'm2'));
    // 默认设置的模型在创建后生效
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('n7', 'm2'));
  });

  it('#easynew：默认设置未选模型时不读 lastCreate.modelId（用工具默认模型）', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n10', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    seedBackendDefaults('claude', null);
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: 'm9' });
    useAppStore.setState({ workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    expect(api.setChatModel).not.toHaveBeenCalled();
  });

  it('#easynew：listChatModels 失败仍 setChatModel，且 open 传入 ⚙ 默认模型', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n11', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockRejectedValue(new Error('not ready'));
    seedBackendDefaults('claude', 'deepseek-v4.1-flash');
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    await waitFor(() =>
      expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', 'deepseek-v4.1-flash'),
    );
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('n11', 'deepseek-v4.1-flash'));
  });

  it('#easynew：无选中项目时回落 lastCreate.wsPath', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n8', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'claude', modelId: null });
    useAppStore.setState({ workspaces: [workspaceA] });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
  });

  it('#easynew：默认设置工具不可用时提示并回落首个可用 ACP 工具（不读 lastCreate）', async () => {
    api.getTools.mockResolvedValue([acpTool()]); // 只有 claude 可用，默认设置指向 gone-tool
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n9', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    seedBackendDefaults('gone-tool', 'm-default');
    // 故意让 lastCreate 指向另一个工具：不得被借用。
    saveLastCreate({ wsPath: 'D:\\ws\\a', toolId: 'codex', modelId: 'm9' });
    useAppStore.setState({ workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    // 回落到 claude；默认模型与默认工具成对，不跨工具套用。
    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    expect(
      useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.default_tool_unavailable')),
    ).toBe(true);
  });

  it('#easynew：默认设置完全未配置时回落首个可用 ACP 工具', async () => {
    api.getTools.mockResolvedValue([acpTool(), { ...acpTool('codex'), Name: 'Codex' }]);
    api.openWorkspaceACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'n12', Workspace: 'D:\\ws\\a', ToolID: 'claude' }),
    });
    api.listChatModels.mockResolvedValue({ Current: '', Models: [] });
    useAppStore.setState({ workspaces: [workspaceA], selectedProject: 'D:\\ws\\a' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#easynew' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    await waitFor(() => expect(api.openWorkspaceACP).toHaveBeenCalledWith('D:\\ws\\a', 'claude', null));
    // 没有默认工具时不得提示「默认工具不可用」（那是配错而非未配置）。
    expect(
      useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.default_tool_unavailable')),
    ).toBe(false);
  });

  // ---- 面板级需求拖放派发 ----

  // 构造含 REQUIREMENT_MIME 的 dataTransfer（types 只读数组，jsdom 需手工模拟）
  function requirementDt(payload: object) {
    return {
      types: [REQUIREMENT_MIME],
      data: { [REQUIREMENT_MIME]: JSON.stringify(payload) } as Record<string, string>,
      getData(k: string) {
        return this.data[k] ?? '';
      },
      dropEffect: '',
      preventDefault: vi.fn(),
    };
  }

  it('面板 drop 需求条目：调 dispatchRequirement(id, text, project)（默认设置派发内部读后端）并提示成功', async () => {
    seedBackendDefaults('claude', 'm1');
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    fireEvent.dragOver(panel, { dataTransfer: requirementDt({ id: 'r1', text: '需求文本', project: 'D:\\ws\\a' }) });
    // dragOver 校验 MIME 后允许 drop 且面板高亮
    expect(panel.className).toContain('ring-2');
    fireEvent.drop(panel, { dataTransfer: requirementDt({ id: 'r1', text: '需求文本', project: 'D:\\ws\\a' }) });

    await waitFor(() =>
      expect(dispatchRequirement).toHaveBeenCalledWith('r1', '需求文本', 'D:\\ws\\a'),
    );
    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some((x) => x.title.includes(tt('ui.requirements.dispatch_ok').replace('{{name}}', 'a'))),
      ).toBe(true),
    );
    // drop 后高亮取消
    expect(panel.className).not.toContain('ring-2');
  });

  it('面板 drop 需求条目：无默认设置时 dispatchRequirement 收到三参调用（默认值内部读后端）', async () => {
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    fireEvent.drop(panel, { dataTransfer: requirementDt({ id: 'r2', text: '文本', project: 'D:\\ws\\a' }) });

    await waitFor(() =>
      expect(dispatchRequirement).toHaveBeenCalledWith('r2', '文本', 'D:\\ws\\a'),
    );
  });

  it('面板 drop 需求条目缺 project：提示派发失败且不调 dispatchRequirement', async () => {
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    fireEvent.drop(panel, { dataTransfer: requirementDt({ id: 'r3', text: '无主文本' }) });

    expect(dispatchRequirement).not.toHaveBeenCalled();
    // 失败提示的 err 插值为「补选项目」提示文案
    const expected = tt('ui.requirements.dispatch_failed').replace(
      '{{err}}',
      tt('ui.requirements.no_project_drag_hint'),
    );
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === expected)).toBe(true),
    );
  });

  it('面板 drop 派发失败：提示 dispatch_failed', async () => {
    dispatchRequirement.mockRejectedValue(new Error('boom'));
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    fireEvent.drop(panel, { dataTransfer: requirementDt({ id: 'r4', text: '文本', project: 'D:\\ws\\a' }) });

    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some((x) =>
          x.title.includes(tt('ui.requirements.dispatch_failed').replace('{{err}}', 'boom')),
        ),
      ).toBe(true),
    );
  });

  it('面板 drop 在途守卫命中：dispatchRequirement 返回 busy 时提示派发中、不提示成功', async () => {
    // 守卫本体在 lib 单测覆盖；这里断言面板消费 busy 结果的呈现
    dispatchRequirement.mockResolvedValue('busy');
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    fireEvent.drop(panel, { dataTransfer: requirementDt({ id: 'r5', text: '文本', project: 'D:\\ws\\a' }) });

    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some((x) => x.title.includes(tt('ui.requirements.dispatch_busy'))),
      ).toBe(true),
    );
    expect(
      useAppStore.getState().toasts.some((x) => x.title.includes(tt('ui.requirements.dispatch_ok'))),
    ).toBe(false);
  });

  it('面板 drop 同一需求连拖两次：两次 drop 都交给 dispatchRequirement（lib 层守卫兜底互斥）', async () => {
    // 第一次挂起制造在途窗口，期间第二次 drop 到达
    let release!: () => void;
    dispatchRequirement.mockImplementation(() => {
      if (dispatchRequirement.mock.calls.length === 1) {
        return new Promise<'ok'>((resolve) => {
          release = () => resolve('ok');
        });
      }
      return Promise.resolve('busy');
    });
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    const dt = requirementDt({ id: 'r6', text: '文本', project: 'D:\\ws\\a' });
    fireEvent.drop(panel, { dataTransfer: dt });
    fireEvent.drop(panel, { dataTransfer: dt });

    await waitFor(() => expect(dispatchRequirement).toHaveBeenCalledTimes(2));
    expect(dispatchRequirement).toHaveBeenNthCalledWith(1, 'r6', '文本', 'D:\\ws\\a');
    expect(dispatchRequirement).toHaveBeenNthCalledWith(2, 'r6', '文本', 'D:\\ws\\a');
    // 第二次返回 busy：提示「派发中」而非成功
    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some((x) => x.title.includes(tt('ui.requirements.dispatch_busy'))),
      ).toBe(true),
    );
    release();
  });

  it('面板 dragOver 非 REQUIREMENT_MIME 拖拽不高亮不允许 drop', () => {
    render(<AgentHubPanel />);
    const panel = screen.getByTestId('hub-panel');
    const dt = { types: ['text/plain'], preventDefault: vi.fn(), dropEffect: '' };
    fireEvent.dragOver(panel, { dataTransfer: dt });
    expect(dt.preventDefault).not.toHaveBeenCalled();
    expect(panel.className).not.toContain('ring-2');
  });

  it('输入框 drop 需求 MIME：不粘进草稿（两套拖放隔离），text/plain 仍正常追加', () => {
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: 'c1' });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    // 需求拖拽：草稿不变
    const reqDt = requirementDt({ id: 'r1', text: '需求文本', project: 'D:\\ws\\a' });
    reqDt.data['text/plain'] = '需求文本'; // 拖拽源同时带 text/plain
    fireEvent.drop(box, { dataTransfer: reqDt });
    expect((box as HTMLTextAreaElement).value).toBe('');
    // 会话标签拖拽：正常追加
    const plainDt = {
      types: ['text/plain'],
      data: { 'text/plain': '@Claude Code#c1' } as Record<string, string>,
      getData(k: string) {
        return this.data[k] ?? '';
      },
    };
    fireEvent.drop(box, { dataTransfer: plainDt });
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#c1');
  });

  // ---- 默认设置对话框：清空模型回默认 ----

  it('默认设置：模型下拉恒有头部空选项，可把已设模型清回默认模型', async () => {
    api.getTools.mockResolvedValue([acpTool()]);
    seedBackendDefaults('claude', 'm1');
    saveToolModels('claude', ['m1', 'm2']);
    render(<AgentHubPanel />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.default_settings') }));
    const select = (await screen.findByLabelText(tt('ui.hub.field_model'))) as HTMLSelectElement;
    // 头部空选项 + 两个缓存模型
    await waitFor(() => expect(select.options).toHaveLength(3));
    expect(select.options[0].value).toBe('');
    expect(select.options[0].text).toBe(tt('ui.hub.default_model'));
    expect(select.value).toBe('m1');
    // 清回默认模型并保存
    fireEvent.change(select, { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.save') }));
    await waitFor(() => expect(api.saveHubDefaultCreate).toHaveBeenCalledWith('claude', null));
  });
});

describe('AgentHubPanel #find', () => {
  it('#find 出现在 hash 补全候选', () => {
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#fi' } });
    const list = screen.getByRole('listbox', { name: tt('ui.hub.cmd_aria') });
    expect(list).toHaveTextContent('#find');
    expect(list).toHaveTextContent(tt('ui.hub.cmd_find_desc'));
  });

  it('裸 #find 回车：打开查找对话框（getSessions 被调），草稿清空，不投递', async () => {
    api.getSessions.mockResolvedValue([]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#find' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.getSessions).toHaveBeenCalled());
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect((box as HTMLTextAreaElement).value).toBe('');
    // 对话框标题出现即视为打开
    expect(screen.getByText(tt('ui.hub.find_title'))).toBeTruthy();
  });

  it('#find claude 带参数发送：对话框打开且过滤框初值 claude，草稿清空，不透传不报错', async () => {
    api.getSessions.mockResolvedValue([]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#find claude' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.getSessions).toHaveBeenCalled());
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
    expect(
      useAppStore.getState().toasts.some((t) => t.title === tt('ui.hub.unknown_cmd').replace('{{cmd}}', '#find')),
    ).toBe(false);
    expect((box as HTMLTextAreaElement).value).toBe('');
    expect(screen.getByPlaceholderText(tt('ui.hub.find_placeholder'))).toHaveValue('claude');
  });

  it('过滤：输入关键词后列表只剩匹配行；无匹配显示空态', async () => {
    api.getSessions.mockResolvedValue([
      {
        ID: 's1',
        ToolID: 'claude',
        Workspace: 'D:\\ws\\alpha',
        Title: '重构认证',
        CreatedAt: '2026-10-16T10:00:00Z',
        UpdatedAt: new Date().toISOString(),
        Messages: 3,
        Path: '',
      },
      {
        ID: 's2',
        ToolID: 'codex',
        Workspace: 'D:\\ws\\beta',
        Title: '写文档',
        CreatedAt: '2026-10-16T09:00:00Z',
        UpdatedAt: '2026-10-16T09:00:00Z',
        Messages: 1,
        Path: '',
      },
    ]);
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#find' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByText('重构认证')).toBeTruthy());
    expect(screen.getByText('写文档')).toBeTruthy();
    // 关键词 alpha 只剩项目 alpha 的会话
    const input = screen.getByPlaceholderText(tt('ui.hub.find_placeholder'));
    fireEvent.change(input, { target: { value: 'alpha' } });
    await waitFor(() => expect(screen.queryByText('写文档')).toBeNull());
    expect(screen.getByText('重构认证')).toBeTruthy();
    // 无匹配时空态文案
    fireEvent.change(input, { target: { value: 'zzz没有' } });
    await waitFor(() => expect(screen.getByText(tt('ui.hub.find_empty'))).toBeTruthy());
  });

  it('选中行：openSessionACP 被调、registerChat 生效、draft 追加 @label、对话框关闭', async () => {
    api.getSessions.mockResolvedValue([
      {
        ID: 's1',
        ToolID: 'claude',
        Workspace: 'D:\\ws\\alpha',
        Title: '重构认证',
        CreatedAt: '2026-10-16T10:00:00Z',
        UpdatedAt: new Date().toISOString(),
        Messages: 3,
        Path: '',
      },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: {
        ID: 'c77',
        Key: 'k77',
        Kind: 'session',
        SessionID: 's1',
        Workspace: 'D:\\ws\\alpha',
        Title: '重构认证',
        ToolID: 'claude',
        Status: 'ready',
        ExitCode: 0,
        Error: '',
        Prompted: true,
      },
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#find' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByText('重构认证')).toBeTruthy());
    fireEvent.click(screen.getByText('重构认证'));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s1'));
    // registerChat 生效：upsertChat 进 store + lastAgentId 指向新 chat
    expect(useAppStore.getState().chats.some((c) => c.ID === 'c77')).toBe(true);
    expect(useAppStore.getState().lastAgentId).toBe('c77');
    // draft 追加 @ 标签（工具展示名#会话标题，不再写 chat id）
    expect((box as HTMLTextAreaElement).value).toBe('@Claude Code#重构认证 ');
    // 对话框关闭（标题不再渲染）
    await waitFor(() => expect(screen.queryByText(tt('ui.hub.find_title'))).toBeNull());
  });

  it('同名会话经 #find 激活：写入带项目消歧的 @ 标签（与全量补全候选一致）', async () => {
    useAppStore.setState({
      chats: [chat({ ID: 'c0', Title: '重构认证', Workspace: 'D:\\ws\\a' })],
      lastAgentId: 'c0',
    });
    api.getSessions.mockResolvedValue([
      {
        ID: 's1',
        ToolID: 'claude',
        Workspace: 'D:\\ws\\alpha',
        Title: '重构认证',
        CreatedAt: new Date().toISOString(),
        UpdatedAt: new Date().toISOString(),
        Messages: 3,
        Path: '',
      },
    ]);
    api.openSessionACP.mockResolvedValue({
      Kind: 'chat',
      Chat: chat({ ID: 'c77', Key: 'k77', Kind: 'session', SessionID: 's1', Workspace: 'D:\\ws\\alpha' }),
    });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '#find' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByText('重构认证'));
    await waitFor(() => expect(api.openSessionACP).toHaveBeenCalledWith('s1'));
    // 两个同名 claude 会话：插入标签须带项目名，且能被 resolveMentionTarget 命中
    expect(box.value).toBe('@Claude Code#重构认证 · alpha ');
  });

  it('openSessionACP reject：notify 错误 ui.hub.find_activate_failed，对话框保持', async () => {
    api.getSessions.mockResolvedValue([
      {
        ID: 's1',
        ToolID: 'claude',
        Workspace: 'D:\\ws\\alpha',
        Title: '重构认证',
        CreatedAt: '2026-10-16T10:00:00Z',
        UpdatedAt: new Date().toISOString(),
        Messages: 3,
        Path: '',
      },
    ]);
    api.openSessionACP.mockRejectedValue(new Error('boom'));
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '#find' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByText('重构认证')).toBeTruthy());
    fireEvent.click(screen.getByText('重构认证'));
    await waitFor(() =>
      expect(
        useAppStore
          .getState()
          .toasts.some((t) => t.title === tt('ui.hub.find_activate_failed').replace('{{err}}', 'boom')),
      ).toBe(true),
    );
    // 对话框不关，草稿不追加
    expect(screen.getByText(tt('ui.hub.find_title'))).toBeTruthy();
    expect((box as HTMLTextAreaElement).value).toBe('');
  });

  it('路由模式切换：写 localStorage 并写穿后端', async () => {
    render(<AgentHubPanel />);
    const sel = screen.getByTestId('hub-route-mode') as HTMLSelectElement;
    expect(sel.value).toBe('auto');
    fireEvent.change(sel, { target: { value: 'agent' } });
    expect(sel.value).toBe('agent');
    expect(localStorage.getItem('kshell.agenthub.routeMode')).toBe('agent');
    await waitFor(() => expect(api.saveHubRouteMode).toHaveBeenCalledWith('agent'));
  });

  it('路由模式只保留 auto / agent 两档', async () => {
    render(<AgentHubPanel />);
    const sel = screen.getByTestId('hub-route-mode') as HTMLSelectElement;
    const values = Array.from(sel.options).map((o) => o.value);
    expect(values).toEqual(['auto', 'agent']);
  });
});

// 思考态：无目标自由文本发出后必须立刻看到「用户气泡 + 正在做什么」，
// 而不是等模型首 token 返回才突然出现两段内容（用户曾以为没发出去）。
describe('AgentHub 思考态', () => {
  it('发送后用户气泡与思考气泡立即出现，且早于路由返回', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });

    // 路由尚未返回：用户原话已可见 + 思考气泡显示第一阶段文案
    await waitFor(() =>
      expect(
        useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === '发给大家'),
      ).toBe(true),
    );
    expect(screen.getByTestId('hub-thinking')).toBeInTheDocument();
    expect(screen.getByText(tt('ui.hub.thinking_route'))).toBeInTheDocument();

    release({ Replies: [{ Text: '已发送给 2 个会话' }], Pending: false });
    // 回执到达后思考气泡消失；回执由 Go 落盘回流，前端不再本地瞬态推送
    await waitFor(() => expect(screen.queryByTestId('hub-thinking')).not.toBeInTheDocument());
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '已发送给 2 个会话'),
    ).toBe(false);
  });

  it('hub:progress 多帧事件累积为思考步骤时间线：已完成打勾、最后一步进行中', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByText(tt('ui.hub.thinking_route'))).toBeInTheDocument());

    // 取出面板注册的进度回调，模拟 Go 侧 Emit("hub:progress")
    const handler = api.onHubProgress.mock.calls.at(-1)![0];
    const reqID = useAppStore.getState().hubPendingSend!.reqID;
    // 后端开场里程碑重复推送首帧：去重后不出现第二条 route
    act(() => handler({ id: reqID, step: 'ui.hub.thinking_route' }));
    // 循环内两次工具调用：逐帧累积为时间线（带 tool/round 插值）
    act(() => handler({ id: reqID, step: 'ui.hub.thinking_tool', tool: 'read_file', round: 1 }));
    act(() => handler({ id: reqID, step: 'ui.hub.thinking_tool', tool: 'edit_file', round: 2 }));

    const routeLine = tt('ui.hub.thinking_route');
    const tool1 = tt('ui.hub.thinking_tool', { tool: 'read_file', round: 1 });
    const tool2 = tt('ui.hub.thinking_tool', { tool: 'edit_file', round: 2 });
    await waitFor(() => expect(screen.getByText(tool2)).toBeInTheDocument());
    // 三条步骤同屏：首帧种子 + 两次工具调用
    expect(screen.getByText(routeLine)).toBeInTheDocument();
    expect(screen.getByText(tool1)).toBeInTheDocument();
    // 进行中样式只有最后一步：转圈动画节点数恰为 1
    const thinking = screen.getByTestId('hub-thinking');
    expect(thinking.querySelectorAll('.animate-spin')).toHaveLength(1);
    release({ Replies: [], Pending: true });
  });

  it('其它请求的进度事件不得改写当前思考态', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByTestId('hub-thinking')).toBeInTheDocument());

    const handler = api.onHubProgress.mock.calls.at(-1)![0];
    act(() => handler({ id: 'someone-else', step: 'ui.hub.thinking_pick' }));

    expect(screen.getByText(tt('ui.hub.thinking_route'))).toBeInTheDocument();
    release({ Replies: [], Pending: true });
  });

  it('取消返回时若用户已在草稿输入新内容，不覆盖新输入', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByTestId('hub-thinking')).toBeInTheDocument());
    // 在途期间用户另打了新内容
    fireEvent.change(box, { target: { value: '换个说法' } });
    release({ Replies: [], Pending: false, Cancelled: true });
    await waitFor(() => expect(screen.queryByTestId('hub-thinking')).not.toBeInTheDocument());
    expect((box as HTMLTextAreaElement).value).toBe('换个说法');
  });

  it('点「中断」调 cancelHubSmartSend；取消返回后不回落待选、原文塞回草稿', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(screen.getByTestId('hub-thinking')).toBeInTheDocument());
    // 受理即清空
    expect((box as HTMLTextAreaElement).value).toBe('');
    const reqID = useAppStore.getState().hubPendingSend!.reqID;

    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.thinking_cancel') }));
    await waitFor(() => expect(api.cancelHubSmartSend).toHaveBeenCalledWith(reqID));

    // 后端取消收尾：返回 Cancelled，原文塞回草稿可改写重发
    release({ Replies: [], Pending: false, Cancelled: true });
    await waitFor(() => expect(screen.queryByTestId('hub-thinking')).not.toBeInTheDocument());
    expect(api.hubPickTarget).not.toHaveBeenCalled();
    expect((box as HTMLTextAreaElement).value).toBe('发给大家');
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'agent' && m.text === tt('ui.hub.thinking_cancelled')),
    ).toBe(true);
  });
});

describe('智能路由在途守卫', () => {
  it('等待中重复 Enter：hubSmartSend 只被调一次', async () => {
    let release!: (v: HubPickView) => void;
    api.hubSmartSend.mockImplementation(() => new Promise((res) => { release = res; }));
    useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
    render(<AgentHubPanel />);
    const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
    fireEvent.change(box, { target: { value: '发给大家' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    fireEvent.keyDown(box, { key: 'Enter' });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledTimes(1));
    release({ Replies: [{ Text: '已发送' }], Pending: false });
    await waitFor(() =>
      expect(useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.text === '已发送')).toBe(false),
    );
    // 守卫已清除：再次 Enter 可正常发起第二次路由。
    api.hubSmartSend.mockResolvedValue({ Replies: [], Pending: true });
    api.hubPickTarget.mockResolvedValue({ Replies: [], Pending: true });
    fireEvent.change(box, { target: { value: '再发一次' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.hubSmartSend).toHaveBeenCalledTimes(2));
  });
});

describe('AgentHub i18n 资源', () => {
  it('新增 ui.hub key 两份 locale 同步存在（quote_reply / thinking_tool）', () => {
    const hubOf = (loc: unknown) => (loc as { ui: { hub: Record<string, unknown> } }).ui.hub;
    for (const key of ['quote_reply', 'thinking_tool']) {
      expect(hubOf(enLocale)[key]).toBeTruthy();
      expect(hubOf(zhLocale)[key]).toBeTruthy();
    }
    // thinking_tool 带插值占位符：两份资源都要有 tool 与 round
    expect(hubOf(enLocale).thinking_tool).toContain('{{tool}}');
    expect(hubOf(enLocale).thinking_tool).toContain('{{round}}');
    expect(hubOf(zhLocale).thinking_tool).toContain('{{tool}}');
    expect(hubOf(zhLocale).thinking_tool).toContain('{{round}}');
  });

  it('思考链卡片 key 两份 locale 同步存在（think_steps / think_round）', () => {
    const hubOf = (loc: unknown) => (loc as { ui: { hub: Record<string, unknown> } }).ui.hub;
    // 步数聚合摘要与轮次小标题均带 {{n}} 插值
    for (const key of ['think_steps', 'think_round']) {
      expect(hubOf(enLocale)[key]).toBeTruthy();
      expect(hubOf(zhLocale)[key]).toBeTruthy();
      expect(hubOf(enLocale)[key]).toContain('{{n}}');
      expect(hubOf(zhLocale)[key]).toContain('{{n}}');
    }
  });

  it('反问卡片 key 两份 locale 同步存在（ui.hub.ask_* 与 err.hub.ask_*）', () => {
    const hubOf = (loc: unknown) => (loc as { ui: { hub: Record<string, unknown> } }).ui.hub;
    for (const key of ['ask_confirm', 'ask_yes', 'ask_no', 'ask_answered', 'ask_step', 'ask_prev', 'ask_next', 'ask_submit', 'ask_processing']) {
      expect(hubOf(enLocale)[key]).toBeTruthy();
      expect(hubOf(zhLocale)[key]).toBeTruthy();
    }
    // 后端可翻译 wire key（HubAskAnswer 错误路径）：err.hub 区段同样成对
    const errOf = (loc: unknown) => (loc as { err: { hub: Record<string, unknown> } }).err.hub;
    for (const key of ['ask_expired', 'ask_empty']) {
      expect(errOf(enLocale)[key]).toBeTruthy();
      expect(errOf(zhLocale)[key]).toBeTruthy();
    }
  });
});

describe('AgentHub 消息卡片标记', () => {
  it('viaHub 用户消息渲染代发标签；hub_manager 消息渲染管理者徽标', async () => {
    render(<AgentHubPanel />);
    await act(async () => {}); // 等挂载历史拉取落定，避免覆盖预置消息
    await act(async () => {
      useAppStore.setState({
        hubMessages: [
          { id: 1, kind: 'user', text: '代发内容', viaHub: true, ts: 1 },
          { id: 2, kind: 'agent', event: 'hub_manager_reply', text: '结论正文', ts: 2 },
          { id: 3, kind: 'user', text: '本人消息', ts: 3 },
          { id: 4, kind: 'agent', event: 'done', text: '普通回复', ts: 4 },
        ],
      });
    });
    // 恰一条用户代发标签（本人消息不带）
    expect(screen.getAllByText(tt('ui.chat.via_hub'))).toHaveLength(1);
    // hub_manager_* 消息带管理者徽标，普通 agent 消息不带
    expect(screen.getAllByText(tt('ui.hub.manager_badge'))).toHaveLength(1);
    expect(screen.getByText('结论正文')).toBeInTheDocument();
  });
});

// 反问卡片：管理者循环挂起反问（hub_manager_ask + ask 载荷）的交互答复。
// 卡片按钮即答复原话，经 hubAskAnswer 续跑管理者循环；回执由落盘回流展示，
// 前端只需复用 hubPendingSend 思考态与 notify 错误路径。
describe('AgentHub 反问卡片', () => {
  const askMsg = (over: {
    id?: number;
    status?: string;
    ask?: HubAskWire | null;
    text?: string;
  }) => ({
    id: over.id ?? 10,
    kind: 'agent',
    event: 'hub_manager_ask',
    status: over.status,
    text: over.text ?? '用哪个工具？',
    ts: 1,
    ask: over.ask === null ? undefined : (over.ask ?? { question: '用哪个工具？', options: ['claude', 'codebuddy'], mode: 'single' }),
  });

  // 挂载 effect 会调 listHubMessages 回显（mock 回显 store 当前值），同步 act
  // 不 flush 其微任务会冲掉交互期间推的本地气泡：交互前先排干（既有惯例）。
  async function renderWithAsk(msg: ReturnType<typeof askMsg>) {
    useAppStore.setState({ hubMessages: [msg] });
    render(<AgentHubPanel />);
    await act(async () => {});
  }

  it('single 反问卡：渲染选项按钮；点击选项即答复、选项区即刻收起并进入思考态', async () => {
    let release!: (v: HubPickView) => void;
    api.hubAskAnswer.mockImplementation(() => new Promise((res) => { release = res; }));
    await renderWithAsk(askMsg({}));

    fireEvent.click(screen.getByRole('button', { name: 'claude' }));
    await waitFor(() => expect(api.hubAskAnswer).toHaveBeenCalledWith(expect.any(String), 'claude'));
    // 点击瞬间选项区收起：原选项按钮不再出现，卡片原地只留「处理中」指示
    expect(screen.queryByRole('button', { name: 'claude' })).toBeNull();
    expect(screen.getByText(tt('ui.hub.ask_processing'))).toBeInTheDocument();
    // 续跑是多轮 LLM 长操作：思考态气泡立即出现（种子 thinking_route）
    expect(screen.getByTestId('hub-thinking')).toBeInTheDocument();
    expect(screen.getByText(tt('ui.hub.thinking_route'))).toBeInTheDocument();

    release({ Replies: [], Pending: false });
    // 回执由落盘（hub_manager_reply / 新反问卡）经 hub:changed 回流，思考态到此结束
    await waitFor(() => expect(screen.queryByTestId('hub-thinking')).not.toBeInTheDocument());
    // 卡片答复不落 user 气泡（后端口径：卡片交互不进 hub 历史 user 流）
    expect(
      useAppStore.getState().hubMessages.some((m) => m.id < 0 && m.kind === 'user' && m.text === 'claude'),
    ).toBe(false);
  });

  it('multi 反问卡：选项按钮可勾选两项后点确认，答案为选中项连接', async () => {
    await renderWithAsk(
      askMsg({ text: '要改哪些？', ask: { question: '要改哪些？', options: ['a', 'b', 'c'], mode: 'multi' } }),
    );
    const btnA = screen.getByRole('button', { name: 'a' });
    fireEvent.click(btnA);
    fireEvent.click(screen.getByRole('button', { name: 'b' }));
    // 勾选态可视觉切换（aria-pressed），未选不影响
    expect(btnA).toHaveAttribute('aria-pressed', 'true');
    // 全未选时确认不可点（此处已选 a/b，可点）
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_confirm') }));
    // 分隔符随 UI 语言（测试环境 en → ', '；zh 环境为顿号）
    await waitFor(() => expect(api.hubAskAnswer).toHaveBeenCalledWith(expect.any(String), 'a, b'));
  });

  it('confirm 反问卡：点「是」答复为按钮文案', async () => {
    await renderWithAsk(
      askMsg({ text: '继续吗？', ask: { question: '继续吗？', options: [], mode: 'confirm' } }),
    );
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_yes') }));
    await waitFor(() => expect(api.hubAskAnswer).toHaveBeenCalledWith(expect.any(String), tt('ui.hub.ask_yes')));
  });

  it('已答复卡片：选项区收起、只留已答复标记，不触发调用', async () => {
    await renderWithAsk(askMsg({ status: 'answered' }));
    expect(screen.queryByRole('button', { name: 'claude' })).toBeNull();
    expect(api.hubAskAnswer).not.toHaveBeenCalled();
    expect(screen.getByText(tt('ui.hub.ask_answered'))).toBeInTheDocument();
  });

  it('答复失败：选项区恢复可重试（先收起再回来）', async () => {
    api.hubAskAnswer.mockRejectedValue(new Error('err.hub.ask_expired'));
    await renderWithAsk(askMsg({}));
    fireEvent.click(screen.getByRole('button', { name: 'claude' }));
    // 点击瞬间收起
    expect(screen.queryByRole('button', { name: 'claude' })).toBeNull();
    // 失败后恢复选项按钮，可重试
    await waitFor(() => expect(screen.getByRole('button', { name: 'claude' })).toBeInTheDocument());
  });

  it('无 ask 字段的旧反问消息：纯 markdown 渲染，无选项按钮', async () => {
    await renderWithAsk(askMsg({ id: 11, text: '旧问题正文', ask: null }));
    expect(screen.getByText('旧问题正文')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'claude' })).toBeNull();
    expect(screen.queryByRole('button', { name: tt('ui.hub.ask_confirm') })).toBeNull();
    expect(api.hubAskAnswer).not.toHaveBeenCalled();
  });

  it('答复失败（反问已过期）：notify 展示翻译后 wire 文案并清掉思考态', async () => {
    api.hubAskAnswer.mockRejectedValue(new Error('err.hub.ask_expired'));
    await renderWithAsk(askMsg({}));
    fireEvent.click(screen.getByRole('button', { name: 'claude' }));
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((x) => x.title === tt('err.hub.ask_expired'))).toBe(true),
    );
    await waitFor(() => expect(screen.queryByTestId('hub-thinking')).not.toBeInTheDocument());
  });

  // —— 多步问卷（ask.steps ≥2）向导交互 ——
  const wizardAsk = (): HubAskWire => ({
    question: '用哪个工具？；要改哪些文件？',
    mode: '',
    steps: [
      { question: '用哪个工具？', options: ['claude', 'codebuddy'], mode: 'single' },
      { question: '要改哪些文件？', options: ['a.go', 'b.go'], mode: 'multi' },
    ],
  });

  it('多步问卷：默认第 1 步、chips 可跳转；未全部作答提交禁用', async () => {
    await renderWithAsk(askMsg({ text: '请回答两个问题', ask: wizardAsk() }));
    // 默认展示第 1 步问题与选项，第 2 步选项不可见
    expect(screen.getByText('用哪个工具？')).toBeInTheDocument();
    expect(screen.queryByText('要改哪些文件？')).toBeNull();
    expect(screen.getByRole('button', { name: 'claude' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'a.go' })).toBeNull();
    // 未作答提交禁用
    const submit = screen.getByRole('button', { name: tt('ui.hub.ask_submit') });
    expect(submit).toBeDisabled();
    // chips 直跳第 2 步
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_step', { i: 2, n: 2 }) }));
    expect(screen.getByText('要改哪些文件？')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'a.go' })).toBeInTheDocument();
    expect(submit).toBeDisabled();
  });

  it('多步问卷：每步作答可来回切换修改，全选后提交组合文案并即刻收起', async () => {
    let release!: (v: HubPickView) => void;
    api.hubAskAnswer.mockImplementation(() => new Promise((res) => { release = res; }));
    await renderWithAsk(askMsg({ text: '请回答两个问题', ask: wizardAsk() }));
    // 第 1 步（single）选 claude → 下一步
    fireEvent.click(screen.getByRole('button', { name: 'claude' }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_next') }));
    // 第 2 步（multi）选 a.go、b.go
    fireEvent.click(screen.getByRole('button', { name: 'a.go' }));
    fireEvent.click(screen.getByRole('button', { name: 'b.go' }));
    // 回上一步：第 1 步选择保留（暂存），可修改
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_prev') }));
    expect(screen.getByRole('button', { name: 'claude' })).toHaveAttribute('aria-pressed', 'true');
    // 回到第 2 步提交
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_next') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_submit') }));
    // 一次性组合发送：每步「问题：答案」，multi 多选连接符随 UI 语言
    await waitFor(() =>
      expect(api.hubAskAnswer).toHaveBeenCalledWith(expect.any(String), '用哪个工具？：claude\n要改哪些文件？：a.go, b.go'),
    );
    // 提交瞬间整个向导收起为处理中指示
    expect(screen.queryByRole('button', { name: tt('ui.hub.ask_submit') })).toBeNull();
    expect(screen.getByText(tt('ui.hub.ask_processing'))).toBeInTheDocument();
    release({ Replies: [], Pending: false });
  });

  it('多步问卷：confirm 步未配 options 时回落是/否按钮（不出现无按钮死路）', async () => {
    const confirmAsk = (): HubAskWire => ({
      question: '继续吗？；用哪个工具？',
      mode: '',
      steps: [
        { question: '继续吗？', mode: 'confirm' },
        { question: '用哪个工具？', options: ['claude'], mode: 'single' },
      ],
    });
    await renderWithAsk(askMsg({ text: '请回答两个问题', ask: confirmAsk() }));
    // 第 1 步（confirm 无 options）渲染是/否
    expect(screen.getByRole('button', { name: tt('ui.hub.ask_yes') })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: tt('ui.hub.ask_no') })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_yes') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_next') }));
    fireEvent.click(screen.getByRole('button', { name: 'claude' }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_submit') }));
    await waitFor(() =>
      expect(api.hubAskAnswer).toHaveBeenCalledWith(
        expect.any(String),
        `继续吗？：${tt('ui.hub.ask_yes')}\n用哪个工具？：claude`,
      ),
    );
  });

  it('多步问卷：single 步点选即互斥（重复点同项不重复计数），multi 步可勾选多项', async () => {
    await renderWithAsk(askMsg({ text: '请回答两个问题', ask: wizardAsk() }));
    const claude = screen.getByRole('button', { name: 'claude' });
    fireEvent.click(claude);
    fireEvent.click(screen.getByRole('button', { name: 'codebuddy' }));
    // single 互斥：codebuddy 选中、claude 取消
    expect(screen.getByRole('button', { name: 'codebuddy' })).toHaveAttribute('aria-pressed', 'true');
    expect(claude).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.ask_next') }));
    fireEvent.click(screen.getByRole('button', { name: 'a.go' }));
    fireEvent.click(screen.getByRole('button', { name: 'a.go' }));
    // multi 可取消勾选
    expect(screen.getByRole('button', { name: 'a.go' })).toHaveAttribute('aria-pressed', 'false');
  });
});

// 思考链卡片：hub_manager_think + steps（管理者循环落盘的工具调用序列）按轮分组
// 折叠渲染；折叠态一行紧凑条目（步数 + 箭头），展开态按轮分组 chips；旧消息
// 无 steps 字段回退 markdown 渲染。
describe('AgentHub 思考链卡片', () => {
  const thinkMsg = (over: {
    id?: number;
    text?: string;
    steps?: { tool: string; round: number }[] | null;
  }) => ({
    id: over.id ?? 20,
    kind: 'agent',
    event: 'hub_manager_think',
    text: over.text ?? '思考 3 步：list_sessions×1 · search_memory×2',
    ts: 1,
    steps: over.steps === null ? undefined : over.steps,
  });

  // 与反问卡片同款：先预置 store 再挂载，排干挂载 effect 的历史回显微任务
  async function renderWithThink(msg: ReturnType<typeof thinkMsg>) {
    useAppStore.setState({ hubMessages: [msg] });
    render(<AgentHubPanel />);
    await act(async () => {});
  }

  it('折叠态渲染步数与箭头、chips 不在文档流；点击展开按轮分组、再点收起', async () => {
    const steps = [
      { tool: 'list_sessions', round: 1 },
      { tool: 'search_memory', round: 1 },
      { tool: 'read_file', round: 2 },
    ];
    await renderWithThink(thinkMsg({ steps }));

    // 折叠态：紧凑条目带展开箭头，chips 与轮次标题均不渲染
    const row = screen.getByRole('button', { name: tt('ui.hub.think_steps', { n: 3 }) });
    expect(row.textContent).toContain('▸');
    expect(screen.queryByText('search_memory')).toBeNull();
    expect(screen.queryByText(tt('ui.hub.think_round', { n: 1 }))).toBeNull();
    // 管理者徽标照旧在 header
    expect(screen.getAllByText(tt('ui.hub.manager_badge'))).toHaveLength(1);

    // 展开：按轮分组（Round 1 / Round 2），chips 可见
    fireEvent.click(row);
    expect(screen.getByText(tt('ui.hub.think_round', { n: 1 }))).toBeInTheDocument();
    expect(screen.getByText(tt('ui.hub.think_round', { n: 2 }))).toBeInTheDocument();
    expect(screen.getByText('list_sessions')).toBeInTheDocument();
    expect(screen.getByText('search_memory')).toBeInTheDocument();

    // 再点收起
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.think_steps', { n: 3 }) }));
    expect(screen.queryByText(tt('ui.hub.think_round', { n: 1 }))).toBeNull();
    expect(screen.queryByText('search_memory')).toBeNull();
  });

  it('同轮相邻同名工具合并计数：search_memory ×3', async () => {
    const steps = Array.from({ length: 3 }, () => ({ tool: 'search_memory', round: 2 }));
    await renderWithThink(thinkMsg({ steps }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.think_steps', { n: 3 }) }));
    expect(screen.getByText('search_memory ×3')).toBeInTheDocument();
  });

  it('跨轮分组：round 1/2/3 交替出现三个轮次标题', async () => {
    const steps = [
      { tool: 'a_tool', round: 1 },
      { tool: 'b_tool', round: 2 },
      { tool: 'a_tool', round: 3 },
    ];
    await renderWithThink(thinkMsg({ steps }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.think_steps', { n: 3 }) }));
    expect(screen.getByText(tt('ui.hub.think_round', { n: 1 }))).toBeInTheDocument();
    expect(screen.getByText(tt('ui.hub.think_round', { n: 2 }))).toBeInTheDocument();
    expect(screen.getByText(tt('ui.hub.think_round', { n: 3 }))).toBeInTheDocument();
    // 同名工具跨轮不合并：第 1 / 第 3 轮各一枚 a_tool chip
    expect(screen.getAllByText('a_tool')).toHaveLength(2);
  });

  it('round 回跳（1→2→1）各自成组且不产生重复 React key', async () => {
    const steps = [
      { tool: 'a_tool', round: 1 },
      { tool: 'b_tool', round: 2 },
      { tool: 'c_tool', round: 1 },
    ];
    await renderWithThink(thinkMsg({ steps }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.think_steps', { n: 3 }) }));
    // 回跳的两个 round:1 组各自渲染（getAllByText 长度 2 即两组都在）
    expect(screen.getAllByText(tt('ui.hub.think_round', { n: 1 }))).toHaveLength(2);
    expect(screen.getByText(tt('ui.hub.think_round', { n: 2 }))).toBeInTheDocument();
  });

  it('无 steps 的旧 think 消息：markdown 渲染原文，无折叠行', async () => {
    await renderWithThink(thinkMsg({ id: 21, text: '旧思考正文', steps: null }));
    expect(screen.getByText('旧思考正文')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: tt('ui.hub.think_steps', { n: 1 }) })).toBeNull();
    expect(screen.queryByText(/×\d/)).toBeNull();
  });

  describe('抓取附件闭环', () => {
    const fireCapture = (over: Record<string, unknown>) => {
      if (!captureCb) throw new Error('onCaptureDone 未装配');
      act(() => captureCb!({ Kind: 'screenshot', Path: 'D:\\captures\\shot-1.png', ...over }));
    };

    it('capture:done 生成待发送 chip，PNG/GIF 各自 resource_link 块', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Kind: 'screenshot', Path: 'D:\\captures\\shot-1.png' });
      fireCapture({ Kind: 'gif', Path: 'D:\\captures\\rec-1.gif' });
      await waitFor(() => expect(screen.getAllByTestId('hub-capture-chip')).toHaveLength(2));

      useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '重构认证' })] });
      const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
      fireEvent.change(box, { target: { value: '@Claude Code#c1 看看' } });
      fireEvent.keyDown(box, { key: 'Enter' });
      await waitFor(() => expect(api.sendChatPromptBlocks).toHaveBeenCalledTimes(1));
      const [id, blocks] = api.sendChatPromptBlocks.mock.calls[0] as [string, Array<Record<string, unknown>>];
      expect(id).toBe('c1');
      expect(blocks[0]).toEqual({ Type: 'text', Text: '看看' });
      expect(blocks[1]).toEqual({
        Type: 'resource_link',
        URI: 'file:///D:/captures/shot-1.png',
        Name: 'shot-1.png',
        MimeType: 'image/png',
      });
      expect(blocks[2]).toEqual({
        Type: 'resource_link',
        URI: 'file:///D:/captures/rec-1.gif',
        Name: 'rec-1.gif',
        MimeType: 'image/gif',
      });
      // 发送成功清空 chips 与草稿
      await waitFor(() => expect(screen.queryAllByTestId('hub-capture-chip')).toHaveLength(0));
      expect((box as HTMLTextAreaElement).value).toBe('');
      // 未走纯文本发送
      expect(api.sendChatPrompt).not.toHaveBeenCalled();
    });

    it('有附件但无精确目标：提示选择目标，保留草稿与 chips，不调智能路由', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Path: 'D:\\captures\\shot-1.png' });
      useAppStore.setState({ chats: [chat({ ID: 'c1' })], lastAgentId: null });
      const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
      fireEvent.change(box, { target: { value: '看看这个' } });
      fireEvent.keyDown(box, { key: 'Enter' });
      await waitFor(() =>
        expect(useAppStore.getState().toasts.some((x) => x.title === tt('ui.hub.need_target_drag'))).toBe(true),
      );
      expect(api.hubSmartSend).not.toHaveBeenCalled();
      expect(api.hubPickTarget).not.toHaveBeenCalled();
      expect(api.sendChatPromptBlocks).not.toHaveBeenCalled();
      // 草稿与 chips 保留
      expect((box as HTMLTextAreaElement).value).toBe('看看这个');
      expect(screen.getAllByTestId('hub-capture-chip')).toHaveLength(1);
    });

    it('纯附件 + 精确目标：使用默认提示正文', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Kind: 'gif', Path: 'D:\\captures\\rec-1.gif' });
      useAppStore.setState({ chats: [chat({ ID: 'c1', ToolID: 'claude', Title: '重构认证' })] });
      const box = screen.getByPlaceholderText(tt('ui.hub.input_placeholder'));
      fireEvent.change(box, { target: { value: '@Claude Code#c1' } });
      fireEvent.keyDown(box, { key: 'Enter' });
      await waitFor(() => expect(api.sendChatPromptBlocks).toHaveBeenCalledTimes(1));
      const [, blocks] = api.sendChatPromptBlocks.mock.calls[0] as [string, Array<Record<string, unknown>>];
      expect(blocks[0]).toEqual({ Type: 'text', Text: tt('ui.hub.capture_default_prompt') });
    });

    it('最近结果条：预览调用 readCaptureData、定位调用 revealCapture', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Path: 'D:\\captures\\shot-1.png' });
      const previewBtn = await screen.findByTestId('hub-capture-preview');
      fireEvent.click(previewBtn);
      await waitFor(() => expect(api.readCaptureData).toHaveBeenCalledWith('D:\\captures\\shot-1.png'));
      // 关闭 lightbox 后回到面板
      fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.attachment_close') }));

      fireEvent.click(screen.getByTestId('hub-capture-reveal'));
      await waitFor(() => expect(api.revealCapture).toHaveBeenCalledWith('D:\\captures\\shot-1.png'));
    });

    it('最近结果条：点 × 后整条收起，不触碰磁盘文件', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Path: 'D:\captures\shot-1.png' });
      const bar = await screen.findByTestId('hub-capture-latest');
      expect(bar.textContent).toContain('shot-1.png');

      fireEvent.click(screen.getByTestId('hub-capture-dismiss'));
      await waitFor(() => expect(screen.queryByTestId('hub-capture-latest')).toBeNull());
      // 收起只是面板状态，不应触发任何抓取文件的后端调用
      expect(api.readCaptureData).not.toHaveBeenCalled();
      expect(api.revealCapture).not.toHaveBeenCalled();
    });

    it('空 Path 的 capture:done 被忽略，不生成 chip', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Path: '' });
      await act(async () => {});
      expect(screen.queryAllByTestId('hub-capture-chip')).toHaveLength(0);
    });

    it('同一路径重复抓取生成两个独立 chip，删一个不影响另一个', async () => {
      render(<AgentHubPanel />);
      fireCapture({ Path: 'D:\\captures\\shot-1.png' });
      fireCapture({ Path: 'D:\\captures\\shot-1.png' });
      await waitFor(() => expect(screen.getAllByTestId('hub-capture-chip')).toHaveLength(2));
      // chip 用本地唯一 id 作 key：删第一个只移除一个
      fireEvent.click(screen.getAllByRole('button', { name: tt('ui.hub.capture_remove') })[0]);
      await waitFor(() => expect(screen.getAllByTestId('hub-capture-chip')).toHaveLength(1));
    });
  });
});
