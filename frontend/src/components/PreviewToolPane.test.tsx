import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import i18next from 'i18next';
import PreviewToolPane, { toolTermLabel } from './PreviewToolPane';
import type { TerminalInfo } from '../lib/api';
import { tt } from '../test/i18n';

vi.mock('./TerminalView', () => ({
  default: ({ term, active }: { term: TerminalInfo; active: boolean }) => (
    <div data-testid={`terminal-${term.ID}`} data-active={String(active)} />
  ),
}));

afterEach(cleanup);

function term(over: Partial<TerminalInfo>): TerminalInfo {
  return {
    ID: 't1',
    Kind: 'shell',
    SessionID: '',
    Workspace: 'D:\\proj',
    Title: '终端',
    ToolID: '',
    Status: 'running',
    ExitCode: 0,
    Cols: 80,
    Rows: 24,
    ...over,
  };
}

describe('toolTermLabel', () => {
  it('本地 shell 按顺序编号，SSH 用标题', () => {
    const list = [
      term({ ID: 'a', Kind: 'shell' }),
      term({ ID: 'b', Kind: 'shell' }),
      term({ ID: 'c', Kind: 'ssh', Title: '生产机' }),
    ];
    expect(toolTermLabel(list, list[0], i18next.t)).toBe(tt('ui.terminal.label'));
    expect(toolTermLabel(list, list[1], i18next.t)).toBe(
      tt('ui.terminal.label_n').replace('{{n}}', '2'),
    );
    expect(toolTermLabel(list, list[2], i18next.t)).toBe('生产机');
  });

  it('手动重命名优先于自动标题', () => {
    const list = [term({ ID: 'a', Prompted: true, Title: 'npm test' })];
    expect(toolTermLabel(list, list[0], i18next.t, '  单元测试  ')).toBe('单元测试');
    expect(toolTermLabel(list, list[0], i18next.t, '   ')).toBe('npm test');
  });
});

describe('PreviewToolPane', () => {
  it('渲染 +，点 + 触发 onNewShell', () => {
    const onNewShell = vi.fn();
    render(
      <PreviewToolPane
        terms={[]}
        active
        subTab=""
        onSubTab={() => {}}
        onCloseTerminal={() => {}}
        onNewShell={onNewShell}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: tt('ui.terminal.new') }));
    expect(onNewShell).toHaveBeenCalled();
  });

  it('切换终端子页签并显示 TerminalView', () => {
    const onSubTab = vi.fn();
    const t = term({ ID: 'sh1' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={onSubTab}
        onCloseTerminal={() => {}}
        onNewShell={() => {}}
      />,
    );
    expect(screen.getByTestId('terminal-sh1')).toHaveAttribute('data-active', 'true');
    fireEvent.click(screen.getByRole('tab', { name: tt('ui.terminal.label') }));
    expect(onSubTab).toHaveBeenCalledWith('sh1');
  });

  it('关闭按钮调用 onCloseTerminal', () => {
    const onClose = vi.fn();
    const t = term({ ID: 'sh1' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={() => {}}
        onCloseTerminal={onClose}
        onNewShell={() => {}}
      />,
    );
    fireEvent.click(
      screen.getByRole('button', {
        name: tt('ui.terminal.close_tab').replace('{{label}}', tt('ui.terminal.label')),
      }),
    );
    expect(onClose).toHaveBeenCalledWith('sh1');
  });

  it('双击页签改名：Enter 提交，空串表示恢复自动标题', () => {
    const onRename = vi.fn();
    const t = term({ ID: 'sh1', Prompted: true, Title: 'npm run dev' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={() => {}}
        onCloseTerminal={() => {}}
        onNewShell={() => {}}
        onRename={onRename}
      />,
    );
    fireEvent.doubleClick(screen.getByRole('tab', { name: 'npm run dev' }));
    const input = screen.getByRole('textbox');
    input.focus();
    fireEvent.change(input, { target: { value: '开发服务器' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onRename).toHaveBeenCalledWith('sh1', '开发服务器');
  });

  it('双击页签改名：Escape 不提交', () => {
    const onRename = vi.fn();
    const t = term({ ID: 'sh1', Prompted: true, Title: 'npm run dev' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={() => {}}
        onCloseTerminal={() => {}}
        onNewShell={() => {}}
        onRename={onRename}
      />,
    );
    fireEvent.doubleClick(screen.getByRole('tab', { name: 'npm run dev' }));
    const input = screen.getByRole('textbox');
    fireEvent.change(input, { target: { value: '不会生效' } });
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(onRename).not.toHaveBeenCalled();
    // 回到展示态
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('终端页签 hover 提示说明可双击重命名', () => {
    const t = term({ ID: 'sh1', Prompted: true, Title: 'npm run dev' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={() => {}}
        onCloseTerminal={() => {}}
        onNewShell={() => {}}
        onRename={vi.fn()}
      />,
    );
    expect(screen.getByRole('tab', { name: 'npm run dev' })).toHaveAttribute(
      'title',
      tt('ui.terminal.rename_hint').replace('{{label}}', 'npm run dev'),
    );
  });

  it('titles 覆盖展示标签', () => {
    const t = term({ ID: 'sh1', Prompted: true, Title: 'npm run dev' });
    render(
      <PreviewToolPane
        terms={[t]}
        active
        subTab="sh1"
        onSubTab={() => {}}
        onCloseTerminal={() => {}}
        onNewShell={() => {}}
        titles={{ sh1: '开发服务器' }}
      />,
    );
    expect(screen.getByRole('tab', { name: '开发服务器' })).toBeInTheDocument();
  });
});
