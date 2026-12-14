// 首页工作区卡片测试：按最后活动时间倒序（零值排最后，再按名称）/ 卡片信息（会话数、
// 相对时间、git 徽标、工具分布折叠）/ 点卡片选中项目、「打开项目页签」图标开页签 /
// 重新扫描的扫描状态机 /
// 项目表操作（新建、删除、回收站还原、projects:changed 刷新）。
// 「新建项目 / 回收站 / 重新扫描」按钮已内联到左列项目区顶部；分页栏有项目时常显。
// api 层整体打桩（vi.mock），与 App.test.tsx 同一套模式。
import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Home from './Home';
import type { Workspace } from '../lib/api';
import { useAppStore } from '../state/store';
import { tt } from '../test/i18n';

// 会话数走复数 key（en 规则 one/other），相对时间走 time.* 命名插值
const count = (n: number) =>
  tt(`ui.home.session_count_${n === 1 ? 'one' : 'other'}`).replace('{{count}}', String(n));
const lastActive = (rel: string) => tt('ui.home.last_active').replace('{{rel}}', rel);
const minutesAgoText = (n: number) =>
  tt(`time.minutes_ago_${n === 1 ? 'one' : 'other'}`).replace('{{count}}', String(n));

const mocks = vi.hoisted(() => ({
  getWorkspaces: vi.fn(),
  scanSessions: vi.fn(),
  onScanDone: vi.fn(),
  // Home 拉取 AgentHub 启用状态，默认启用（右列 Hub 正常渲染）
  getAgentHubSettings: vi.fn().mockResolvedValue({ enabled: true, heartbeat_minutes: 5, direct_patterns: null, default_tool: '', default_model: '', route_mode: '' }),
  onAgentHubChanged: vi.fn(),
  createProject: vi.fn(),
  addSSHProject: vi.fn(),
  listConnections: vi.fn(),
  listRemoteDir: vi.fn(),
  hideProject: vi.fn(),
  restoreProject: vi.fn(),
  getDeletedProjects: vi.fn(),
  onProjectsChanged: vi.fn(),
  listHubMessages: vi.fn().mockResolvedValue([]),
  listHubArchive: vi.fn().mockResolvedValue([]),
  loadHubArchive: vi.fn().mockResolvedValue([]),
  clearHubMessages: vi.fn().mockResolvedValue(undefined),
  // AgentHubPanel 被 Home 渲染，api mock 需补齐其工具能力拉取依赖
  getTools: vi.fn().mockResolvedValue([]),
  onToolsUpdated: vi.fn().mockImplementation(() => () => {}),
  onHubBusy: vi.fn(() => () => {}),
  onHubProgress: vi.fn(() => () => {}),
  // RequirementList 被 Home 渲染，api mock 需补齐其依赖
  listRequirements: vi.fn().mockResolvedValue([]),
  addRequirement: vi.fn(),
  updateRequirement: vi.fn(),
  deleteRequirement: vi.fn(),
  markRequirementDispatched: vi.fn(),
  onRequirementsChanged: vi.fn().mockImplementation(() => () => {}),
}));
vi.mock('../lib/api', () => ({
  ...mocks,
  // 抓取入口：这些用例不覆盖截图/录制，统一给「不支持」空实现。
  getCaptureSettings: async () => ({ Supported: false, State: 'idle' }),
  onCaptureStatus: () => () => {},
  onCaptureError: () => () => {},
  onCaptureDone: () => () => {},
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

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

// Go 侧零值时间：git 扫描发现但从未开过会话的工作区
const ZERO_TIME = '0001-01-01T00:00:00Z';

function ws(over: Partial<Workspace> & Pick<Workspace, 'Path' | 'Name'>): Workspace {
  return { LastUsed: '', SessionCount: 0, ToolCounts: {}, Source: 'sessions', ...over };
}

// 覆盖：正常时间 / 零值时间（git 来源）/ 空字符串时间（旧缓存缺字段）
const workspaces: Workspace[] = [
  ws({
    Path: 'D:\\proj-old',
    Name: 'proj-old',
    LastUsed: minutesAgo(600),
    SessionCount: 2,
    ToolCounts: { claude: 2 },
  }),
  ws({ Path: 'D:\\aaa-zero', Name: 'aaa-zero', LastUsed: ZERO_TIME, Source: 'git' }),
  ws({
    Path: 'D:\\proj-new',
    Name: 'proj-new',
    LastUsed: minutesAgo(5),
    SessionCount: 4,
    ToolCounts: { codex: 4, claude: 3, gemini: 2, codebuddy: 1 },
  }),
  ws({ Path: 'D:\\git-only', Name: 'git-only', LastUsed: '', Source: 'git' }),
];

let scanDoneCb: (payload: unknown) => void = () => {};
let hubChangedCb: (enabled?: boolean) => void = () => {};

// 整卡是一个 button，用 title=完整路径定位，避免与卡片内文案撞车
const card = (path: string) => screen.getByTitle(path);
// 卡片名称 span（truncate 单行截断）——用于断言排序
const cardOrder = () =>
  screen.getAllByRole('listitem').map((li) => li.querySelector('[data-testid="ws-name"]')?.textContent ?? '');

afterEach(cleanup);

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  mocks.onScanDone.mockImplementation((cb: typeof scanDoneCb) => {
    scanDoneCb = cb;
    return () => {};
  });
  mocks.getWorkspaces.mockResolvedValue(workspaces);
  mocks.scanSessions.mockResolvedValue(undefined);
  mocks.getAgentHubSettings.mockResolvedValue({
    enabled: true,
    heartbeat_minutes: 5,
    direct_patterns: null,
    default_tool: '',
    default_model: '',
    route_mode: '',
  });
  mocks.onProjectsChanged.mockImplementation(() => () => {});
  mocks.onAgentHubChanged.mockImplementation((cb: (enabled?: boolean) => void) => {
    hubChangedCb = cb;
    return () => {};
  });
  mocks.createProject.mockResolvedValue('');
  mocks.addSSHProject.mockResolvedValue('');
  mocks.listConnections.mockResolvedValue([]);
  mocks.listRemoteDir.mockResolvedValue({ dir: '/home/u', entries: [] });
  mocks.hideProject.mockResolvedValue(undefined);
  mocks.restoreProject.mockResolvedValue(undefined);
  mocks.getDeletedProjects.mockResolvedValue([]);
  useAppStore.setState({
    workspaces: [],
    openTabs: [],
    activeTabId: null,
    scanState: 'idle',
    terminals: [],
    toasts: [],
    unreachableWorkspaces: {},
    selectedProject: null,
  });
});

async function continueLocalCreate() {
  fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_project') }));
  // 对话框标题与按钮文案同为「New project」，用位置选项确认弹层已开
  expect(await screen.findByText(tt('ui.home.create_location'))).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_continue') }));
}

describe('Home', () => {
  it('首页渲染 Agent 汇总模块', () => {
    render(<Home />);
    expect(screen.getByText(tt('ui.hub.title'))).toBeTruthy();
  });

  it('AgentHub 默认折叠：面板隐藏、右列窄竖条可展开，左列铺满（flex-1）', () => {
    render(<Home />);
    expect(screen.getByTestId('hub-panel')).toHaveAttribute('hidden');
    expect(screen.getByTestId('hub-collapse-strip')).toBeInTheDocument();
    // 折叠态左列铺满剩余宽度，右列退化为窄竖条
    expect(screen.getByTestId('home-left-col').className).toContain('flex-1');
    expect(screen.getByTestId('home-right-col').className).toContain('w-9');
    // 折叠态不应出现面板头部的折叠按钮
    expect(screen.queryByRole('button', { name: tt('ui.hub.collapse_aria') })).toBeNull();
  });

  it('AgentHub 未启用：整列（折叠条+面板）不渲染', async () => {
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: false,
      heartbeat_minutes: 5,
      direct_patterns: null,
      default_tool: '',
      default_model: '',
      route_mode: '',
    });
    render(<Home />);
    await waitFor(() => expect(mocks.getAgentHubSettings).toHaveBeenCalled());
    expect(screen.queryByTestId('hub-panel')).toBeNull();
    expect(screen.queryByTestId('hub-collapse-strip')).toBeNull();
    expect(screen.queryByTestId('home-right-col')).toBeNull();
  });

  it('收到 agenthub:changed 后按最新设置实时隐藏，左列铺满', async () => {
    render(<Home />);
    await waitFor(() => expect(mocks.getAgentHubSettings).toHaveBeenCalled());
    expect(screen.getByTestId('home-right-col')).toBeInTheDocument();
    mocks.getAgentHubSettings.mockResolvedValue({
      enabled: false,
      heartbeat_minutes: 5,
      direct_patterns: null,
      default_tool: '',
      default_model: '',
      route_mode: '',
    });
    act(() => hubChangedCb());
    await waitFor(() => expect(screen.queryByTestId('home-right-col')).toBeNull());
    expect(screen.getByTestId('home-left-col').className).toContain('flex-1');
  });

  it('事件载荷 enabled=false 时直接隐藏，不依赖重读成功', async () => {
    render(<Home />);
    await waitFor(() => expect(mocks.getAgentHubSettings).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('home-right-col')).toBeInTheDocument();
    act(() => hubChangedCb(false));
    await waitFor(() => expect(screen.queryByTestId('home-right-col')).toBeNull());
    expect(mocks.getAgentHubSettings).toHaveBeenCalledTimes(1);
  });

  it('折叠状态记忆：localStorage 为 0 时默认展开，为非法值回落默认折叠', () => {
    localStorage.setItem('kshell.hub.collapsed', '0');
    const { unmount } = render(<Home />);
    expect(screen.getByTestId('hub-panel')).not.toHaveAttribute('hidden');
    expect(screen.queryByTestId('hub-collapse-strip')).toBeNull();
    unmount();

    localStorage.setItem('kshell.hub.collapsed', 'bogus');
    render(<Home />);
    expect(screen.getByTestId('hub-collapse-strip')).toBeInTheDocument();
  });

  it('展开/折叠切换：布局换档并持久化最新状态', () => {
    render(<Home />);
    // 展开：面板可见、左列回到 2/5、持久化 0
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.expand_aria') }));
    expect(screen.getByTestId('hub-panel')).not.toHaveAttribute('hidden');
    expect(screen.getByTestId('home-left-col').className).toContain('w-2/5');
    expect(localStorage.getItem('kshell.hub.collapsed')).toBe('0');

    // 再折叠：竖条回归、持久化 1
    fireEvent.click(screen.getByRole('button', { name: tt('ui.hub.collapse_aria') }));
    expect(screen.getByTestId('hub-panel')).toHaveAttribute('hidden');
    expect(screen.getByTestId('hub-collapse-strip')).toBeInTheDocument();
    expect(localStorage.getItem('kshell.hub.collapsed')).toBe('1');
  });

  it('按最后活动时间倒序渲染，零值/空值的时间排最后（再按名称）', async () => {
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    // proj-new(5 分钟) → proj-old(10 小时) → aaa-zero/git-only（未使用过，按名称排）
    expect(cardOrder()).toEqual(['proj-new', 'proj-old', 'aaa-zero', 'git-only']);
  });

  it('卡片显示会话数与最后活动相对时间；git 徽标只在 git 来源出现', async () => {
    render(<Home />);
    const fresh = await screen.findByTitle('D:\\proj-new');

    expect(within(fresh).getByText(count(4))).toBeInTheDocument();
    expect(within(fresh).getByText(lastActive(minutesAgoText(5)))).toBeInTheDocument();
    expect(within(fresh).queryByText('git')).toBeNull();

    const gitOnly = card('D:\\git-only');
    expect(within(gitOnly).getByText('git')).toBeInTheDocument();
    expect(within(gitOnly).getByText(count(0))).toBeInTheDocument();
    expect(within(gitOnly).getByText(tt('ui.home.never_used'))).toBeInTheDocument();
    const lastActivePrefix = tt('ui.home.last_active').split('{{')[0];
    expect(within(gitOnly).queryByText((c) => c.includes(lastActivePrefix))).toBeNull();
  });

  it('会话数单数 n=1 走复数 _one 分支（"1 session"）', async () => {
    mocks.getWorkspaces.mockResolvedValue([
      ws({ Path: 'D:\\one', Name: 'one', LastUsed: minutesAgo(5), SessionCount: 1, ToolCounts: { claude: 1 } }),
    ]);
    render(<Home />);
    const one = await screen.findByTitle('D:\\one');
    expect(within(one).getByText(count(1))).toBeInTheDocument();
  });

  it('点击卡片选中项目（store + localStorage），再点同一卡片取消；不直接开页签', async () => {
    render(<Home />);
    const fresh = await screen.findByTitle('D:\\proj-new');
    expect(fresh.tagName).toBe('BUTTON');

    fireEvent.click(fresh);
    expect(useAppStore.getState().selectedProject).toBe('D:\\proj-new');
    expect(localStorage.getItem('kshell.home.selectedProject')).toBe('D:\\proj-new');
    expect(useAppStore.getState().openTabs).toHaveLength(0);
    // 选中样式：border-primary ring-2 ring-primary/40
    expect(fresh.className).toContain('ring-2');

    fireEvent.click(fresh);
    expect(useAppStore.getState().selectedProject).toBeNull();
    expect(localStorage.getItem('kshell.home.selectedProject')).toBeNull();
    expect(fresh.className).not.toContain('ring-2');
  });

  it('点击另一张卡片切换选中；点「打开项目页签」图标才开页签且不影响选中态', async () => {
    render(<Home />);
    const fresh = await screen.findByTitle('D:\\proj-new');

    fireEvent.click(fresh);
    fireEvent.click(card('D:\\proj-old'));
    expect(useAppStore.getState().selectedProject).toBe('D:\\proj-old');

    // 图标按钮是卡片 button 的兄弟节点，定位到所在 li 内点击
    const li = fresh.closest('li')!;
    fireEvent.click(within(li).getByLabelText(tt('ui.home.open_project')));
    expect(useAppStore.getState().openTabs).toEqual([{ id: 'D:\\proj-new', name: 'proj-new' }]);
    expect(useAppStore.getState().activeTabId).toBe('D:\\proj-new');
    // 开页签不得动选中态
    expect(useAppStore.getState().selectedProject).toBe('D:\\proj-old');
  });

  it('selectedProject 不在工作区列表时自动清除（含大小写差异外的路径）；在列表则保留', async () => {
    useAppStore.setState({ selectedProject: 'D:\\gone' });
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    await waitFor(() => expect(useAppStore.getState().selectedProject).toBeNull());

    // 大小写不同的同一路径视为在列表（复用 sameWorkspacePath 归一化）
    useAppStore.getState().setSelectedProject('d:\\proj-new');
    await waitFor(() => expect(useAppStore.getState().selectedProject).toBe('d:\\proj-new'));
  });

  it('扫描中「重新扫描」按钮禁用并显示「扫描中…」，scan:done 后恢复可再扫', async () => {
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    expect(mocks.scanSessions).toHaveBeenCalledTimes(1);
    expect(useAppStore.getState().scanState).toBe('scanning');
    expect(screen.getByRole('button', { name: tt('ui.home.scanning') })).toBeDisabled();
    expect(screen.queryByRole('button', { name: tt('ui.home.rescan') })).toBeNull();

    await act(async () => {
      scanDoneCb({});
    });
    expect(useAppStore.getState().scanState).toBe('done');
    expect(screen.queryByRole('button', { name: tt('ui.home.scanning') })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.rescan') }));
    expect(mocks.scanSessions).toHaveBeenCalledTimes(2);
    expect(useAppStore.getState().scanState).toBe('scanning');
  });

  it('工具分布最多 3 个，其余折叠成 +N', async () => {
    render(<Home />);
    const fresh = await screen.findByTitle('D:\\proj-new');

    expect(within(fresh).getByText('Codex')).toBeInTheDocument();
    expect(within(fresh).getByText('Claude')).toBeInTheDocument();
    expect(within(fresh).getByText('Gemini')).toBeInTheDocument();
    expect(within(fresh).queryByText('CodeBuddy')).toBeNull(); // 第 4 个被折叠
    expect(within(fresh).getByText('+1')).toBeInTheDocument();

    // 只有一个工具的工作区不出现 +N
    const old = card('D:\\proj-old');
    expect(within(old).getByText('Claude')).toBeInTheDocument();
    expect(within(old).queryByText(/^\+\d+$/)).toBeNull();
  });

  it('空态：扫描未完成用骨架屏占位，scan:done 后仍为空才显示「未发现工作区」', async () => {
    mocks.getWorkspaces.mockResolvedValue([]);
    useAppStore.setState({ scanState: 'idle' });
    const { container } = render(<Home />);

    expect(container.querySelectorAll('.animate-pulse').length).toBeGreaterThan(0);
    expect(screen.queryByText(tt('ui.home.empty'))).toBeNull();

    await act(async () => {
      scanDoneCb({});
    });
    expect(await screen.findByText(tt('ui.home.empty'))).toBeInTheDocument();
    expect(screen.getByText(count(0))).toBeInTheDocument();
  });

  it('新建项目：先出对话框，本地继续后调绑定、提示并刷新列表', async () => {
    mocks.createProject.mockResolvedValue('D:\\new-proj');
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    const before = mocks.getWorkspaces.mock.calls.length;

    await continueLocalCreate();

    await waitFor(() => expect(mocks.createProject).toHaveBeenCalledTimes(1));
    expect(
      useAppStore.getState().toasts.some((t) => t.title === tt('ui.home.added').replace('{{name}}', 'new-proj')),
    ).toBe(true);
    await waitFor(() => expect(mocks.getWorkspaces.mock.calls.length).toBeGreaterThan(before));
  });

  it('新建项目取消目录选择（返回空串）：不提示、不刷新', async () => {
    mocks.createProject.mockResolvedValue('');
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    const before = mocks.getWorkspaces.mock.calls.length;

    await continueLocalCreate();

    await waitFor(() => expect(mocks.createProject).toHaveBeenCalledTimes(1));
    expect(useAppStore.getState().toasts).toHaveLength(0);
    expect(mocks.getWorkspaces.mock.calls.length).toBe(before);
  });

  it('新建远程：无连接时引导去设置，不打开目录浏览', async () => {
    mocks.listConnections.mockResolvedValue([]);
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_project') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_remote') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_continue') }));

    expect(await screen.findByText(tt('ui.home.create_no_connections'))).toBeInTheDocument();
    expect(mocks.listRemoteDir).not.toHaveBeenCalled();
    expect(screen.queryByTestId('remote-dir-picker')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_go_settings') }));
    expect(useAppStore.getState().activeTabId).toBe('kshell:settings');
  });

  it('新建远程：选连接后浏览并登记', async () => {
    mocks.listConnections.mockResolvedValue([
      { ID: 'c1', Name: '测试机', Host: '10.0.0.8', User: 'root', Port: 22, IdentityFile: '', Password: '', Workspace: '', Source: 'manual', SourceFile: '', Verified: false },
    ]);
    mocks.listRemoteDir.mockResolvedValue({
      dir: '/home/u/proj',
      entries: [],
    });
    mocks.addSSHProject.mockResolvedValue('ssh://c1/home/u/proj');
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    const before = mocks.getWorkspaces.mock.calls.length;

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_project') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_remote') }));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_continue') }));

    expect(await screen.findByText(tt('ui.home.create_pick_connection'))).toBeInTheDocument();
    // 再点继续进入浏览（同文案的第二个 continue）
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.create_continue') }));

    expect(await screen.findByTestId('remote-dir-picker')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.remote_use_dir') }));

    await waitFor(() => expect(mocks.addSSHProject).toHaveBeenCalledWith('c1', '/home/u/proj'));
    expect(
      useAppStore.getState().toasts.some((t) => t.title === tt('ui.home.added').replace('{{name}}', 'proj')),
    ).toBe(true);
    await waitFor(() => expect(mocks.getWorkspaces.mock.calls.length).toBeGreaterThan(before));
  });

  it('ssh 工作区卡片显示远程徽章与连接名副标题', async () => {
    mocks.getWorkspaces.mockResolvedValue([
      ws({
        Path: 'ssh://c1/home/u/proj',
        Name: 'proj',
        Kind: 'ssh',
        ConnID: 'c1',
        ConnName: '测试机',
        RemotePath: '/home/u/proj',
        Source: 'manual',
        LastUsed: minutesAgo(5),
        SessionCount: 0,
      }),
    ]);
    render(<Home />);
    const cardEl = await screen.findByTitle(
      tt('ui.home.remote_subtitle').replace('{{conn}}', '测试机').replace('{{path}}', '/home/u/proj'),
    );
    expect(within(cardEl).getByText(tt('ui.home.remote_badge'))).toBeInTheDocument();
    expect(within(cardEl).queryByText(tt('ui.home.source_manual'))).toBeNull();
    expect(within(cardEl).queryByText(tt('ui.home.remote_unreachable'))).toBeNull();
  });

  it('ssh 工作区不可达时卡片显示不可达徽章，仍可点击打开', async () => {
    const ref = 'ssh://c1/home/u/down';
    mocks.getWorkspaces.mockResolvedValue([
      ws({
        Path: ref,
        Name: 'down',
        Kind: 'ssh',
        ConnID: 'c1',
        ConnName: '测试机',
        RemotePath: '/home/u/down',
        Source: 'manual',
        LastUsed: minutesAgo(5),
        SessionCount: 0,
      }),
    ]);
    useAppStore.setState({ unreachableWorkspaces: { [ref]: true } });
    render(<Home />);
    const cardEl = await screen.findByTitle(
      tt('ui.home.remote_subtitle').replace('{{conn}}', '测试机').replace('{{path}}', '/home/u/down'),
    );
    expect(within(cardEl).getByText(tt('ui.home.remote_badge'))).toBeInTheDocument();
    expect(within(cardEl).getByText(tt('ui.home.remote_unreachable'))).toBeInTheDocument();
    // 点击卡片只选中；经 hover 图标按钮才真正打开页签
    fireEvent.click(cardEl);
    expect(useAppStore.getState().selectedProject).toBe(ref);
    const li = cardEl.closest('li')!;
    fireEvent.click(within(li).getByLabelText(tt('ui.home.open_project')));
    expect(useAppStore.getState().activeTabId).toBe(ref);
  });

  it('删除项目：卡片删除按钮调绑定并提示可从回收站还原', async () => {
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    fireEvent.click(screen.getByLabelText(tt('ui.home.delete_project').replace('{{name}}', 'proj-new')));

    await waitFor(() => expect(mocks.hideProject).toHaveBeenCalledWith('D:\\proj-new'));
    expect(
      useAppStore.getState().toasts.some((t) => t.title === tt('ui.home.deleted').replace('{{name}}', 'proj-new')),
    ).toBe(true);
  });

  it('回收站：列出已删除项目，点还原调绑定并提示', async () => {
    mocks.getDeletedProjects.mockResolvedValue([
      { path: 'D:\\gone', name: 'gone', at: minutesAgo(30), exists: true },
      { path: 'D:\\lost', name: 'lost', at: minutesAgo(5), exists: false },
    ]);
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    const binButton = await screen.findByRole('button', {
      name: (n) => n.startsWith(tt('ui.home.recycle_bin')),
    });
    await waitFor(() => expect(binButton).toBeEnabled());
    expect(binButton.textContent).toContain('(2)');

    fireEvent.click(binButton);
    expect(await screen.findByText('D:\\gone')).toBeInTheDocument();
    expect(screen.getByText(tt('ui.home.dir_missing'))).toBeInTheDocument();

    // 「还原」按钮每行一个：点第一条（gone）
    fireEvent.click(screen.getAllByRole('button', { name: tt('ui.home.restore') })[0]);

    await waitFor(() => expect(mocks.restoreProject).toHaveBeenCalledWith('D:\\gone'));
    expect(useAppStore.getState().toasts.some((t) => t.title === tt('ui.home.restored').replace('{{name}}', 'gone'))).toBe(true);
  });

  it('projects:changed 事件：重拉工作区与回收站列表', async () => {
    let projectsCb: (() => void) | undefined;
    mocks.onProjectsChanged.mockImplementation((cb: () => void) => {
      projectsCb = cb;
      return () => {};
    });
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    const wsCalls = mocks.getWorkspaces.mock.calls.length;
    const delCalls = mocks.getDeletedProjects.mock.calls.length;

    await act(async () => {
      projectsCb?.();
    });

    await waitFor(() => {
      expect(mocks.getWorkspaces.mock.calls.length).toBeGreaterThan(wsCalls);
      expect(mocks.getDeletedProjects.mock.calls.length).toBeGreaterThan(delCalls);
    });
  });

  it('首页检索：按名称/路径大小写不敏感过滤，无命中显示空态，清空恢复', async () => {
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');

    const input = screen.getByTestId('home-filter');
    // 按名称大小写不敏感命中
    fireEvent.change(input, { target: { value: 'PROJ' } });
    expect(cardOrder()).toEqual(['proj-new', 'proj-old']);
    // 按路径命中
    fireEvent.change(input, { target: { value: 'git-only' } });
    expect(cardOrder()).toEqual(['git-only']);
    // 无命中
    fireEvent.change(input, { target: { value: '不存在的关键词' } });
    expect(screen.getByText(tt('ui.home.filter_empty'))).toBeInTheDocument();
    // 清空恢复全部
    fireEvent.change(input, { target: { value: '' } });
    expect(cardOrder()).toEqual(['proj-new', 'proj-old', 'aaa-zero', 'git-only']);
  });

  // ---- 分页（PAGE_SIZE=9）----

  // 生成 n 个工作区，名字 p01..pNN（字母序稳定），LastUsed 同时间避免排序干扰
  function manyWorkspaces(n: number): Workspace[] {
    return Array.from({ length: n }, (_, i) =>
      ws({
        Path: `D:\\p${String(i + 1).padStart(2, '0')}`,
        Name: `p${String(i + 1).padStart(2, '0')}`,
        LastUsed: minutesAgo(10),
      }),
    );
  }

  it('分页：>9 张只渲染 9 张并出现分页栏，点下一页出新卡片', async () => {
    mocks.getWorkspaces.mockResolvedValue(manyWorkspaces(12));
    render(<Home />);
    await screen.findByTitle('D:\\p01');

    await waitFor(() => expect(screen.getAllByTestId('ws-name')).toHaveLength(9));
    expect(screen.getByText(tt('ui.home.page_indicator').replace('{{page}}', '1').replace('{{total}}', '2')));

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.page_next') }));

    await waitFor(() => expect(screen.getByTitle('D:\\p10')).toBeInTheDocument());
    expect(screen.queryByTitle('D:\\p01')).toBeNull();
    await waitFor(() => expect(screen.getAllByTestId('ws-name')).toHaveLength(3)); // 第 2 页只剩 3 张
    expect(screen.getByText(tt('ui.home.page_indicator').replace('{{page}}', '2').replace('{{total}}', '2')));
  });

  it('分页：≤9 张分页栏仍显示（1/1，按钮禁用）', async () => {
    render(<Home />); // 默认 4 张
    await screen.findByTitle('D:\\proj-new');
    expect(screen.getByText(tt('ui.home.page_indicator').replace('{{page}}', '1').replace('{{total}}', '1')));
    expect(screen.getByRole('button', { name: tt('ui.home.page_prev') })).toBeDisabled();
    expect(screen.getByRole('button', { name: tt('ui.home.page_next') })).toBeDisabled();
  });

  it('分页：空态与检索无命中时不显示分页栏', async () => {
    mocks.getWorkspaces.mockResolvedValue([]);
    useAppStore.setState({ scanState: 'idle' });
    const { unmount } = render(<Home />);
    await act(async () => {
      scanDoneCb({});
    });
    expect(await screen.findByText(tt('ui.home.empty'))).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: tt('ui.home.page_next') })).toBeNull();
    unmount();

    // 有项目但检索无命中也不显示
    mocks.getWorkspaces.mockResolvedValue(workspaces);
    useAppStore.setState({ scanState: 'done', workspaces });
    render(<Home />);
    await screen.findByTitle('D:\\proj-new');
    fireEvent.change(screen.getByTestId('home-filter'), { target: { value: '不存在的关键词' } });
    expect(screen.getByText(tt('ui.home.filter_empty'))).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: tt('ui.home.page_next') })).toBeNull();
  });

  it('分页：检索过滤后回到第 1 页', async () => {
    mocks.getWorkspaces.mockResolvedValue(manyWorkspaces(12));
    render(<Home />);
    await screen.findByTitle('D:\\p01');

    fireEvent.click(screen.getByRole('button', { name: tt('ui.home.page_next') }));
    expect(screen.getByTitle('D:\\p10')).toBeInTheDocument();

    fireEvent.change(screen.getByTestId('home-filter'), { target: { value: 'p01' } });
    expect(screen.getByTitle('D:\\p01')).toBeInTheDocument();
    expect(screen.getAllByTestId('ws-name')).toHaveLength(1);
  });
});
