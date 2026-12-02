// 自绘标题栏测试：页签切换/关闭、设置按钮贴最右（在页签之后、窗口控件之前）、
// 自绘窗口控件走 Wails runtime、双击标题栏空白处最大化。
// Wails runtime 整体打桩：这些函数在纯 jsdom 里不存在。
import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import TitleBar, { PROJECT_TAB_MIME } from './TitleBar';
import { SETTINGS_TAB_ID, useAppStore } from '../state/store';
import { tt } from '../test/i18n';


const runtime = vi.hoisted(() => ({
  WindowMinimise: vi.fn(),
  WindowToggleMaximise: vi.fn(),
  WindowIsMaximised: vi.fn(() => Promise.resolve(false)),
  Quit: vi.fn(),
}));
vi.mock('../../wailsjs/runtime/runtime', () => runtime);

const tabs = [
  { id: 'D:\\proj-a', name: 'proj-a' },
  { id: 'D:\\proj-b', name: 'proj-b' },
];

function setup(props: Partial<React.ComponentProps<typeof TitleBar>> = {}) {
  const onSelectTab = vi.fn();
  const onCloseTab = vi.fn();
  render(
    <TitleBar
      tabs={tabs}
      activeTabId={null}
      onSelectTab={onSelectTab}
      onCloseTab={onCloseTab}
      {...props}
    />,
  );
  return { onSelectTab, onCloseTab };
}

afterEach(cleanup);

beforeEach(() => {
  vi.clearAllMocks();
  runtime.WindowIsMaximised.mockResolvedValue(false);
  useAppStore.setState({
    chats: [],
    terminals: [],
    chatPermissions: {},
    terminalBusy: {},
  });
});


describe('TitleBar', () => {
  it('品牌区显示 Capybara 名称与卡皮巴拉图标', () => {
    setup();

    expect(screen.getByText('Capybara')).toBeInTheDocument();
    const icon = screen.getByRole('img', { name: 'Capybara' });
    expect(icon).toHaveAttribute('src', '/appicon.png');
  });

  it('渲染首页 / 工作区页签 / 设置 / 三个窗口控件', () => {
    setup();

    expect(screen.getByRole('button', { name: tt('ui.titlebar.home') })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'proj-a' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'proj-b' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: tt('ui.titlebar.settings') })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: tt('ui.titlebar.minimize') })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: tt('ui.titlebar.maximize') })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: tt('ui.titlebar.close') })).toBeInTheDocument();
  });

  it('设置按钮排在页签之后、窗口控件之前（贴最右语义）', () => {
    setup();

    const settings = screen.getByRole('button', { name: tt('ui.titlebar.settings') });
    const lastTab = screen.getByRole('button', { name: 'proj-b' });
    const minimise = screen.getByRole('button', { name: tt('ui.titlebar.minimize') });

    // compareDocumentPosition：settings 在 lastTab 之后（DOCUMENT_POSITION_PRECEDING 位）
    expect(lastTab.compareDocumentPosition(settings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(settings.compareDocumentPosition(minimise) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('传 onSwapSide 时在「设置」左侧渲染带文字的换边按钮并回调', () => {
    const onSwapSide = vi.fn();
    setup({ onSwapSide });

    const btn = screen.getByRole('button', { name: tt('ui.titlebar.swap_sidebar') });
    const settings = screen.getByRole('button', { name: tt('ui.titlebar.settings') });
    // 按钮在设置页签之前（DOCUMENT_POSITION_PRECEDING：settings 相对 btn 是 following）
    expect(btn.compareDocumentPosition(settings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // 带可见文字，不只是一个孤零零的图标
    expect(btn).toHaveTextContent(tt('ui.titlebar.swap_sidebar_short'));
    // 标题栏可拖动，按钮必须 no-drag 才点得动
    expect(btn).toHaveClass('kshell-no-drag');

    fireEvent.click(btn);
    expect(onSwapSide).toHaveBeenCalledTimes(1);
  });

  it('未传 onSwapSide 时不渲染换边按钮', () => {
    setup();
    expect(screen.queryByRole('button', { name: tt('ui.titlebar.swap_sidebar') })).not.toBeInTheDocument();
  });

  it('点页签回调 onSelectTab（首页回 null），点关闭钮回调 onCloseTab', () => {    const { onSelectTab, onCloseTab } = setup();

    fireEvent.click(screen.getByRole('button', { name: 'proj-a' }));
    expect(onSelectTab).toHaveBeenCalledWith('D:\\proj-a');

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.home') }));
    expect(onSelectTab).toHaveBeenCalledWith(null);

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.settings') }));
    expect(onSelectTab).toHaveBeenCalledWith(SETTINGS_TAB_ID);

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.close_tab').replace('{{name}}', 'proj-a') }));
    expect(onCloseTab).toHaveBeenCalledWith('D:\\proj-a');
    expect(onSelectTab).toHaveBeenCalledTimes(3); // 关闭钮不触发选中
  });

  it('点工作区页签的右侧/空白区域也能切换（此前只有名称按钮可点）', () => {
    const { onSelectTab } = setup();
    const wrapper = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;

    fireEvent.click(wrapper);
    expect(onSelectTab).toHaveBeenCalledWith('D:\\proj-a');
  });

  it('点关闭钮只关闭、不顺带选中该页签', () => {
    const { onSelectTab, onCloseTab } = setup();
    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.close_tab').replace('{{name}}', 'proj-a') }));

    expect(onCloseTab).toHaveBeenCalledWith('D:\\proj-a');
    expect(onSelectTab).not.toHaveBeenCalled();
  });

  it('工作区页签中键关闭，左键不关闭', () => {
    const { onCloseTab } = setup();
    const wrapper = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;

    fireEvent(wrapper, new MouseEvent('auxclick', { button: 0, bubbles: true }));
    expect(onCloseTab).not.toHaveBeenCalled();

    fireEvent(wrapper, new MouseEvent('auxclick', { button: 1, bubbles: true }));
    expect(onCloseTab).toHaveBeenCalledWith('D:\\proj-a');
  });

  it('窗口控件调用 Wails runtime：最小化 / 最大化切换 / 关闭=Quit（经 BeforeClose 分流）', () => {
    setup();

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.minimize') }));
    expect(runtime.WindowMinimise).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.maximize') }));
    expect(runtime.WindowToggleMaximise).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: tt('ui.titlebar.close') }));
    expect(runtime.Quit).toHaveBeenCalledTimes(1);
  });

  it('已最大化时按钮语义变为「还原」（WindowIsMaximised 查询结果驱动）', async () => {
    runtime.WindowIsMaximised.mockResolvedValue(true);
    setup();

    expect(await screen.findByRole('button', { name: tt('ui.titlebar.restore') })).toBeInTheDocument();
  });

  it('双击标题栏空白处最大化；双击页签不触发', () => {
    setup();

    fireEvent.doubleClick(screen.getByRole('button', { name: tt('ui.titlebar.home') }));
    expect(runtime.WindowToggleMaximise).not.toHaveBeenCalled();

    // 双击拖拽区（nav 容器本身，非按钮）
    const nav = screen.getByLabelText(tt('ui.titlebar.tabs_aria'));
    fireEvent.doubleClick(nav);
    expect(runtime.WindowToggleMaximise).toHaveBeenCalledTimes(1);
  });

  it('WindowIsMaximised 在非 Wails 环境（未返回 Promise）时不抛错', async () => {
    runtime.WindowIsMaximised.mockReturnValue(undefined as never);
    setup();

    await waitFor(() => expect(screen.getByRole('button', { name: tt('ui.titlebar.maximize') })).toBeInTheDocument());
  });

  it('工作区有 running 会话时项目页签出现旋转「执行中」图标', () => {
    useAppStore.setState({
      chats: [
        {
          ID: 'c1',
          Kind: 'new',
          SessionID: '',
          Workspace: 'D:\\proj-a',
          Title: '忙',
          ToolID: 'claude',
          Status: 'running',
          ExitCode: 0,
          Error: '',
        },
      ],
    });
    setup();
    const wrapper = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;
    expect(wrapper.querySelector('[aria-label="' + tt('ui.agent_activity.running') + '"]')).toBeTruthy();
    // 另一项目无工作态
    const other = screen.getByRole('button', { name: 'proj-b' }).closest('div.group')!;
    expect(other.querySelector('[aria-label="' + tt('ui.agent_activity.running') + '"]')).toBeNull();
  });

  it('工作区页签使用加宽 max-w-48', () => {
    setup();
    const wrapper = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;
    expect(wrapper.className).toMatch(/max-w-48/);
  });

  it('拖动项目页签排序：回调 onReorderTabs(from, to)', () => {
    const onReorderTabs = vi.fn();
    setup({ onReorderTabs });
    const from = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;
    const to = screen.getByRole('button', { name: 'proj-b' }).closest('div.group')!;

    fireEvent.dragStart(from, {
      dataTransfer: { setData: vi.fn(), effectAllowed: 'move', types: [PROJECT_TAB_MIME] },
    });
    // jsdom 的 dataTransfer 在 dragStart/drop 之间不共享，手动在 drop 注入
    fireEvent.drop(to, {
      dataTransfer: {
        types: [PROJECT_TAB_MIME],
        getData: (mime: string) => (mime === PROJECT_TAB_MIME ? 'D:\\proj-a' : ''),
      },
    });

    expect(onReorderTabs).toHaveBeenCalledWith('D:\\proj-a', 'D:\\proj-b');
  });

  it('拖动中源页签半透明；未传 onReorderTabs 时不可拖动', () => {
    const onReorderTabs = vi.fn();
    setup({ onReorderTabs });
    const from = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;
    expect(from).toHaveAttribute('draggable', 'true');
    fireEvent.dragStart(from, {
      dataTransfer: { setData: vi.fn(), effectAllowed: 'move', types: [PROJECT_TAB_MIME] },
    });
    expect(from.className).toMatch(/opacity-50/);
    fireEvent.dragEnd(from);
    expect(from.className).not.toMatch(/opacity-50/);

    cleanup();
    setup();
    const plain = screen.getByRole('button', { name: 'proj-a' }).closest('div.group')!;
    expect(plain).toHaveAttribute('draggable', 'false');
  });
});
