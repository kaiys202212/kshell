// 工作区页签测试：中心区页签标题的文件拖入（DRAG_MIME）——
// 终端页签：先切页签再把带引号路径写入终端；已退出终端只切页签不写入；
// 聊天页签：先切页签再经 chatInputRegistry 投递到输入框草稿。
// api 层整体打桩（vi.mock），与 App.test.tsx 同一套模式；重子组件替换为轻桩。
import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import WorkspaceTabView from './WorkspaceTab';
import { encodeTerminalInput } from '../lib/base64';
import { registerChatInput, unregisterChatInput } from '../lib/chatInputRegistry';
import { DRAG_MIME } from '../lib/dragPath';
import { OPEN_FILE_EVENT } from '../lib/openHref';
import { useAppStore } from '../state/store';
import { tt } from '../test/i18n';
import type { ChatInfo, TerminalInfo } from '../lib/api';

const mocks = vi.hoisted(() => ({
  closeChat: vi.fn(),
  closeTerminal: vi.fn(),
  getTools: vi.fn(),
  gitSCM: vi.fn(),
  isSSHWorkspaceRef: (p: string) => typeof p === 'string' && p.startsWith('ssh://'),
  listTerminals: vi.fn(),
  listChats: vi.fn(),
  restoreSession: vi.fn(),
  archiveSession: vi.fn(),
  onScanDone: vi.fn(),
  onToolsUpdated: vi.fn(),
  onHubBusy: vi.fn(() => () => {}),
  openSession: vi.fn(),
  openShellTerminal: vi.fn(),
  openSSHTerminal: vi.fn(),
  openWorkspace: vi.fn(),
  openWorkspaceACP: vi.fn(),
  scanSessions: vi.fn(),
  writeTerminal: vi.fn(),
}));
vi.mock('../lib/api', () => mocks);

// 重子组件替换为轻桩：本文件只验证页签条行为，xterm/文件树等由各自测试覆盖
vi.mock('../components/TerminalView', () => ({
  default: ({ term, active }: { term: TerminalInfo; active: boolean }) => (
    <div data-testid={`terminal-${term.ID}`} data-active={String(active)} />
  ),
}));
vi.mock('../components/ChatView', () => ({
  default: ({ chat, active, onOpenDiff }: { chat: ChatInfo; active: boolean; onOpenDiff?: (p: string) => void }) => (
    <div data-testid={`chat-${chat.ID}`} data-active={String(active)}>
      <button type="button" data-testid="chat-open-diff" onClick={() => onOpenDiff?.('src/a.ts')}>
        open-diff
      </button>
      <button type="button" data-testid="chat-open-nested-diff" onClick={() => onOpenDiff?.('packages/app/src/a.ts')}>
        open-nested-diff
      </button>
    </div>
  ),
}));
vi.mock('../components/FileTree', () => ({ default: () => <div data-testid="file-tree" /> }));
vi.mock('../components/FileTabsPane', () => ({
  default: ({ state }: { state: { activePath: string | null } }) => (
    <div data-testid="file-tabs-pane" data-active={state.activePath ?? ''} />
  ),
}));
vi.mock('../components/PreviewToolPane', () => ({
  default: ({ subTab }: { subTab: string }) => (
    <div data-testid="preview-tool-pane" data-sub={subTab} />
  ),
}));
vi.mock('../components/SshPanel', () => ({
  default: ({
    onOpenRemote,
  }: {
    onOpenRemote?: (c: {
      ID: string;
      Name: string;
      Host: string;
      User: string;
      Port: number;
      IdentityFile: string;
      Password: string;
      Workspace: string;
      Source: string;
      SourceFile: string;
      Verified: boolean;
    }) => void;
  }) => (
    <div data-testid="ssh-panel">
      <button
        type="button"
        data-testid="ssh-open-other-project"
        onClick={() =>
          onOpenRemote?.({
            ID: 'c-other',
            Name: '其他项目机',
            Host: '10.0.0.9',
            User: 'ops',
            Port: 22,
            IdentityFile: '',
            Password: '',
            Workspace: 'D:\\proj-b',
            Source: 'manual',
            SourceFile: '',
            Verified: false,
          })
        }
      >
        open-other
      </button>
    </div>
  ),
}));
vi.mock('../components/ActiveTerminalsPanel', () => ({
  default: () => <div data-testid="active-terminals-panel" />,
}));
vi.mock('../components/GitPanel', () => ({ default: () => <div data-testid="git-panel" /> }));
vi.mock('../components/SessionList', () => ({
  // 轻桩：暴露 onActivate 触发入口与 activatingSessionID 透传值（恢复 pending 反馈）
  default: (p: {
    showArchived?: boolean;
    activatingSessionID?: string | null;
    onActivate?: (s: { ID: string; ToolID: string; Path: string }) => void;
  }) => (
    <div
      data-testid="session-list"
      data-show-archived={String(!!p.showArchived)}
      data-activating={p.activatingSessionID ?? ''}
    >
      <button
        type="button"
        data-testid="session-list-activate"
        onClick={() => p.onActivate?.({ ID: 's1', ToolID: 'claude', Path: 'p1' })}
      >
        activate
      </button>
    </div>
  ),
}));
vi.mock('../components/NewSessionMenu', () => ({ default: () => <div /> }));
vi.mock('../components/ResizeHandle', () => ({
  // 暴露 side/variant 供布局断言；真实拖动方向由 ResizeHandle.test.tsx 覆盖
  default: (props: { side: 'left' | 'right'; label: string; variant?: string; width: number }) => (
    <div
      role="separator"
      aria-label={props.label}
      data-side={props.side}
      data-variant={props.variant ?? 'default'}
      data-width={props.width}
    />
  ),
}));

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

afterEach(cleanup);

beforeEach(() => {
  vi.clearAllMocks();
  mocks.getTools.mockResolvedValue([]);
  mocks.listTerminals.mockResolvedValue([]);
  mocks.listChats.mockResolvedValue([]);
  mocks.restoreSession.mockResolvedValue(undefined);
  mocks.archiveSession.mockResolvedValue(undefined);
  mocks.onScanDone.mockImplementation(() => () => {});
  mocks.onToolsUpdated.mockImplementation(() => () => {});
  mocks.scanSessions.mockResolvedValue(undefined);
  mocks.openSession.mockResolvedValue({});
  mocks.openWorkspace.mockResolvedValue({});
  mocks.closeTerminal.mockResolvedValue(undefined);
  mocks.closeChat.mockResolvedValue(undefined);
  mocks.writeTerminal.mockResolvedValue(undefined);
  mocks.gitSCM.mockResolvedValue({ IsRepo: true, RepoRel: '', Repos: [] });
  useAppStore.setState({
    terminals: [term],
    chats: [chat],
    chatPermissions: {},
    terminalBusy: {},
    layout: { session: 288, files: 300, center: 480 },
    sidebarSide: 'sessions-left',
    layoutMode: 'tabs',
  });
});

// 模拟往页签标题 div 拖入文件（页签 div 是标题按钮的父级 div.group）
function dropFile(el: Element, path: string) {
  fireEvent.drop(el, {
    dataTransfer: {
      types: [DRAG_MIME],
      getData: (mime: string) => (mime === DRAG_MIME ? path : ''),
    },
  });
}

describe('WorkspaceTabView 页签标题', () => {
  it('新建会话按钮后的归档勾选切换列表', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const box = screen.getByRole('checkbox', { name: tt('ui.workspace.show_archived_aria') });
    expect(screen.getByTestId('session-list')).toHaveAttribute('data-show-archived', 'false');
    fireEvent.click(box);
    expect(screen.getByTestId('session-list')).toHaveAttribute('data-show-archived', 'true');
  });

  it('中心区页签标题剥掉 Cursor 的 <timestamp>Sunday… 包装，只留正文', () => {
    useAppStore.setState({
      terminals: [
        {
          ...term,
          Title:
            '<timestamp>Sunday, Oct 4, 2026, 11:44 AM (UTC+8)</timestamp>\n<user_query>\n几个 bug 需要修复下\n</user_query>',
        },
      ],
      chats: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByRole('tab', { name: '几个 bug 需要修复下' })).toBeInTheDocument();
    expect(screen.queryByText(/Sunday/i)).not.toBeInTheDocument();
  });
});

describe('WorkspaceTabView 页签拖入', () => {
  it('拖文件到终端页签标题：先切页签，再把带引号路径写入终端', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('false');

    const tab = screen.getByText('修登录页').closest('div.group')!;
    dropFile(tab, 'C:\\f.txt');

    // 先切页签：终端面板变为激活
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('true');
    expect(mocks.writeTerminal).toHaveBeenCalledTimes(1);
    expect(mocks.writeTerminal).toHaveBeenCalledWith('t1', encodeTerminalInput('C:\\f.txt'));
  });

  it('拖文件到已退出的终端页签：只切页签，不写入', () => {
    useAppStore.setState({ terminals: [{ ...term, Status: 'exited' }] });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);

    const tab = screen.getByText('修登录页').closest('div.group')!;
    dropFile(tab, 'C:\\f.txt');

    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('true');
    expect(mocks.writeTerminal).not.toHaveBeenCalled();
  });

  it('拖文件到聊天页签标题：先切页签，再投递到输入框草稿', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByTestId('chat-c1').getAttribute('data-active')).toBe('false');

    const appended: string[] = [];
    registerChatInput('c1', { append: (text) => appended.push(text) });
    try {
      const tab = screen.getByText('新会话').closest('div.group')!;
      dropFile(tab, 'C:\\my file.txt');

      expect(screen.getByTestId('chat-c1').getAttribute('data-active')).toBe('true');
      expect(appended).toEqual(['"C:\\my file.txt"']); // 含空格路径被加引号
    } finally {
      unregisterChatInput('c1');
    }
  });
});

describe('WorkspaceTabView agent 活动图标', () => {
  it('chat Status=running 时页签出现「执行中」', () => {
    useAppStore.setState({ chats: [{ ...chat, Status: 'running' }], terminals: [] });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByLabelText(tt('ui.agent_activity.running'))).toBeInTheDocument();
  });

  it('chatPermissions 存在时页签出现「待用户确认」', () => {
    useAppStore.setState({
      chats: [{ ...chat, Status: 'running' }],
      terminals: [],
      chatPermissions: {
        c1: {
          RequestID: 'r1',
          SessionID: 's1',
          ToolCall: { ToolCallID: 'tc1' },
          Options: [{ OptionID: 'allow', Name: '允许', Kind: 'allow_once' }],
        },
      },
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByLabelText(tt('ui.agent_activity.awaiting'))).toBeInTheDocument();
    expect(screen.queryByLabelText(tt('ui.agent_activity.running'))).not.toBeInTheDocument();
  });

  it('chat Status=ready 时页签出现「等待用户」', () => {
    useAppStore.setState({
      chats: [{ ...chat, Status: 'ready' }],
      terminals: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByLabelText(tt('ui.agent_activity.waiting'))).toBeInTheDocument();
  });

  it('从聊天页签切到文件后不改 Status', () => {
    useAppStore.setState({
      chats: [{ ...chat, Status: 'ready' }],
      terminals: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);

    fireEvent.click(screen.getByRole('tab', { name: '新会话' }));
    fireEvent.click(screen.getByRole('tab', { name: tt('ui.workspace.files_tab') }));
    expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('ready');
  });

  it('会话预览钉在最左，文件与终端钉在最右；shell/ssh 不进左侧 agent 页签', () => {
    useAppStore.setState({
      terminals: [
        term,
        {
          ...term,
          ID: 'sh1',
          Kind: 'shell',
          Title: '终端',
          ToolID: '',
          SessionID: '',
        },
      ],
      chats: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const tablist = screen.getByRole('tablist', { name: tt('ui.workspace.center_tabs_aria') });
    const tabs = tablist.querySelectorAll('[role="tab"]');
    const labels = [...tabs].map((t) => t.getAttribute('aria-label') || t.textContent);
    expect(labels[0]).toMatch(tt('ui.workspace.session_preview'));
    expect(labels.at(-2)).toMatch(tt('ui.workspace.files_tab'));
    expect(labels.at(-1)).toMatch(tt('ui.workspace.terminals_tab'));
    expect(screen.getByTestId('preview-tool-pane')).toBeInTheDocument();
    expect(screen.getByTestId('file-tabs-pane')).toBeInTheDocument();
  });

  it('连续切换聊天页签时 Status 保持不变', () => {
    const chat2: ChatInfo = { ...chat, ID: 'c2', Title: '会话二' };
    useAppStore.setState({
      chats: [{ ...chat, Status: 'ready' }, { ...chat2, Status: 'ready' }],
      terminals: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);

    fireEvent.click(screen.getByRole('tab', { name: '新会话' }));
    fireEvent.click(screen.getByRole('tab', { name: '会话二' }));

    const statuses = useAppStore.getState().chats.map((c) => c.Status);
    expect(statuses).toEqual(['ready', 'ready']);
    expect(screen.getAllByLabelText(tt('ui.agent_activity.waiting'))).toHaveLength(2);
  });

  it('右栏有 Git 页签', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('button', { name: 'Git' }));
    expect(screen.getByTestId('git-panel')).toBeInTheDocument();
  });

  it('右栏 SSH 后有 Terminal 页签', () => {
    const ws = 'D:\\proj-a';
    render(<WorkspaceTabView tab={{ id: ws, name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.workspace.active_terminals_tab') }));
    expect(screen.getByTestId('active-terminals-panel')).toBeInTheDocument();
    expect(screen.getByTestId('ssh-panel')).toBeInTheDocument();
  });

  it('打开绑定其他未打开项目的 SSH：先开项目页签再聚焦远程终端', async () => {
    const { act } = await import('@testing-library/react');
    mocks.openSSHTerminal.mockResolvedValue({
      ID: 'ssh-term-1',
      Key: 'ssh:c-other:1',
      Kind: 'ssh',
      ConnID: 'c-other',
      SessionID: '',
      Workspace: 'D:\\proj-b',
      Title: '其他项目机',
      ToolID: '',
      Status: 'running',
      ExitCode: 0,
      Cols: 80,
      Rows: 24,
    });
    useAppStore.setState({
      workspaces: [
        {
          Path: 'D:\\proj-a',
          Name: 'proj-a',
          LastUsed: '',
          SessionCount: 0,
          ToolCounts: {},
          Source: 'manual',
        },
        {
          Path: 'D:\\proj-b',
          Name: 'proj-b',
          LastUsed: '',
          SessionCount: 0,
          ToolCounts: {},
          Source: 'manual',
        },
      ],
      openTabs: [{ id: 'D:\\proj-a', name: 'proj-a' }],
      activeTabId: 'D:\\proj-a',
      focusTermKey: null,
      terminals: [],
      chats: [],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('button', { name: 'SSH' }));
    await act(async () => {
      fireEvent.click(screen.getByTestId('ssh-open-other-project'));
    });
    expect(mocks.openSSHTerminal).toHaveBeenCalledWith('c-other', 80, 24);
    const st = useAppStore.getState();
    expect(st.openTabs.some((t) => t.id === 'D:\\proj-b')).toBe(true);
    expect(st.activeTabId).toBe('D:\\proj-b');
    expect(st.terminals.some((t) => t.ID === 'ssh-term-1')).toBe(true);
    expect(st.focusTermKey?.termKey).toBe('ssh:c-other:1');
  });

  it('focusTermKey 命中 shell 时切到中心区终端页签并选中子页签', () => {
    const ws = 'D:\\proj-a';
    useAppStore.setState({
      terminals: [
        {
          ...term,
          ID: 'sh1',
          Key: 'shell:1',
          Kind: 'shell',
          Title: '本地 shell',
          ToolID: '',
          SessionID: '',
          Workspace: ws,
        },
      ],
      chats: [],
      focusTermKey: { termKey: 'shell:1', seq: 1 },
    });
    render(<WorkspaceTabView tab={{ id: ws, name: 'proj-a' }} visible />);
    expect(screen.getByRole('tab', { name: tt('ui.workspace.terminals_aria') })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('preview-tool-pane')).toHaveAttribute('data-sub', 'sh1');
    expect(useAppStore.getState().focusTermKey).toBeNull();
  });

  it('kshell:open-file 打开本工作区文件预览', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent(
      window,
      new CustomEvent(OPEN_FILE_EVENT, {
        detail: { workspace: 'D:\\proj-a', path: 'D:\\proj-a\\README.md' },
      }),
    );
    expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute(
      'data-active',
      'D:\\proj-a\\README.md',
    );
  });

  it('其他工作区的 kshell:open-file 忽略', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent(
      window,
      new CustomEvent(OPEN_FILE_EVENT, {
        detail: { workspace: 'D:\\other', path: 'D:\\other\\a.md' },
      }),
    );
    expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute('data-active', '');
  });
});

describe('WorkspaceTabView 分割模式', () => {
  const ARIA = () => tt('ui.workspace.center_tabs_aria');

  it('split 渲染两条页签条：左条有预览钉无文件钉，右条相反', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const lists = screen.getAllByRole('tablist', { name: ARIA() });
    expect(lists).toHaveLength(2);
    const leftTabs = [...lists[0]!.querySelectorAll('[role="tab"]')];
    const rightTabs = [...lists[1]!.querySelectorAll('[role="tab"]')];
    const labels = (els: Element[]) => els.map((t) => t.getAttribute('aria-label') || t.textContent);
    // 左条：预览钉 + 会话页签，无文件/终端钉
    expect(labels(leftTabs)[0]).toMatch(tt('ui.workspace.session_preview'));
    expect(labels(leftTabs)).toContain('修登录页');
    expect(labels(leftTabs)).not.toContain(tt('ui.workspace.files_tab'));
    // 右条：只有文件/终端钉
    expect(labels(rightTabs)).toContain(tt('ui.workspace.files_tab'));
    expect(labels(rightTabs)).not.toContain(tt('ui.workspace.session_preview'));
    expect(labels(rightTabs)).not.toContain('修登录页');
  });

  it('换边后 split 中心区镜像：文件条在前、会话条在后', () => {
    useAppStore.setState({ layoutMode: 'split', sidebarSide: 'files-left' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const lists = screen.getAllByRole('tablist', { name: ARIA() });
    const labels = (el: Element) =>
      [...el.querySelectorAll('[role="tab"]')].map((t) => t.getAttribute('aria-label') || t.textContent);
    // 换边后文件/终端区在左，agent 会话区在右，整块布局形成左右镜像
    expect(labels(lists[0]!)).toContain(tt('ui.workspace.files_tab'));
    expect(labels(lists[0]!)).not.toContain(tt('ui.workspace.session_preview'));
    expect(labels(lists[1]!)[0]).toMatch(tt('ui.workspace.session_preview'));
  });

  it('换边只移动中心区 DOM，不重建 agent 内容（终端缓冲不丢）', () => {
    useAppStore.setState({ layoutMode: 'split', sidebarSide: 'sessions-left' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const before = screen.getByTestId('terminal-t1');
    act(() => {
      useAppStore.getState().toggleSidebarSide();
    });
    // keyed 子元素换位只移动节点；若重建，TerminalView 内的 xterm 缓冲会丢
    expect(screen.getByTestId('terminal-t1')).toBe(before);
  });

  it('split 分隔条使用 prominent 样式（1px 线由 ResizeHandle 自身渲染）', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const handle = screen.getByRole('separator', { name: tt('ui.workspace.split_resize') });
    expect(handle).toHaveAttribute('data-variant', 'prominent');
  });

  it('换边后 split 分隔条方向跟随 agent 区：agent 在右时用 right 手柄', () => {
    useAppStore.setState({ layoutMode: 'split', sidebarSide: 'files-left' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const handle = screen.getByRole('separator', { name: tt('ui.workspace.split_resize') });
    expect(handle).toHaveAttribute('data-side', 'right');
    // 宽度记忆仍按 agent 区：换边不改变 layout.center 的取值
    expect(handle).toHaveAttribute('data-width', '480');
  });

  it('split 模式：点左条会话页签激活终端，再点右条文件页签不改变左半', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('false');

    fireEvent.click(screen.getByRole('tab', { name: '修登录页' }));
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('true');

    fireEvent.click(screen.getByRole('tab', { name: tt('ui.workspace.files_tab') }));
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('true');
  });

  it('split 模式：打开文件路由到右半，左半 agent 页签不受影响', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent(
      window,
      new CustomEvent(OPEN_FILE_EVENT, {
        detail: { workspace: 'D:\\proj-a', path: 'D:\\proj-a\\README.md' },
      }),
    );
    expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute(
      'data-active',
      'D:\\proj-a\\README.md',
    );
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('false');
  });

  it('tabs 模式切到文件后切 split：左半预览、右半文件各自保持激活', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('tab', { name: tt('ui.workspace.files_tab') }));
    act(() => {
      useAppStore.setState({ layoutMode: 'split' });
    });

    const lists = screen.getAllByRole('tablist', { name: ARIA() });
    const preview = [...lists[0]!.querySelectorAll('[role="tab"]')][0]!;
    expect(preview.textContent).toMatch(tt('ui.workspace.session_preview'));
    expect(preview.getAttribute('aria-selected')).toBe('true');
    const rightFiles = [...lists[1]!.querySelectorAll('[role="tab"]')].find(
      (t) => t.textContent === tt('ui.workspace.files_tab'),
    )!;
    expect(rightFiles.getAttribute('aria-selected')).toBe('true');
  });

  it('split 模式切回 tabs：活跃页签跟随最后点击的半区', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('tab', { name: '修登录页' }));
    fireEvent.click(screen.getByRole('tab', { name: tt('ui.workspace.files_tab') }));
    act(() => {
      useAppStore.setState({ layoutMode: 'tabs' });
    });

    // 最后点击的是右半文件页签 → 多页签模式激活「文件」
    const filesTab = screen.getByRole('tab', { name: tt('ui.workspace.files_tab') });
    expect(filesTab.getAttribute('aria-selected')).toBe('true');
    // 左半最后激活的会话页签在切回后仍保留（点击预览钉可回会话）
    fireEvent.click(screen.getByRole('tab', { name: '修登录页' }));
    expect(screen.getByTestId('terminal-t1').getAttribute('data-active')).toBe('true');
  });

  it('split 模式：关闭左半活跃会话页签，左半回落会话预览空态', () => {
    useAppStore.setState({ layoutMode: 'split' });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('tab', { name: '修登录页' }));

    fireEvent.click(
      screen.getByRole('button', {
        name: tt('ui.workspace.close_terminal').replace('{{label}}', '修登录页'),
      }),
    );

    const lists = screen.getAllByRole('tablist', { name: ARIA() });
    const preview = [...lists[0]!.querySelectorAll('[role="tab"]')][0]!;
    expect(preview.textContent).toMatch(tt('ui.workspace.session_preview'));
    expect(preview.getAttribute('aria-selected')).toBe('true');
  });

  it('页签条切换按钮写入 store 的 layoutMode', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.workspace.layout_toggle_split') }));
    expect(useAppStore.getState().layoutMode).toBe('split');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.workspace.layout_toggle_tabs') }));
    expect(useAppStore.getState().layoutMode).toBe('tabs');
  });
});

describe('WorkspaceTabView 恢复 pending 反馈', () => {
  const clickActivate = () => fireEvent.click(screen.getByTestId('session-list-activate'));

  it('点击激活后 openSession 未决期间透传 activatingSessionID，防重复点击', async () => {
    let resolveOpen: (v: unknown) => void = () => {};
    mocks.openSession.mockImplementation(
      () => new Promise((res) => { resolveOpen = res; }),
    );
    render(<WorkspaceTabView tab={{ id: 'D:\proj-a', name: 'proj-a' }} visible />);

    clickActivate();
    expect(mocks.openSession).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('session-list').getAttribute('data-activating')).toBe('s1');

    // pending 未决时再次点击：不重复触发
    clickActivate();
    expect(mocks.openSession).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveOpen({ Kind: 'terminal', Terminal: { ID: 't9', Status: 'running' } });
    });
    expect(screen.getByTestId('session-list').getAttribute('data-activating')).toBe('');
  });

  it('恢复成功后清除 pending；失败同样清除并 error toast', async () => {
    mocks.openSession.mockRejectedValueOnce(new Error('err.launch.failed'));
    render(<WorkspaceTabView tab={{ id: 'D:\proj-a', name: 'proj-a' }} visible />);

    clickActivate();
    await act(async () => {});
    expect(screen.getByTestId('session-list').getAttribute('data-activating')).toBe('');
    expect(
      useAppStore.getState().toasts.some(
        (t) => t.tone === 'error' && t.title.includes(tt('ui.workspace.open_session_failed').split('{{')[0]),
      ),
    ).toBe(true);
  });
});

describe('WorkspaceTabView 聊天工具 diff 打开 Git 差异预览', () => {
  it('点击工具 diff 文件标题打开中栏 working diff 页签', async () => {
    mocks.gitSCM.mockResolvedValue({
      IsRepo: true,
      RepoRel: '',
      Repos: [{ Rel: '', Path: 'D:\\proj-a', Branch: 'main' }],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByTestId('chat-open-diff'));
    await waitFor(() =>
      expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute(
        'data-active',
        'diff:working::src%2Fa.ts',
      ),
    );
    expect(mocks.gitSCM).toHaveBeenCalledWith('D:\\proj-a', '', '');
  });

  it('嵌套仓库取最长前缀仓库并生成对应 diff 页签', async () => {
    mocks.gitSCM.mockResolvedValue({
      IsRepo: true,
      RepoRel: '',
      Repos: [
        { Rel: '', Path: 'D:\\proj-a', Branch: 'main' },
        { Rel: 'packages/app', Path: 'D:\\proj-a\\packages\\app', Branch: 'dev' },
      ],
    });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByTestId('chat-open-nested-diff'));
    await waitFor(() =>
      expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute(
        'data-active',
        'diff:working:packages%2Fapp:src%2Fa.ts',
      ),
    );
  });

  it('文件不在任何 Git 仓库时提示错误且不打开页签', async () => {
    mocks.gitSCM.mockResolvedValue({ IsRepo: false, RepoRel: '', Repos: [] });
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    fireEvent.click(screen.getByTestId('chat-open-diff'));
    await waitFor(() =>
      expect(
        useAppStore.getState().toasts.some(
          (t) => t.tone === 'error' && t.title.includes(tt('ui.chat.diff_not_git')),
        ),
      ).toBe(true),
    );
    expect(screen.getByTestId('file-tabs-pane')).toHaveAttribute('data-active', '');
  });
});

describe('WorkspaceTabView 两侧面板位置', () => {
  it('默认会话在左；切到 files-left 后文件面板在最左，且面板 DOM 节点被移动而非重建', () => {
    render(<WorkspaceTabView tab={{ id: 'D:\\proj-a', name: 'proj-a' }} visible />);
    const sessions = screen.getByLabelText(tt('ui.workspace.session_sidebar_aria'));
    const files = screen.getByLabelText(tt('ui.workspace.right_panel_aria'));
    const row = sessions.parentElement!;
    expect(files.parentElement).toBe(row);
    expect([...row.children].indexOf(sessions)).toBeLessThan([...row.children].indexOf(files));

    act(() => useAppStore.getState().setSidebarSide('files-left'));

    const sessionsAfter = screen.getByLabelText(tt('ui.workspace.session_sidebar_aria'));
    const filesAfter = screen.getByLabelText(tt('ui.workspace.right_panel_aria'));
    expect([...row.children].indexOf(filesAfter)).toBeLessThan([...row.children].indexOf(sessionsAfter));
    // key 稳定 → React 只移动节点；会话列表/文件树状态不会被重建
    expect(sessionsAfter).toBe(sessions);
    expect(filesAfter).toBe(files);
  });
});
