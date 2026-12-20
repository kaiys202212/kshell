import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ChatInfo } from '../lib/api';
import { DRAG_MIME } from '../lib/dragPath';
import { OPEN_FILE_EVENT } from '../lib/openHref';
import { useAppStore } from '../state/store';
import { loadLastCreate, saveLastCreate } from '../lib/agenthubDefaults';
import { markdownBubbleClass } from '../lib/markdownStyles';
import ChatView from './ChatView';
import { tt } from '../test/i18n';

const api = vi.hoisted(() => ({
  sendChatPrompt: vi.fn(),
  sendChatPromptDirect: vi.fn(),
  sendChatPromptBlocks: vi.fn(),
  listChatModels: vi.fn(),
  setChatModel: vi.fn(),
  listChatCommands: vi.fn(),
  listChatQueue: vi.fn(),
  removeChatQueued: vi.fn(),
  pickFile: vi.fn(),
  cancelChat: vi.fn(),
  respondChatPermission: vi.fn(),
  cancelChatPermission: vi.fn(),
  listChatConfigOptions: vi.fn(),
  setChatConfigOption: vi.fn(),
  respondChatElicitation: vi.fn(),
  cancelChatElicitation: vi.fn(),
  listChats: vi.fn(),
  openExternalURL: vi.fn().mockResolvedValue(undefined),
  openInDefaultApp: vi.fn(),
  openLocalPath: vi.fn(),
  readChatAttachmentData: vi.fn(),
}));
vi.mock('../lib/api', () => api);

const CHAT: ChatInfo = {
  ID: 'c1', Kind: 'new', SessionID: 's1', Workspace: 'D:\\p', Title: '新会话',
  ToolID: 'claude', Status: 'ready', ExitCode: 0, Error: '',
};

beforeEach(() => {
  vi.clearAllMocks();
  api.sendChatPromptDirect.mockResolvedValue(undefined);
  api.sendChatPromptBlocks.mockResolvedValue(undefined);
  api.listChatModels.mockResolvedValue(null);
  api.setChatModel.mockResolvedValue(undefined);
  api.listChatCommands.mockResolvedValue([]);
  api.listChatQueue.mockResolvedValue([]);
  api.removeChatQueued.mockResolvedValue(undefined);
  api.pickFile.mockResolvedValue('');
  api.cancelChat.mockResolvedValue(undefined);
  api.respondChatPermission.mockResolvedValue(undefined);
  api.cancelChatPermission.mockResolvedValue(undefined);
  api.listChatConfigOptions.mockResolvedValue(null);
  api.setChatConfigOption.mockResolvedValue(undefined);
  api.respondChatElicitation.mockResolvedValue(undefined);
  api.cancelChatElicitation.mockResolvedValue(undefined);
  api.listChats.mockResolvedValue([]);
  api.openInDefaultApp.mockResolvedValue(undefined);
  api.openLocalPath.mockResolvedValue(undefined);
  api.readChatAttachmentData.mockResolvedValue(null);
  useAppStore.setState({ chatItems: {}, chatSeq: {}, chatPermissions: {}, chats: [CHAT], chatModels: {}, chatCommands: {}, chatConfigs: {}, chatElicitations: {}, chatQueues: {}, chatBackendQueues: {}, chatQueueRevs: {}, queuedPaused: {}, toasts: [] });
});
afterEach(cleanup);

describe('ChatView', () => {
  it('未激活时不渲染时间线，激活后展示最新内容', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'a', type: 'assistant', text: '隐藏文本', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    const { rerender } = render(<ChatView chat={CHAT} active={false} />);
    expect(screen.queryByText('隐藏文本')).not.toBeInTheDocument();

    rerender(<ChatView chat={CHAT} active />);
    expect(screen.getByText('隐藏文本')).toBeInTheDocument();
  });

  it('输入并发送调用 sendChatPromptDirect', () => {
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    fireEvent.change(box, { target: { value: 'hello' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', 'hello');
    // 核心约束：ACP 窗口直投，不得回退到会触发 AgentHub LLM 分发的入口
    expect(api.sendChatPrompt).not.toHaveBeenCalled();
  });

  it('发送后乐观置 running', () => {
    useAppStore.setState({ chats: [CHAT] });
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    fireEvent.change(box, { target: { value: 'hello' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('running');
    expect(api.listChats).not.toHaveBeenCalled();
  });

  it('发送失败：回退 ready 并提示错误', async () => {
    api.sendChatPromptDirect.mockRejectedValueOnce(new Error('boom'));
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    fireEvent.change(box, { target: { value: 'hello' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => {
      expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('ready');
    });
    expect(
      useAppStore.getState().toasts.some((t) => t.title.includes(tt('ui.chat.send_failed').split('{{')[0])),
    ).toBe(true);
  });

  it('running 时显示停止并调用 cancelChat', () => {
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.stop') }));
    expect(api.cancelChat).toHaveBeenCalledWith('c1');
  });

  it('渲染时间线与权限弹窗', () => {
    useAppStore.setState({
      chatItems: { c1: [
        { key: 'm1', type: 'user', text: 'hi', seq: 1 },
        { key: 'm2', type: 'assistant', text: '**好的**', seq: 2 },
      ] },
      chatPermissions: { c1: { RequestID: 'r1', SessionID: 's1', ToolCall: { ToolCallID: 'c1' }, Options: [{ OptionID: 'allow', Name: '允许', Kind: 'allow_once' }] } },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByText('hi')).toBeInTheDocument();
    expect(screen.getByText('好的')).toBeInTheDocument(); // markdown 渲染成 <strong>好的</strong>
    fireEvent.click(screen.getByRole('button', { name: '允许' }));
    expect(api.respondChatPermission).toHaveBeenCalledWith('c1', 'r1', 'allow');
  });

  it('viaHub 用户消息卡片渲染「由 AgentHub 自动发送」标签', () => {
    useAppStore.setState({
      chatItems: { c1: [
        { key: 'm1', type: 'user', text: '代发任务', viaHub: true, seq: 1 },
        { key: 'm2', type: 'user', text: '本人输入', seq: 2 },
      ] },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByText(tt('ui.chat.via_hub'))).toBeInTheDocument();
    // 普通用户消息不带标签：全文恰一处
    expect(screen.getAllByText(tt('ui.chat.via_hub'))).toHaveLength(1);
  });

  it('选择权限选项后立即清除弹窗状态（乐观关闭）', () => {
    useAppStore.setState({
      chatItems: {},
      chatPermissions: { c1: { RequestID: 'r1', SessionID: 's1', ToolCall: { ToolCallID: 'c1' }, Options: [{ OptionID: 'allow', Name: '允许', Kind: 'allow_once' }] } },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByRole('button', { name: '允许' }));

    expect(api.respondChatPermission).toHaveBeenCalledWith('c1', 'r1', 'allow');
    expect(useAppStore.getState().chatPermissions.c1 ?? null).toBeNull();
  });

  it('拒绝权限同样立即清除弹窗状态', () => {
    useAppStore.setState({
      chatItems: {},
      chatPermissions: { c1: { RequestID: 'r1', SessionID: 's1', ToolCall: { ToolCallID: 'c1' }, Options: [] } },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.reject') }));

    expect(api.cancelChatPermission).toHaveBeenCalledWith('c1', 'r1');
    expect(useAppStore.getState().chatPermissions.c1 ?? null).toBeNull();
  });

  it('完成的工具调用默认折叠成一行，行内展示命令摘要，点击可展开内容', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '运行命令',
            Kind: 'execute',
            Status: 'completed',
            RawInput: { command: 'npm test -- --run' },
            Content: [{ type: 'content', content: { type: 'text', text: '结果文本' } }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);

    // 完成后默认折叠：正文不渲染，行内跟上命令摘要
    const toggle = screen.getByTestId('chat-tool-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('npm test -- --run');
    expect(screen.queryByText(/结果文本/)).toBeNull();

    // 点击展开显示完整内容
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText(/结果文本/)).toBeInTheDocument();
  });

  it('工具标题优先展示工具名，Name 缺失时回退 Title', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Name: 'shell',
            Title: '运行命令',
            Kind: 'execute',
            Status: 'completed',
            RawInput: { command: 'ls' },
          },
        },
        {
          key: 't2',
          type: 'tool',
          seq: 2,
          tool: {
            ToolCallID: 'tc2',
            Title: '编辑文件',
            Kind: 'edit',
            Status: 'completed',
            Content: [{ type: 'diff', path: 'src/a.ts', oldText: 'a', newText: 'b' }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);

    const toggles = screen.getAllByTestId('chat-tool-toggle');
    expect(toggles[0].textContent).toContain('shell');
    expect(toggles[0].textContent).not.toContain('运行命令');
    expect(toggles[1].textContent).toContain('编辑文件');
  });

  it('diff 工具卡片折叠后标题行展示文件路径摘要并自动省略', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Name: 'edit',
            Kind: 'edit',
            Status: 'completed',
            Content: [
              { type: 'diff', path: 'src/a.ts', oldText: 'a', newText: 'b' },
              { type: 'diff', path: 'src/b.ts', oldText: 'c', newText: 'd' },
            ],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    const summary = screen.getByTestId('chat-tool-summary');
    expect(summary.textContent).toBe('src/a.ts, src/b.ts');
    expect(summary.className).toContain('truncate');

    fireEvent.click(screen.getByTestId('chat-tool-toggle'));
    expect(screen.queryByTestId('chat-tool-diff')).toBeNull();
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('src/a.ts');
  });

  it('edit 工具仅有 RawInput 时也展示限高差异视图并可点击文件标题预览', () => {
    const onOpenDiff = vi.fn();
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Name: 'edit',
            Kind: 'edit',
            Status: 'completed',
            RawInput: { file_path: 'src/a.ts', old_string: 'old line', new_string: 'new line' },
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active onOpenDiff={onOpenDiff} />);

    const diff = screen.getByTestId('chat-tool-diff');
    expect(diff.className).toContain('max-h-40');
    expect(diff.textContent).toContain('old line');
    expect(diff.textContent).toContain('new line');
    expect(screen.getByTestId('chat-tool-diff-title').textContent).toBe('src/a.ts');
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('src/a.ts');

    fireEvent.click(screen.getByTestId('chat-tool-diff-title'));
    expect(onOpenDiff).toHaveBeenCalledWith('src/a.ts');
  });

  it('非编辑工具即使 RawInput 含 old/new 字段也不渲染差异视图', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Name: 'shell',
            Kind: 'execute',
            Status: 'completed',
            RawInput: { old_string: 'o', new_string: 'n' },
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.queryByTestId('chat-tool-diff')).toBeNull();
  });

  it('执行中的工具调用默认折叠成一行，点击可展开实时输出', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '运行命令',
            Kind: 'execute',
            Status: 'in_progress',
            RawInput: { command: 'npm test' },
            Content: [{ type: 'content', content: { type: 'text', text: '实时输出' } }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);

    const toggle = screen.getByTestId('chat-tool-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('npm test');
    expect(screen.queryByText(/实时输出/)).toBeNull();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText(/实时输出/)).toBeInTheDocument();
  });

  it('工具修改文件时展示固定高度差异视图，点击文件标题打开 git 差异预览', () => {
    const onOpenDiff = vi.fn();
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '编辑文件',
            Kind: 'edit',
            Status: 'completed',
            Content: [{ type: 'diff', path: 'src/a.ts', oldText: 'a\nb\nc', newText: 'a\nx\nc' }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active onOpenDiff={onOpenDiff} />);

    const diff = screen.getByTestId('chat-tool-diff');
    expect(diff.className).toContain('max-h-40');
    expect(diff.textContent).toContain('b');
    expect(diff.textContent).toContain('x');
    expect(screen.getByTestId('chat-tool-diff-stats').textContent).toContain('+1');
    expect(screen.getByTestId('chat-tool-diff-stats').textContent).toContain('-1');

    fireEvent.click(screen.getByTestId('chat-tool-diff-title'));
    expect(onOpenDiff).toHaveBeenCalledWith('src/a.ts');
  });

  it('thought 项默认折叠成一行并展示内容摘要，点击可展开', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一步\n思考内容', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);

    expect(screen.getByText(tt('ui.chat.thought'))).toBeInTheDocument();
    expect(screen.getByTestId('chat-thought-summary').textContent).toBe('第一步 思考内容');
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-thought-body')).toBeNull();

    fireEvent.click(screen.getByTestId('chat-thought-toggle'));
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('chat-thought-body').textContent).toContain('第一步');
  });

  it('最新一条思考在模型输出中默认展开，思考结束后自动折叠', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '正在思考', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);

    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('chat-thought-body').textContent).toContain('正在思考');
    expect(screen.getByTestId('chat-thought-body').className).toContain('max-h-64');
    expect(screen.getByTestId('chat-thought-body').className).toContain('overflow-y-auto');

    // 后续出现助手正文：思考完成，自动折叠
    act(() => {
      useAppStore.setState({
        chatItems: {
          c1: [
            { key: 'th1', type: 'thought', text: '正在思考', seq: 1 },
            { key: 'm1', type: 'assistant', text: '回答', seq: 2 },
          ],
        },
      });
    });
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-thought-body')).toBeNull();
  });

  it('会话停止运行后最新思考自动折叠', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '思考', seq: 1 }] },
      chatPermissions: {},
    });
    const { rerender } = render(<ChatView chat={runningChat} active />);
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'true');

    rerender(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-thought-body')).toBeNull();
  });

  it('只展开最新一条思考，更早的思考保持折叠', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: {
        c1: [
          { key: 'th1', type: 'thought', text: '旧思考', seq: 1 },
          { key: 'th2', type: 'thought', text: '新思考', seq: 2 },
        ],
      },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);

    const toggles = screen.getAllByTestId('chat-thought-toggle');
    expect(toggles).toHaveLength(2);
    expect(toggles[0]).toHaveAttribute('aria-expanded', 'false');
    expect(toggles[1]).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('chat-thought-body').textContent).toContain('新思考');
  });

  it('思考后出现 turn_done 时自动折叠', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '思考', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'true');

    act(() => {
      useAppStore.setState({
        chatItems: {
          c1: [
            { key: 'th1', type: 'thought', text: '思考', seq: 1 },
            { key: 'turn_done:2', type: 'turn_done', stopReason: 'end_turn', seq: 2 },
          ],
        },
      });
    });
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-thought-body')).toBeNull();
  });

  it('用户手动收起思考后，后续流式更新仍保持收起', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一段', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    const toggle = screen.getByTestId('chat-thought-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');

    act(() => {
      useAppStore.setState({
        chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一段第二段', seq: 2 }] },
      });
    });
    expect(screen.getByTestId('chat-thought-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-thought-body')).toBeNull();
  });

  it('流式思考自动滚动：先滚外侧时间线，内层正文溢出时再滚内层', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    const outer = screen.getByTestId('chat-timeline-scroll');
    const inner = screen.getByTestId('chat-thought-body');
    const calls: string[] = [];
    let outerTop = 0;
    let innerTop = 0;
    Object.defineProperty(outer, 'scrollHeight', { configurable: true, value: 1200 });
    Object.defineProperty(outer, 'scrollTop', {
      configurable: true,
      get: () => outerTop,
      set: (v: number) => {
        outerTop = v;
        calls.push(`outer:${v}`);
      },
    });
    Object.defineProperty(inner, 'scrollHeight', { configurable: true, value: 800 });
    Object.defineProperty(inner, 'clientHeight', { configurable: true, value: 256 });
    Object.defineProperty(inner, 'scrollTop', {
      configurable: true,
      get: () => innerTop,
      set: (v: number) => {
        innerTop = v;
        calls.push(`inner:${v}`);
      },
    });

    act(() => {
      useAppStore.setState({
        chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行\n第二行', seq: 2 }] },
      });
    });

    expect(outerTop).toBe(1200);
    expect(innerTop).toBe(800);
    expect(calls).toEqual(['outer:1200', 'inner:800']);
  });

  it('内层思考正文未溢出时只滚动外层时间线', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    const outer = screen.getByTestId('chat-timeline-scroll');
    const inner = screen.getByTestId('chat-thought-body');
    const calls: string[] = [];
    let innerTop = 0;
    Object.defineProperty(outer, 'scrollHeight', { configurable: true, value: 1200 });
    Object.defineProperty(outer, 'scrollTop', {
      configurable: true,
      get: () => 0,
      set: (v: number) => calls.push(`outer:${v}`),
    });
    Object.defineProperty(inner, 'scrollHeight', { configurable: true, value: 200 });
    Object.defineProperty(inner, 'clientHeight', { configurable: true, value: 256 });
    Object.defineProperty(inner, 'scrollTop', {
      configurable: true,
      get: () => innerTop,
      set: (v: number) => {
        innerTop = v;
        calls.push(`inner:${v}`);
      },
    });

    act(() => {
      useAppStore.setState({
        chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行\n第二行', seq: 2 }] },
      });
    });

    expect(calls).toEqual(['outer:1200']);
    expect(innerTop).toBe(0);
  });

  it('外层时间线不在底部时不自动滚动外层与内层', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    const outer = screen.getByTestId('chat-timeline-scroll');
    const inner = screen.getByTestId('chat-thought-body');
    Object.defineProperty(outer, 'scrollHeight', { configurable: true, value: 1200 });
    Object.defineProperty(outer, 'clientHeight', { configurable: true, value: 400 });
    Object.defineProperty(outer, 'scrollTop', { configurable: true, value: 100, writable: true });
    fireEvent.scroll(outer);

    const calls: string[] = [];
    Object.defineProperty(outer, 'scrollTop', {
      configurable: true,
      get: () => 100,
      set: (v: number) => calls.push(`outer:${v}`),
    });
    Object.defineProperty(inner, 'scrollHeight', { configurable: true, value: 800 });
    Object.defineProperty(inner, 'clientHeight', { configurable: true, value: 256 });
    Object.defineProperty(inner, 'scrollTop', {
      configurable: true,
      get: () => 0,
      set: (v: number) => calls.push(`inner:${v}`),
    });

    act(() => {
      useAppStore.setState({
        chatItems: { c1: [{ key: 'th1', type: 'thought', text: '第一行\n第二行', seq: 2 }] },
      });
    });
    expect(calls).toEqual([]);
  });

  it('内层滚动只作用于最新活跃思考，手动展开的旧思考不被滚动', () => {
    const runningChat = { ...CHAT, Status: 'running' };
    useAppStore.setState({
      chats: [runningChat],
      chatItems: {
        c1: [
          { key: 'th1', type: 'thought', text: '旧思考', seq: 1 },
          { key: 'th2', type: 'thought', text: '新思考', seq: 2 },
        ],
      },
      chatPermissions: {},
    });
    render(<ChatView chat={runningChat} active />);
    fireEvent.click(screen.getAllByTestId('chat-thought-toggle')[0]);
    const bodies = screen.getAllByTestId('chat-thought-body');
    expect(bodies).toHaveLength(2);
    const [oldBody, activeBody] = bodies;
    const outer = screen.getByTestId('chat-timeline-scroll');
    const calls: string[] = [];
    Object.defineProperty(outer, 'scrollHeight', { configurable: true, value: 1200 });
    Object.defineProperty(outer, 'scrollTop', {
      configurable: true,
      get: () => 0,
      set: (v: number) => calls.push(`outer:${v}`),
    });
    for (const [name, el] of [['old', oldBody], ['active', activeBody]] as const) {
      Object.defineProperty(el, 'scrollHeight', { configurable: true, value: 800 });
      Object.defineProperty(el, 'clientHeight', { configurable: true, value: 256 });
      Object.defineProperty(el, 'scrollTop', {
        configurable: true,
        get: () => 0,
        set: (v: number) => calls.push(`${name}:${v}`),
      });
    }

    act(() => {
      useAppStore.setState({
        chatItems: {
          c1: [
            { key: 'th1', type: 'thought', text: '旧思考', seq: 1 },
            { key: 'th2', type: 'thought', text: '新思考追加', seq: 3 },
          ],
        },
      });
    });
    expect(calls).toEqual(['outer:1200', 'active:800']);
  });

  it('工具调用从执行中变为完成后仍保持折叠成一行', () => {
    const tool = {
      ToolCallID: 'tc1',
      Title: '运行命令',
      Kind: 'execute',
      Status: 'in_progress',
      RawInput: { command: 'npm test' },
      Content: [{ type: 'content', content: { type: 'text', text: '实时输出' } }],
    };
    useAppStore.setState({
      chatItems: { c1: [{ key: 't1', type: 'tool', seq: 1, tool }] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('npm test');

    act(() => {
      useAppStore.setState({
        chatItems: { c1: [{ key: 't1', type: 'tool', seq: 1, tool: { ...tool, Status: 'completed' } }] },
      });
    });
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText(/实时输出/)).toBeNull();
    expect(screen.getByTestId('chat-tool-summary').textContent).toContain('npm test');
  });

  it('用户手动展开工具内容后，后续更新仍保持展开', () => {
    const tool = {
      ToolCallID: 'tc1',
      Title: '运行命令',
      Kind: 'execute',
      Status: 'completed',
      RawInput: { command: 'npm test' },
      Content: [{ type: 'content', content: { type: 'text', text: '旧输出' } }],
    };
    useAppStore.setState({
      chatItems: { c1: [{ key: 't1', type: 'tool', seq: 1, tool }] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(screen.getByTestId('chat-tool-toggle'));
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'true');

    act(() => {
      useAppStore.setState({
        chatItems: {
          c1: [{
            key: 't1',
            type: 'tool',
            seq: 1,
            tool: {
              ...tool,
              Content: [{ type: 'content', content: { type: 'text', text: '新输出' } }],
            },
          }],
        },
      });
    });
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText(/新输出/)).toBeInTheDocument();
  });

  it('无 Status 的工具调用按执行中默认折叠', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '运行命令',
            Kind: 'execute',
            RawInput: { command: 'npm test' },
            Content: [{ type: 'content', content: { type: 'text', text: '进行中输出' } }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-tool-toggle')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText(/进行中输出/)).toBeNull();
  });

  it('工具执行中标题行与思考一致：工具名 + 执行内容摘要，不渲染正文/差异', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Name: 'bash',
            Title: '运行命令',
            Kind: 'execute',
            Status: 'in_progress',
            RawInput: { command: 'npm run build' },
            Content: [{ type: 'content', content: { type: 'text', text: '实时输出' } }],
          },
        },
        {
          key: 't2',
          type: 'tool',
          seq: 2,
          tool: {
            ToolCallID: 'tc2',
            Name: 'edit',
            Kind: 'edit',
            Status: 'in_progress',
            RawInput: { file_path: 'src/a.ts', old_string: 'old', new_string: 'new' },
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);

    const toggles = screen.getAllByTestId('chat-tool-toggle');
    // 执行中默认折叠，标题行展示工具名与参数摘要，正文/差异不渲染
    for (const toggle of toggles) {
      expect(toggle).toHaveAttribute('aria-expanded', 'false');
    }
    expect(toggles[0].textContent).toContain('bash');
    expect(toggles[0].textContent).toContain('npm run build');
    expect(screen.queryByTestId('chat-tool-body')).toBeNull();
    expect(toggles[1].textContent).toContain('edit');
    expect(toggles[1].textContent).toContain('src/a.ts');
    expect(screen.queryByTestId('chat-tool-diff')).toBeNull();

    // 点击展开后展示执行内容与差异视图
    fireEvent.click(toggles[0]);
    expect(screen.getByTestId('chat-tool-body').textContent).toContain('实时输出');
    fireEvent.click(toggles[1]);
    expect(screen.getByTestId('chat-tool-diff').textContent).toContain('old');
  });

  it('thought 摘要先做百分号解码再展示', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'th1', type: 'thought', text: '分析 %E6%80%9D%E8%80%83 结果', seq: 1 }] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-thought-summary').textContent).toBe('分析 思考 结果');
  });

  it('diff 工具卡点击标题行可折叠/展开差异视图', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '编辑文件',
            Kind: 'edit',
            Status: 'completed',
            Content: [{ type: 'diff', path: 'src/a.ts', oldText: 'a', newText: 'b' }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    const toggle = screen.getByTestId('chat-tool-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('chat-tool-diff')).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('chat-tool-diff')).toBeNull();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('chat-tool-diff')).toBeInTheDocument();
  });

  it('diff 超过渲染上限时截断并提示剩余行数', () => {
    const oldLines = Array.from({ length: 400 }, (_, i) => `line ${i}`);
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '编辑文件',
            Kind: 'edit',
            Status: 'completed',
            Content: [{
              type: 'diff',
              path: 'src/big.ts',
              oldText: oldLines.join('\n'),
              newText: [...oldLines, 'added'].join('\n'),
            }],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    const diff = screen.getByTestId('chat-tool-diff');
    // 300 行正文 + 1 行截断提示
    expect(diff.children.length).toBe(301);
    const more = screen.getByTestId('chat-tool-diff-more');
    expect(more.textContent).toContain('101');
    expect(screen.getByTestId('chat-tool-diff-stats').textContent).toContain('+1');
  });

  it('diff 与文本 content 并存时在展开状态下都展示', () => {
    useAppStore.setState({
      chatItems: { c1: [
        {
          key: 't1',
          type: 'tool',
          seq: 1,
          tool: {
            ToolCallID: 'tc1',
            Title: '编辑文件',
            Kind: 'edit',
            Status: 'completed',
            Content: [
              { type: 'diff', path: 'src/a.ts', oldText: 'a', newText: 'b' },
              { type: 'content', content: { type: 'text', text: '补充说明文本' } },
            ],
          },
        },
      ] },
      chatPermissions: {},
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-tool-diff').textContent).toContain('b');
    expect(screen.getByTestId('chat-tool-body').textContent).toContain('补充说明文本');
  });

  // turn_done 此前前端完全不渲染：agent 因 max_turn_requests/max_tokens 等提前
  // 停止时毫无提示，看起来像「任务没做完却静默停了」。
  it('turn_done 带 stopReason 时渲染停止原因行', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'max_turn_requests', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    const line = screen.getByTestId('chat-turn-stopped');
    expect(line.textContent).toContain(tt('ui.chat.stop_reason.max_turn_requests'));
  });

  // 后端看门狗收口的轮次（agent 长时间无响应）也要有可读原因，不能显示裸原因值。
  it('turn_done stopReason=turn_timeout 渲染「轮次超时」文案', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'turn_timeout', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    const line = screen.getByTestId('chat-turn-stopped');
    expect(line.textContent).toContain(tt('ui.chat.stop_reason.turn_timeout'));
  });

  // running 会话在窗口重新聚焦时对账后端：turn_done 若丢失，前端会一直转圈。
  it('窗口重新聚焦时对 running 会话重新对账', async () => {
    api.listChats.mockResolvedValue([{ ...CHAT, Status: 'ready' }]);
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    // 激活时已有一次对账，清掉记录后专门验证 focus 触发
    await waitFor(() => expect(api.listChats).toHaveBeenCalled());
    api.listChats.mockClear();
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await waitFor(() => expect(api.listChats).toHaveBeenCalled());
  });

  // 异常停止时后端会把 agent stderr 尾部附在 turn_done.Text（如 429 限流文本），
  // 前端以可折叠 details 展示，帮助用户归因。
  it('turn_done 附带 stderr 详情时渲染可折叠的 agent 输出', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'refusal', text: '429 Requests are too frequent', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    const details = screen.getByTestId('chat-stderr-detail');
    expect(details.textContent).toContain(tt('ui.chat.agent_stderr'));
    expect(details.textContent).toContain('429 Requests are too frequent');
  });

  it('turn_done 无 stderr 详情时不渲染 details', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'refusal', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-turn-stopped')).toBeInTheDocument();
    expect(screen.queryByTestId('chat-stderr-detail')).not.toBeInTheDocument();
  });

  it('停止行点继续：发送 resume prompt 并乐观置 running', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'max_turn_requests', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    fireEvent.click(screen.getByTestId('chat-resume'));
    expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', tt('ui.chat.resume_turn'));
    expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('running');
  });

  it('end_turn 行不渲染继续按钮', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'end_turn', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.queryByTestId('chat-resume')).not.toBeInTheDocument();
  });

  it('turn_done 未知 stopReason 显示原始值', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'weird_reason', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByTestId('chat-turn-stopped').textContent).toContain('weird_reason');
  });

  it('turn_done end_turn 不渲染停止行（保持现状）', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'td1', type: 'turn_done', stopReason: 'end_turn', seq: 1 }] },
      chatSeq: { c1: 1 },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.queryByTestId('chat-turn-stopped')).not.toBeInTheDocument();
  });

  it('点开页签时若前端仍 running、后端已 ready，对账后不再转圈', async () => {
    const running = { ...CHAT, Status: 'running', Prompted: true };
    api.listChats.mockResolvedValue([{ ...CHAT, Status: 'ready', Prompted: true }]);
    useAppStore.setState({ chats: [running] });
    render(<ChatView chat={running} active />);
    await waitFor(() => {
      expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('ready');
    });
  });

  it('未激活或并非 running 时不对账 ListChats', () => {
    render(<ChatView chat={CHAT} active />);
    expect(api.listChats).not.toHaveBeenCalled();
    cleanup();
    const running = { ...CHAT, Status: 'running' };
    useAppStore.setState({ chats: [running] });
    render(<ChatView chat={running} active={false} />);
    expect(api.listChats).not.toHaveBeenCalled();
  });

  it('drop 携带 DRAG_MIME：作为附件 chip 展示，发送时带 resource_link 块', async () => {
    render(<ChatView chat={CHAT} active />);
    const root = document.querySelector('[data-drop-zone="chat:c1"]') as HTMLElement;
    expect(root).not.toBeNull();

    fireEvent.drop(root, {
      dataTransfer: { types: [DRAG_MIME], getData: () => 'D:\\my file\\a.go' },
    });

    // 路径不再进草稿，而是作为附件 chip 展示
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    expect(box.value).toBe('');
    expect(await screen.findByText('a.go')).toBeInTheDocument();

    fireEvent.change(box, { target: { value: 'hi' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => {
      expect(api.sendChatPromptBlocks).toHaveBeenCalledWith('c1', [
        { Type: 'text', Text: 'hi' },
        expect.objectContaining({ Type: 'resource_link', Name: 'a.go' }),
      ]);
    });
  });

  it('模型下拉：有可用模型时展示，选择后调用 setChatModel', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Sonnet' }, { ID: 'm2', Name: 'Opus' }],
    });
    render(<ChatView chat={CHAT} active />);
    const trigger = await screen.findByRole('button', { name: /Sonnet/ });
    // Radix 菜单在 trigger 的 pointerdown 打开；条目选中经 click（handleSelect 绑定在 onClick）
    fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
    const item = await screen.findByRole('menuitem', { name: 'Opus' });
    fireEvent.pointerDown(item);
    fireEvent.click(item);
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('c1', 'm2'));
  });

  it('挂载拉取模型后按会话 ToolID 回写工具模型缓存', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'default[]',
      Models: [{ ID: 'default[]', Name: 'Auto' }],
    });
    render(<ChatView chat={CHAT} active />);
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem('kshell.agenthub.models.claude') ?? '[]')).toEqual([
        { id: 'default[]', name: 'Auto' },
      ]),
    );
  });

  it('模型切换成功后把所切模型记为该工具的上次模型（lastCreate 回写）', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Sonnet' }, { ID: 'm2', Name: 'Opus' }],
    });
    saveLastCreate({ wsPath: 'D:\\p', toolId: 'claude', modelId: 'm1' });
    render(<ChatView chat={CHAT} active />);
    const trigger = await screen.findByRole('button', { name: /Sonnet/ });
    fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
    const item = await screen.findByRole('menuitem', { name: 'Opus' });
    fireEvent.pointerDown(item);
    fireEvent.click(item);
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('c1', 'm2'));
    await waitFor(() =>
      expect(loadLastCreate()).toEqual({ wsPath: 'D:\\p', toolId: 'claude', modelId: 'm2' }),
    );
  });

  it('模型切换失败时不回写 lastCreate', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Sonnet' }, { ID: 'm2', Name: 'Opus' }],
    });
    api.setChatModel.mockRejectedValueOnce(new Error('unsupported'));
    saveLastCreate({ wsPath: 'D:\\p', toolId: 'claude', modelId: 'm1' });
    render(<ChatView chat={CHAT} active />);
    const trigger = await screen.findByRole('button', { name: /Sonnet/ });
    fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
    const item = await screen.findByRole('menuitem', { name: 'Opus' });
    fireEvent.pointerDown(item);
    fireEvent.click(item);
    await waitFor(() => expect(api.setChatModel).toHaveBeenCalledWith('c1', 'm2'));
    expect(loadLastCreate()).toEqual({ wsPath: 'D:\\p', toolId: 'claude', modelId: 'm1' });
  });

  it('agent 未报告模型时不显示模型控件', async () => {
    render(<ChatView chat={CHAT} active />);
    await waitFor(() => expect(api.listChatModels).toHaveBeenCalledWith('c1'));
    expect(screen.queryByText(tt('ui.chat.model_label'))).not.toBeInTheDocument();
  });

  it('Models 为 null（Go nil slice 序列化）时渲染不崩溃', async () => {
    // 模拟 Go 侧 ListChatModels !ok 返回 { Current: '', Models: null }（wailsjs 生成类型不可信）
    api.listChatModels.mockResolvedValue({ Current: '', Models: null });
    useAppStore.setState({ chatModels: { c1: { Current: '', Models: null as never } } });
    render(<ChatView chat={CHAT} active />);
    await waitFor(() => expect(api.listChatModels).toHaveBeenCalledWith('c1'));
    expect(screen.queryByText(tt('ui.chat.model_label'))).not.toBeInTheDocument();
  });

  it('模型切换失败提示错误且保留当前选项', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Sonnet' }, { ID: 'm2', Name: 'Opus' }],
    });
    api.setChatModel.mockRejectedValueOnce(new Error('unsupported'));
    render(<ChatView chat={CHAT} active />);
    const trigger = await screen.findByRole('button', { name: /Sonnet/ });
    fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
    const item = await screen.findByRole('menuitem', { name: 'Opus' });
    fireEvent.pointerDown(item);
    fireEvent.click(item);
    await waitFor(() => {
      expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(true);
    });
  });

  it('输入 / 弹出技能补全，Enter 选中填入而不发送', () => {
    useAppStore.setState({
      chatCommands: { c1: [{ Name: 'plan', Description: '写计划', InputHint: '主题' }, { Name: 'review', Description: '审查' }] },
    });
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '/' } });
    const list = screen.getByRole('listbox');
    expect(list).toHaveTextContent('plan');
    expect(list).toHaveTextContent('review');
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(box.value).toBe('/plan ');
    expect(api.sendChatPromptDirect).not.toHaveBeenCalled();
  });

  it('补全按前缀过滤且上下键移动高亮', () => {
    useAppStore.setState({
      chatCommands: { c1: [{ Name: 'plan', Description: '写计划' }, { Name: 'review', Description: '审查' }] },
    });
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '/pl' } });
    const list = screen.getByRole('listbox');
    expect(list).toHaveTextContent('plan');
    expect(list).not.toHaveTextContent('review');
    // 默认第一项高亮；ArrowDown 移到下一项（此处只有一项，保持）
    const options = screen.getAllByRole('option');
    expect(options[0]).toHaveAttribute('aria-selected', 'true');
  });

  it('Esc 关闭补全后 Enter 正常发送', () => {
    useAppStore.setState({ chatCommands: { c1: [{ Name: 'plan', Description: '写计划' }] } });
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '/' } });
    expect(screen.getByRole('listbox')).toBeInTheDocument();
    fireEvent.keyDown(box, { key: 'Escape' });
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    fireEvent.change(box, { target: { value: 'hello' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', 'hello');
  });

  it('粘贴图片作为附件 chip，发送时带 image 块', async () => {
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    const file = new File(['fake-png'], 'shot.png', { type: 'image/png' });
    fireEvent.paste(box, { clipboardData: { files: [file] } });
    await screen.findByText('shot.png');

    fireEvent.change(box, { target: { value: '看这个' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => {
      expect(api.sendChatPromptBlocks).toHaveBeenCalledWith('c1', [
        { Type: 'text', Text: '看这个' },
        expect.objectContaining({ Type: 'image', MimeType: 'image/png' }),
      ]);
    });
  });

  it('粘贴小文本文件转 resource 块（base64 内容）', async () => {
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    const file = new File(['hello'], 'note.txt', { type: 'text/plain' });
    fireEvent.paste(box, { clipboardData: { files: [file] } });
    await screen.findByText('note.txt');

    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => {
      expect(api.sendChatPromptBlocks).toHaveBeenCalledWith('c1', [
        expect.objectContaining({ Type: 'resource', MimeType: 'text/plain' }),
      ]);
    });
    const blocks = api.sendChatPromptBlocks.mock.calls[0][1] as { Type: string; Data?: string }[];
    expect(blocks[0].Data).toBe(btoa('hello'));
  });

  it('附件按钮选文件后发送 resource_link 块', async () => {
    api.pickFile.mockResolvedValue('D:\\docs\\a.txt');
    render(<ChatView chat={CHAT} active />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.attach') }));
    await screen.findByText('a.txt');
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => {
      expect(api.sendChatPromptBlocks).toHaveBeenCalledWith('c1', [
        expect.objectContaining({ Type: 'resource_link', URI: 'file:///D:/docs/a.txt', Name: 'a.txt' }),
      ]);
    });
  });

  it('移除附件 chip 后纯文本走 sendChatPromptDirect', async () => {
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    const file = new File(['x'], 'shot.png', { type: 'image/png' });
    fireEvent.paste(box, { clipboardData: { files: [file] } });
    await screen.findByText('shot.png');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.remove_attachment') }));
    expect(screen.queryByText('shot.png')).not.toBeInTheDocument();

    fireEvent.change(box, { target: { value: '纯文本' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', '纯文本');
  });

  it('Esc 关闭补全后继续输入可重新弹出', () => {
    useAppStore.setState({ chatCommands: { c1: [{ Name: 'plan', Description: '写计划' }] } });
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: '/' } });
    fireEvent.keyDown(box, { key: 'Escape' });
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    fireEvent.change(box, { target: { value: '/p' } });
    expect(screen.getByRole('listbox')).toBeInTheDocument();
  });

  it('粘贴超过上限的图片不产生 chip 并提示改用附件按钮', async () => {
    render(<ChatView chat={CHAT} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder')) as HTMLTextAreaElement;
    const file = new File(['tiny'], 'huge.png', { type: 'image/png' });
    Object.defineProperty(file, 'size', { value: 9 * 1024 * 1024 });
    fireEvent.paste(box, { clipboardData: { files: [file] } });
    await waitFor(() => {
      expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(true);
    });
    expect(screen.queryByText('huge.png')).not.toBeInTheDocument();
  });

  it('时间线 user 消息渲染附件 chips', () => {
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '看', seq: 1, attachments: [{ Name: 'a.txt' }, { MimeType: 'image/png' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);
    expect(screen.getByText('a.txt')).toBeInTheDocument();
    expect(screen.getByText(tt('ui.chat.attachment_image'))).toBeInTheDocument();
  });

  // ---- 附件 chip 点击：attachmentAction 分派 preview/default/local/external/none ----
  it('user 图片附件 chip（带 Path）点击打开 ImageLightbox', async () => {
    api.readChatAttachmentData.mockResolvedValue({
      Base64: 'iVBORw0KGgo=', Mime: 'image/png', Size: 12, AbsPath: 'D:\\cache\\shot.png',
    });
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '看图', seq: 1, attachments: [{ Name: 'shot.png', Kind: 'image', Path: 'D:\\cache\\shot.png' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByText('shot.png'));
    const img = await screen.findByRole('img');
    expect(img).toHaveAttribute('src', expect.stringMatching(/^data:image\/png;base64,/));
    expect(api.readChatAttachmentData).toHaveBeenCalledWith('D:\\cache\\shot.png');
  });

  it('active 由 true 变 false 后 lightbox 关闭，Portal 遮罩不残留', async () => {
    api.readChatAttachmentData.mockResolvedValue({
      Base64: 'iVBORw0KGgo=', Mime: 'image/png', Size: 12, AbsPath: 'D:\\cache\\shot.png',
    });
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '看图', seq: 1, attachments: [{ Name: 'shot.png', Kind: 'image', Path: 'D:\\cache\\shot.png' }] }],
      },
    });
    const { rerender } = render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByText('shot.png'));
    await screen.findByRole('img');
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    // 模拟切页签：ChatView 常驻挂载仅 hidden，Portal 渲染到 body 不受父级约束，
    // 须由组件在失活时回收预览状态
    rerender(<ChatView chat={CHAT} active={false} />);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
  });

  it('user file 附件（工作区内 file URI）点击调 openInDefaultApp', async () => {
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '文档', seq: 1, attachments: [{ Name: 'doc.pdf', Kind: 'file', URI: 'file:///D:/p/doc.pdf' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByText('doc.pdf'));
    await waitFor(() => expect(api.openInDefaultApp).toHaveBeenCalledWith('D:\\p', 'doc.pdf'));
    expect(api.readChatAttachmentData).not.toHaveBeenCalled();
  });

  it('气泡里的百分号编码文件名展示时还原为中文', () => {
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '请合并 %E6%A8%A1%E5%9D%97%E4%B8%8E%E6%95%B0%E6%8D%AE%E9%9C%80%E6%B1%82%E8%AF%B4%E6%98%8E.md', seq: 1 }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    expect(screen.getByText('请合并 模块与数据需求说明.md')).toBeInTheDocument();
    expect(screen.queryByText(/%E6%A8%A1/)).not.toBeInTheDocument();
  });

  it('assistant 消息附件 chips 渲染且可预览', async () => {
    api.readChatAttachmentData.mockResolvedValue({
      Base64: 'iVBORw0KGgo=', Mime: 'image/png', Size: 12, AbsPath: 'D:\\cache\\1.png',
    });
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'a1', type: 'assistant', text: '', seq: 2, attachments: [{ Name: '1.png', Kind: 'image', Path: 'D:\\cache\\1.png' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    // 此前 assistant 不渲染附件 chips
    fireEvent.click(screen.getByText('1.png'));
    await screen.findByRole('img');
    expect(api.readChatAttachmentData).toHaveBeenCalledWith('D:\\cache\\1.png');
  });

  it('旧 meta（仅 Name/MimeType）chip 点击无动作', () => {
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '旧数据', seq: 1, attachments: [{ Name: 'a.txt' }, { MimeType: 'image/png' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByText('a.txt'));
    fireEvent.click(screen.getByText(tt('ui.chat.attachment_image')));
    expect(api.readChatAttachmentData).not.toHaveBeenCalled();
    expect(api.openInDefaultApp).not.toHaveBeenCalled();
    expect(api.openLocalPath).not.toHaveBeenCalled();
    expect(api.openExternalURL).not.toHaveBeenCalled();
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
  });

  it('系统打开失败提示 attachment_open_failed', async () => {
    api.openInDefaultApp.mockRejectedValueOnce(new Error('no app'));
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '文档', seq: 1, attachments: [{ Name: 'doc.pdf', Kind: 'file', URI: 'file:///D:/p/doc.pdf' }] }],
      },
    });
    render(<ChatView chat={CHAT} active />);

    fireEvent.click(screen.getByText('doc.pdf'));
    await waitFor(() => {
      expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(true);
    });
  });

  it('点击文件夹附件（dir_not_openable）改走 onRevealInTree 定位且不报错', async () => {
    api.openInDefaultApp.mockRejectedValueOnce(new Error('err.files.dir_not_openable'));
    const onRevealInTree = vi.fn();
    useAppStore.setState({
      chatItems: {
        c1: [{ key: 'u1', type: 'user', text: '看下这个目录', seq: 1, attachments: [{ Name: '模块', Kind: 'file', URI: 'file:///D:/p/%E6%A8%A1%E5%9D%97' }] }],
      },
    });
    render(<ChatView chat={CHAT} active onRevealInTree={onRevealInTree} />);

    fireEvent.click(screen.getByText('模块'));
    await waitFor(() => expect(onRevealInTree).toHaveBeenCalledWith('D:\\p\\模块'));
    expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(false);
  });

  it('助手 Markdown 的 http 链接走系统打开', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'm2', type: 'assistant', text: '[x](https://ex.com)', seq: 2 }] },
    });
    render(<ChatView chat={CHAT} active />);
    fireEvent.click(screen.getByRole('link', { name: 'x' }));
    expect(api.openExternalURL).toHaveBeenCalledWith('https://ex.com');
  });

  // ---- 消息队列：running 时入队不出手，出队（回 ready）时才真正发送 ----
  it('running 时 Enter 发送入队而不调后端，队列条目展示在输入区上方', () => {
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    fireEvent.change(box, { target: { value: '排队消息' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPromptDirect).not.toHaveBeenCalled();
    const q = useAppStore.getState().chatQueues.c1;
    expect(q).toHaveLength(1);
    expect(q![0]!.text).toBe('排队消息');
    expect(screen.getByTestId('chat-queue')).toHaveTextContent('排队消息');
  });

  it('队列条目可撤回：点击 × 后从 store 与界面消失', () => {
    useAppStore.setState({ chatQueues: { c1: [{ id: 7, text: '待撤回' }] } });
    // 排队只发生在 running 期间；ready 首渲染沿会立即出队，故用 running 渲染
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    expect(screen.getByTestId('chat-queue')).toHaveTextContent('待撤回');
    fireEvent.click(screen.getByTestId('chat-queue-remove-7'));
    expect(useAppStore.getState().chatQueues.c1).toBeUndefined();
    expect(screen.queryByTestId('chat-queue')).not.toBeInTheDocument();
  });

  it('running 时带附件发送入队保留 blocks，出队前不发后端', async () => {
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    const file = new File(['x'], 'shot.png', { type: 'image/png' });
    fireEvent.paste(box, { clipboardData: { files: [file] } });
    // 粘贴附件经 FileReader 异步转 base64 后才进 chip，需等 chip 出现再发送
    await screen.findByText('shot.png');
    fireEvent.change(box, { target: { value: '看图' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    expect(api.sendChatPromptBlocks).not.toHaveBeenCalled();
    const q = useAppStore.getState().chatQueues.c1;
    expect(q![0]!.text).toBe('看图');
    expect(q![0]!.blocks).toHaveLength(2);
  });

  it('会话回 ready 时出队首条并真正发送，队列区移除该条', async () => {
    useAppStore.setState({ chatQueues: { c1: [{ id: 1, text: '第一条' }, { id: 2, text: '第二条' }] } });
    const { rerender } = render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    rerender(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', '第一条'));
    const q = useAppStore.getState().chatQueues.c1;
    expect(q).toHaveLength(1);
    expect(q![0]!.text).toBe('第二条');
  });

  it('出队后乐观置 running，多条排队时逐条出队', async () => {
    useAppStore.setState({ chatQueues: { c1: [{ id: 1, text: '第一条' }, { id: 2, text: '第二条' }] } });
    const { rerender } = render(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    // 首渲染即 ready 也算转换沿（启动期入队可能发生在首渲染前）
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledTimes(1));
    expect(useAppStore.getState().chats.find((c) => c.ID === 'c1')?.Status).toBe('running');
    expect(useAppStore.getState().chatQueues.c1![0]!.text).toBe('第二条');
    // 第一轮结束回 ready：先 running 再 ready，构成新的转换沿
    rerender(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    rerender(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledTimes(2));
    expect(useAppStore.getState().chatQueues.c1).toBeUndefined();
  });

  it('出队带 blocks 的消息走 sendChatPromptBlocks', async () => {
    useAppStore.setState({ chatQueues: { c1: [{ id: 1, text: '看图', blocks: [{ Type: 'image', Data: 'x', MimeType: 'image/png' }] }] } });
    render(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    await waitFor(() =>
      expect(api.sendChatPromptBlocks).toHaveBeenCalledWith('c1', [{ Type: 'image', Data: 'x', MimeType: 'image/png' }]),
    );
  });

  it('出队发送失败：提示错误、消息插回队首并置暂停标记', async () => {
    api.sendChatPromptDirect.mockRejectedValueOnce(new Error('boom'));
    useAppStore.setState({ chatQueues: { c1: [{ id: 1, text: '会失败的消息' }] } });
    render(<ChatView chat={{ ...CHAT, Status: 'ready' }} active />);
    await waitFor(() => {
      expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(true);
    });
    // 失败消息插回队首，用户可撤回或手动重试；自动出队暂停
    expect(useAppStore.getState().chatQueues.c1).toHaveLength(1);
    expect(useAppStore.getState().queuedPauseActive('c1')).toBe(true);
    expect(api.sendChatPromptDirect).toHaveBeenCalledTimes(1);
  });

  // 级联场景必须经 store 驱动链路复现：doSend 乐观置 running 与失败置 ready
  // 跨 promise 微任务，prop 序列为 ready→running→ready，直接 rerender 复现不了。
  function StoreDrivenParent({ active }: { active: boolean }) {
    const chats = useAppStore((s) => s.chats);
    const c = chats.find((x) => x.ID === 'c1') ?? null;
    if (!c) return null;
    return <ChatView chat={c} active={active} />;
  }

  it('出队失败后暂停自动出队：后续 ready 沿不再烧穿队列', async () => {
    api.sendChatPromptDirect.mockRejectedValue(new Error('boom'));
    useAppStore.setState({ chats: [{ ...CHAT, Status: 'running' }], chatQueues: { c1: [{ id: 1, text: '第一条' }, { id: 2, text: '第二条' }] } });
    render(<StoreDrivenParent active />);
    // turn_done：store 置 ready → 出队「第一条」→ 失败 → fail 置 ready 构成新沿
    useAppStore.getState().upsertChat({ ...CHAT, Status: 'ready' });
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledTimes(1));
    // 暂停标记必须拦住级联：失败条目插回队首，队列仍是两条（第一条 + 第二条）。
    // 等 fail 微任务跑完（requeue 完成）再手动发送，模拟真实时序。
    await waitFor(() => expect(useAppStore.getState().chatQueues.c1).toHaveLength(2));
    expect(api.sendChatPromptDirect).toHaveBeenCalledTimes(1);
    expect(useAppStore.getState().queuedPauseActive('c1')).toBe(true);
    // 用户手动发送一次即解除暂停（重新恢复自动出队）
    api.sendChatPromptDirect.mockResolvedValue(undefined);
    const box = screen.getByPlaceholderText(tt('ui.chat.input_placeholder'));
    fireEvent.change(box, { target: { value: '手动消息' } });
    fireEvent.keyDown(box, { key: 'Enter' });
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', '手动消息'));
    // 手动消息这轮结束回 ready：暂停已解除，插回队首的「第一条」自动重发，
    // 这次成功；它这轮结束后「第二条」跟着出队（两个 upsert 间 flush 防批处理吞沿）
    useAppStore.getState().upsertChat({ ...CHAT, Status: 'running' });
    await new Promise((r) => setTimeout(r, 0));
    useAppStore.getState().upsertChat({ ...CHAT, Status: 'ready' });
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', '第一条'));
    useAppStore.getState().upsertChat({ ...CHAT, Status: 'running' });
    await new Promise((r) => setTimeout(r, 0));
    useAppStore.getState().upsertChat({ ...CHAT, Status: 'ready' });
    await waitFor(() => expect(api.sendChatPromptDirect).toHaveBeenCalledWith('c1', '第二条'));
    expect(useAppStore.getState().chatQueues.c1).toBeUndefined();
  });

  it('纯附件消息入队后条目显示附件占位文案而非空白', () => {
    useAppStore.setState({ chatQueues: { c1: [{ id: 9, text: '', blocks: [{ Type: 'image', Data: 'x', MimeType: 'image/png' }] }] } });
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    expect(screen.getByTestId('chat-queue')).toHaveTextContent(tt('ui.chat.queue_attachment'));
  });

  // ---- 后端待发送队列：任何来源（AgentHub 等）入队的消息都要在输入区可见 ----
  it('挂载时回填后端队列，展示在本地队列之前', async () => {
    api.listChatQueue.mockResolvedValue([{ ID: '42', HubMsgID: '42', Text: 'Hub 排队' }]);
    useAppStore.setState({ chatQueues: { c1: [{ id: 1, text: '本地排队' }] } });
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    await waitFor(() => expect(api.listChatQueue).toHaveBeenCalledWith('c1'));
    const q = await screen.findByTestId('chat-queue');
    await waitFor(() => expect(q).toHaveTextContent('Hub 排队'));
    const text = q.textContent ?? '';
    expect(text.indexOf('Hub 排队')).toBeGreaterThanOrEqual(0);
    expect(text.indexOf('Hub 排队')).toBeLessThan(text.indexOf('本地排队'));
  });

  it('后端队列条目可撤销：点击 × 调 removeChatQueued 并立即消失', async () => {
    api.listChatQueue.mockResolvedValue([{ ID: '42', HubMsgID: '42', Text: '待撤销' }]);
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    await screen.findByText('待撤销');
    fireEvent.click(screen.getByTestId('chat-queue-remove-backend-42'));
    expect(api.removeChatQueued).toHaveBeenCalledWith('c1', '42');
    expect(screen.queryByText('待撤销')).not.toBeInTheDocument();
    expect(useAppStore.getState().chatBackendQueues.c1).toBeUndefined();
  });

  it('后端条目撤销失败：提示错误并重拉队列对齐', async () => {
    api.listChatQueue.mockResolvedValueOnce([{ ID: '42', HubMsgID: '42', Text: '可能已投递' }]);
    api.removeChatQueued.mockRejectedValueOnce(new Error('err.chat.queue_gone'));
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    await screen.findByText('可能已投递');
    fireEvent.click(screen.getByTestId('chat-queue-remove-backend-42'));
    await waitFor(() =>
      expect(useAppStore.getState().toasts.some((t) => t.tone === 'error')).toBe(true),
    );
    // 失败后重拉：后端已不在队列（投递竞态），镜像保持为空
    await waitFor(() => expect(api.listChatQueue).toHaveBeenCalledTimes(2));
    expect(useAppStore.getState().chatBackendQueues.c1).toBeUndefined();
  });

  it('挂载回填期间收到 chat:queue 事件时，丢弃过期快照不覆盖新状态', async () => {
    let resolveBackfill!: (items: { ID: string; Text: string }[]) => void;
    api.listChatQueue.mockReturnValue(
      new Promise((res) => {
        resolveBackfill = res;
      }),
    );
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    await waitFor(() => expect(api.listChatQueue).toHaveBeenCalledWith('c1'));

    // 回填未返回时 App 收到新事件：推进版本并写入新快照
    act(() => {
      useAppStore.getState().bumpChatQueueRev('c1');
      useAppStore.getState().setChatBackendQueue('c1', [{ ID: '43', Text: '新快照' }]);
    });
    await act(async () => {
      resolveBackfill([{ ID: '42', Text: '过期快照' }]);
    });

    expect(await screen.findByText('新快照')).toBeInTheDocument();
    expect(screen.queryByText('过期快照')).not.toBeInTheDocument();
    expect(useAppStore.getState().chatBackendQueues.c1?.map((it) => it.ID)).toEqual(['43']);
  });

  it('后端纯附件条目显示附件占位文案', async () => {
    api.listChatQueue.mockResolvedValue([
      { ID: 'q1', Text: '', Attachments: [{ MimeType: 'image/png' }] },
    ]);
    render(<ChatView chat={{ ...CHAT, Status: 'running' }} active />);
    await waitFor(() =>
      expect(screen.getByTestId('chat-queue')).toHaveTextContent(tt('ui.chat.queue_attachment')),
    );
  });

  it('exited 后端错误为已注册 wire key 时渲染翻译文案而非裸 key', () => {
    const { container } = render(
      <ChatView chat={{ ...CHAT, Status: 'exited', ExitCode: 1, Error: 'err.chat.gone' }} active />,
    );
    expect(container.textContent).toContain(tt('err.chat.gone'));
    expect(container.textContent).not.toContain('err.chat.gone');
  });

  // assistant 气泡此前裸渲染 ReactMarkdown，Tailwind preflight 把表格边框清零，
  // 表格挤成一团；须与 AgentHub 同口径套 markdownBubbleClass。
  it('assistant 表格走共享 markdown 样式（边框/宽度）', () => {
    useAppStore.setState({
      chatItems: { c1: [{ key: 'm3', type: 'assistant', text: '| a | b |\n| - | - |\n| 1 | 2 |', seq: 3 }] },
    });
    const { container } = render(<ChatView chat={CHAT} active />);
    const table = container.querySelector('table');
    expect(table).not.toBeNull();
    const wrapper = table!.closest('div');
    expect(wrapper?.className).toContain(markdownBubbleClass);
  });

  it('助手 Markdown 相对路径打开工作区文件', () => {
    const seen: unknown[] = [];
    const onOpen = (e: Event) => seen.push((e as CustomEvent).detail);
    window.addEventListener(OPEN_FILE_EVENT, onOpen);
    useAppStore.setState({
      chatItems: { c1: [{ key: 'm2', type: 'assistant', text: '[r](./README.md)', seq: 2 }] },
    });
    render(<ChatView chat={CHAT} active />);
    fireEvent.click(screen.getByRole('link', { name: 'r' }));
    window.removeEventListener(OPEN_FILE_EVENT, onOpen);
    expect(seen).toEqual([{ workspace: 'D:\\p', path: 'D:\\p\\README.md' }]);
  });

  // body 默认 user-select:none；可读正文容器须带 selectable，侧栏根节点不加
  it('消息正文、思考与工具输出容器带 selectable，侧栏根节点不带', () => {
    useAppStore.setState({
      chatItems: {
        c1: [
          { key: 'm1', type: 'user', text: '用户句', seq: 1 },
          { key: 'm2', type: 'assistant', text: '助手句', seq: 2 },
          { key: 'th1', type: 'thought', text: '思考句', seq: 3 },
          {
            key: 't1',
            type: 'tool',
            seq: 4,
            tool: {
              ToolCallID: 'tc1',
              Title: '读',
              Kind: 'read',
              Status: 'completed',
              Content: [{ type: 'content', content: { type: 'text', text: '工具输出' } }],
            },
          },
        ],
      },
    });
    const { container } = render(<ChatView chat={CHAT} active />);
    const root = container.querySelector('[data-drop-zone="chat:c1"]');
    expect(root).not.toBeNull();
    expect(root).not.toHaveClass('selectable');

    expect(screen.getByText('用户句').closest('.selectable')).not.toBeNull();
    expect(screen.getByText('助手句').closest('.selectable')).not.toBeNull();
    // 思考默认折叠，展开正文再断言可选中
    fireEvent.click(screen.getByTestId('chat-thought-toggle'));
    expect(screen.getByTestId('chat-thought-body').closest('.selectable')).not.toBeNull();
    // 工具完成后默认折叠，展开正文再断言可选中
    fireEvent.click(screen.getByTestId('chat-tool-toggle'));
    expect(screen.getByTestId('chat-tool-body').closest('.selectable')).not.toBeNull();
  });

  it('模型与参数控件和附件/发送同处底部操作行', async () => {
    api.listChatModels.mockResolvedValue({
      Current: 'm1',
      Models: [{ ID: 'm1', Name: 'Sonnet' }],
    });
    api.listChatConfigOptions.mockResolvedValue({
      Options: [
        { ID: 'mode', Name: 'Session Mode', Type: 'select', Current: 'build', Options: [
          { Value: 'build', Name: 'build' }, { Value: 'plan', Name: 'plan' },
        ] },
      ],
    });
    render(<ChatView chat={CHAT} active />);

    const row = await screen.findByTestId('chat-action-row');
    const controls = await screen.findByTestId('chat-config-controls');
    expect(row).toContainElement(controls);
    expect(row).toContainElement(screen.getByRole('button', { name: tt('ui.chat.attach') }));
    expect(row).toContainElement(screen.getByRole('button', { name: tt('ui.chat.send') }));
    expect(within(controls).getByText(tt('ui.chat.model_label'))).toBeInTheDocument();
    expect(within(controls).getByRole('button', { name: new RegExp(tt('ui.chat.model_label')) })).toBeInTheDocument();
    expect(within(controls).getByRole('button', { name: /Session Mode/ })).toBeInTheDocument();
    expect(screen.getAllByTestId('chat-config-controls')).toHaveLength(1);
  });

  it('无模型与参数时不渲染配置区，附件/发送仍可用', async () => {
    render(<ChatView chat={CHAT} active />);
    await waitFor(() => expect(api.listChatModels).toHaveBeenCalledWith('c1'));

    expect(screen.queryByTestId('chat-config-controls')).not.toBeInTheDocument();
    const row = screen.getByTestId('chat-action-row');
    expect(within(row).getByRole('button', { name: tt('ui.chat.attach') })).toBeInTheDocument();
    expect(within(row).getByRole('button', { name: tt('ui.chat.send') })).toBeInTheDocument();
  });

  it('渲染并切换 mode 配置项', async () => {
    api.listChatConfigOptions.mockResolvedValue({
      Options: [
        { ID: 'model', Name: 'Model', Type: 'select', Current: 'm1', Options: [] },
        { ID: 'mode', Name: 'Session Mode', Type: 'select', Current: 'build', Options: [
          { Value: 'build', Name: 'build' }, { Value: 'plan', Name: 'plan' },
        ] },
      ],
    });
    render(<ChatView chat={CHAT} active />);
    const btn = await screen.findByRole('button', { name: /Session Mode/ });
    fireEvent.pointerDown(btn, { button: 0, ctrlKey: false });
    const item = await screen.findByRole('menuitem', { name: 'plan' });
    fireEvent.pointerDown(item);
    fireEvent.click(item);
    await waitFor(() => expect(api.setChatConfigOption).toHaveBeenCalledWith('c1', 'mode', 'plan'));
  });

  it('多个配置项可依次打开并分别切换，互不干扰', async () => {
    api.listChatConfigOptions.mockResolvedValue({
      Options: [
        { ID: 'mode', Name: 'Session Mode', Type: 'select', Current: 'build', Options: [
          { Value: 'build', Name: 'build' }, { Value: 'plan', Name: 'plan' },
        ] },
        { ID: 'effort', Name: 'Reasoning Effort', Type: 'select', Current: 'low', Options: [
          { Value: 'low', Name: 'low' }, { Value: 'high', Name: 'high' },
        ] },
      ],
    });
    render(<ChatView chat={CHAT} active />);

    const modeBtn = await screen.findByRole('button', { name: /Session Mode/ });
    fireEvent.pointerDown(modeBtn, { button: 0, ctrlKey: false });
    const plan = await screen.findByRole('menuitem', { name: 'plan' });
    fireEvent.pointerDown(plan);
    fireEvent.click(plan);
    await waitFor(() => expect(api.setChatConfigOption).toHaveBeenCalledWith('c1', 'mode', 'plan'));

    const effortBtn = screen.getByRole('button', { name: /Reasoning Effort/ });
    fireEvent.pointerDown(effortBtn, { button: 0, ctrlKey: false });
    const high = await screen.findByRole('menuitem', { name: 'high' });
    fireEvent.pointerDown(high);
    fireEvent.click(high);
    await waitFor(() => expect(api.setChatConfigOption).toHaveBeenCalledWith('c1', 'effort', 'high'));
  });

  it('elicitation 表单提交 accept 与内容', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r1', SessionID: 's1', Message: 'Which package manager?',
      Fields: [{ Key: 'pm', Kind: 'select', Required: true, Options: [{ Value: 'bun', Title: 'Bun' }] }],
    } } });
    render(<ChatView chat={CHAT} active />);
    fireEvent.change(screen.getByLabelText('pm'), { target: { value: 'bun' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_submit') }));
    await waitFor(() => expect(api.respondChatElicitation).toHaveBeenCalledWith('c1', 'r1', 'accept', { pm: 'bun' }));
  });

  it('elicitation 拒绝发送 decline', () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r2', SessionID: 's1', Message: 'Q', Fields: [],
    } } });
    render(<ChatView chat={CHAT} active />);
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_decline') }));
    expect(api.respondChatElicitation).toHaveBeenCalledWith('c1', 'r2', 'decline', {});
  });

  it('elicitation 必填为空时禁用提交，填写后启用', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r3', SessionID: 's1', Message: 'Name?',
      Fields: [{ Key: 'name', Kind: 'text', Required: true }],
    } } });
    render(<ChatView chat={CHAT} active />);
    const submit = () => screen.getByRole('button', { name: tt('ui.chat.elicitation_submit') });
    expect(submit()).toBeDisabled();
    fireEvent.change(screen.getByLabelText('name'), { target: { value: '   ' } });
    expect(submit()).toBeDisabled();
    fireEvent.change(screen.getByLabelText('name'), { target: { value: 'abc' } });
    await waitFor(() => expect(submit()).toBeEnabled());
  });

  it('elicitation 提交时数字转 Number、布尔转 Boolean 并跳过空的可选项', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r4', SessionID: 's1', Message: 'Details',
      Fields: [
        { Key: 'count', Kind: 'number' },
        { Key: 'ratio', Kind: 'integer' },
        { Key: 'flag', Kind: 'boolean' },
        { Key: 'note', Kind: 'text' },
      ],
    } } });
    render(<ChatView chat={CHAT} active />);
    fireEvent.change(screen.getByLabelText('count'), { target: { value: '3' } });
    fireEvent.change(screen.getByLabelText('ratio'), { target: { value: '2' } });
    fireEvent.click(screen.getByLabelText('flag'));
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_submit') }));
    await waitFor(() =>
      expect(api.respondChatElicitation).toHaveBeenCalledWith('c1', 'r4', 'accept', {
        count: 3, ratio: 2, flag: true,
      }),
    );
  });

  it('elicitation Esc 取消时通知后端 cancel 并清空表单', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r5', SessionID: 's1', Message: 'Q', Fields: [],
    } } });
    render(<ChatView chat={CHAT} active />);
    const dialog = screen.getByRole('dialog');
    fireEvent.keyDown(dialog, { key: 'Escape' });
    await waitFor(() => expect(api.cancelChatElicitation).toHaveBeenCalledWith('c1', 'r5'));
    expect(useAppStore.getState().chatElicitations.c1 ?? null).toBeNull();
  });

  const CLAUDE_FIELDS = [
    { Key: 'question_0', Kind: 'select' as const, Options: [{ Value: 'Bun', Title: 'Bun' }, { Value: 'npm', Title: 'npm' }] },
    { Key: 'question_0_custom', Kind: 'text' as const, Title: 'Other' },
  ];

  it('elicitation Other 伴随文本框默认隐藏，点击切换按钮后展开并可提交', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r6', SessionID: 's1', Message: 'Which package manager?',
      Fields: [...CLAUDE_FIELDS],
    } } });
    render(<ChatView chat={CHAT} active />);
    // 默认隐藏：下拉在，Other 输入框不在
    expect(screen.getByLabelText('question_0')).toBeInTheDocument();
    expect(screen.queryByLabelText('Other')).not.toBeInTheDocument();
    // 点击切换按钮后展开；收起再展开，已填内容保留
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_other') }));
    fireEvent.change(screen.getByLabelText('Other'), { target: { value: 'pnpm' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_other') }));
    expect(screen.queryByLabelText('Other')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_other') }));
    expect(screen.getByLabelText('Other')).toHaveValue('pnpm');
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_submit') }));
    await waitFor(() => expect(api.respondChatElicitation).toHaveBeenCalledWith('c1', 'r6', 'accept', { question_0_custom: 'pnpm' }));
  });

  it('elicitation 多选伴随文本框默认隐藏，展开后提交并入', async () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'ra', SessionID: 's1', Message: 'Pick',
      Fields: [
        { Key: 'question_0', Kind: 'multiselect', Options: [{ Value: 'A' }, { Value: 'B' }] },
        { Key: 'question_0_custom', Kind: 'text', Title: 'Other' },
      ],
    } } });
    render(<ChatView chat={CHAT} active />);
    expect(screen.queryByLabelText('Other')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_other') }));
    fireEvent.click(screen.getByLabelText('question_0:A'));
    fireEvent.change(screen.getByLabelText('Other'), { target: { value: 'C' } });
    fireEvent.click(screen.getByRole('button', { name: tt('ui.chat.elicitation_submit') }));
    await waitFor(() => expect(api.respondChatElicitation).toHaveBeenCalledWith('c1', 'ra', 'accept', { question_0: ['A'], question_0_custom: 'C' }));
  });

  it('elicitation 下拉选中 other 类选项时自动展开文本框', () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r7', SessionID: 's1', Message: 'Q',
      Fields: [
        { Key: 'q', Kind: 'select', Options: [{ Value: 'A' }, { Value: 'Other', Title: 'Other' }] },
        { Key: 'q_custom', Kind: 'text', Title: 'Other' },
      ],
    } } });
    render(<ChatView chat={CHAT} active />);
    expect(screen.queryByLabelText('Other')).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('q'), { target: { value: 'Other' } });
    expect(screen.getByLabelText('Other')).toBeInTheDocument();
  });

  it('elicitation 无伴随字段的独立文本框照常常驻渲染', () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r8', SessionID: 's1', Message: 'Q',
      Fields: [
        { Key: 'q', Kind: 'select', Options: [{ Value: 'A' }, { Value: 'Other' }] },
        { Key: 'note', Kind: 'text', Title: 'Notes' },
      ],
    } } });
    render(<ChatView chat={CHAT} active />);
    // 独立文本字段不被误绑成伴随字段，仍常驻渲染
    expect(screen.getByLabelText('note')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('q'), { target: { value: 'Other' } });
    // 无伴随字段：不出现名为 Other 的输入框，note 仍是唯一文本框
    expect(screen.queryByLabelText('Other')).not.toBeInTheDocument();
    expect(screen.getByLabelText('note')).toBeInTheDocument();
  });

  it('反问弹窗标题显示项目名与会话标题', () => {
    useAppStore.setState({ chatElicitations: { c1: {
      RequestID: 'r9', SessionID: 's1', Message: 'Q', Fields: [],
    } } });
    render(<ChatView chat={CHAT} active />);
    // CHAT fixture：Workspace=D:\p（目录名 p）+ Title=新会话 → 「p · 新会话」
    expect(screen.getByText('p · 新会话')).toBeInTheDocument();
  });
});
