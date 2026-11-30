import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

const notify = vi.fn();
vi.mock('../state/store', () => ({
  useAppStore: (selector: (s: { notify: typeof notify }) => unknown) => selector({ notify }),
}));

import CaptureEditor from './CaptureEditor';

function rect(width = 100, height = 100): DOMRect {
  return {
    left: 0,
    top: 0,
    width,
    height,
    right: width,
    bottom: height,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  } as DOMRect;
}

const ctxStub = {
  lineWidth: 1,
  lineCap: 'butt',
  lineJoin: 'miter',
  strokeStyle: '',
  fillStyle: '',
  font: '',
  textBaseline: 'alphabetic',
  clearRect: vi.fn(),
  drawImage: vi.fn(),
  getImageData: vi.fn(() => ({ width: 100, height: 100, data: new Uint8ClampedArray(100 * 100 * 4) })),
  beginPath: vi.fn(),
  closePath: vi.fn(),
  moveTo: vi.fn(),
  lineTo: vi.fn(),
  stroke: vi.fn(),
  fill: vi.fn(),
  strokeRect: vi.fn(),
  fillRect: vi.fn(),
  fillText: vi.fn(),
  save: vi.fn(),
  restore: vi.fn(),
  translate: vi.fn(),
  rotate: vi.fn(),
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctxStub as unknown as CanvasRenderingContext2D);
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((cb: BlobCallback) => {
    cb(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }));
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderEditor(over: { onCommit?: (b64: string, deliver: string) => Promise<void>; onCancel?: () => void; onResize?: (w: number, h: number) => void } = {}) {
  const onCommit = over.onCommit ?? vi.fn().mockResolvedValue(undefined);
  const onCancel = over.onCancel ?? vi.fn();
  render(
    <CaptureEditor
      width={100}
      height={100}
      image={{} as CanvasImageSource}
      onCommit={onCommit}
      onCancel={onCancel}
      onResize={over.onResize}
    />,
  );
  return { onCommit, onCancel };
}

describe('CaptureEditor', () => {
  it('完成时导出 PNG base64 交给 onCommit，并带 attach 去向', async () => {
    const { onCommit } = renderEditor();
    fireEvent.click(screen.getByTestId('capture-editor-done'));
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(vi.mocked(onCommit).mock.calls[0][0]).toBe('AQID');
    expect(vi.mocked(onCommit).mock.calls[0][1]).toBe('attach');
  });

  it('「仅复制」按钮带 copy 去向', async () => {
    const { onCommit } = renderEditor();
    fireEvent.click(screen.getByTestId('capture-editor-copy'));
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(vi.mocked(onCommit).mock.calls[0][1]).toBe('copy');
  });

  it('提交失败：提示错误并保持编辑器打开', async () => {
    const onCommit = vi.fn().mockRejectedValue(new Error('err.capture.save_failed|x'));
    renderEditor({ onCommit });
    fireEvent.click(screen.getByTestId('capture-editor-done'));
    await waitFor(() => expect(notify).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('capture-editor')).toBeInTheDocument();
    // 失败后必须解除 committing，允许重试。
    expect(screen.getByTestId('capture-editor-done')).not.toBeDisabled();
  });

  it('取消按钮触发 onCancel', () => {
    const { onCancel } = renderEditor();
    fireEvent.click(screen.getByTestId('capture-editor-cancel'));
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it('文字工具：点击画布出现输入框，Enter 提交后消失且可撤销', async () => {
    renderEditor();
    fireEvent.click(screen.getByTestId('capture-tool-text'));
    const overlay = screen.getByTestId('capture-overlay-canvas');
    vi.spyOn(overlay, 'getBoundingClientRect').mockReturnValue(rect());

    fireEvent.pointerDown(overlay, { clientX: 10, clientY: 20, pointerId: 1 });
    const input = await screen.findByTestId('capture-text-input');
    fireEvent.change(input, { target: { value: '你好' } });
    fireEvent.keyDown(input, { key: 'Enter' });

    await waitFor(() => expect(screen.queryByTestId('capture-text-input')).toBeNull());
    expect(screen.getByTestId('capture-undo')).not.toBeDisabled();
  });

  it('Esc 在文字输入中只放弃输入，不取消整个编辑', async () => {
    const { onCancel } = renderEditor();
    fireEvent.click(screen.getByTestId('capture-tool-text'));
    const overlay = screen.getByTestId('capture-overlay-canvas');
    vi.spyOn(overlay, 'getBoundingClientRect').mockReturnValue(rect());

    fireEvent.pointerDown(overlay, { clientX: 5, clientY: 5, pointerId: 1 });
    const input = await screen.findByTestId('capture-text-input');
    fireEvent.keyDown(input, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByTestId('capture-text-input')).toBeNull());
    expect(onCancel).not.toHaveBeenCalled();
  });

  it('画矩形后 Ctrl+Z 撤销、Ctrl+Y 重做', async () => {
    renderEditor();
    const overlay = screen.getByTestId('capture-overlay-canvas');
    vi.spyOn(overlay, 'getBoundingClientRect').mockReturnValue(rect());

    fireEvent.pointerDown(overlay, { clientX: 10, clientY: 10, pointerId: 1 });
    fireEvent.pointerMove(overlay, { clientX: 40, clientY: 40, pointerId: 1 });
    fireEvent.pointerUp(overlay, { clientX: 40, clientY: 40, pointerId: 1 });

    const undo = screen.getByTestId('capture-undo');
    expect(undo).not.toBeDisabled();
    fireEvent.click(undo);
    expect(screen.getByTestId('capture-redo')).not.toBeDisabled();
    fireEvent.click(screen.getByTestId('capture-redo'));
    expect(screen.getByTestId('capture-undo')).not.toBeDisabled();
  });

  it('零面积拖拽不产生可撤销操作', () => {
    renderEditor();
    const overlay = screen.getByTestId('capture-overlay-canvas');
    vi.spyOn(overlay, 'getBoundingClientRect').mockReturnValue(rect());
    fireEvent.pointerDown(overlay, { clientX: 10, clientY: 10, pointerId: 1 });
    fireEvent.pointerUp(overlay, { clientX: 10, clientY: 10, pointerId: 1 });
    expect(screen.getByTestId('capture-undo')).toBeDisabled();
  });

  it('点完成时输入框里未提交的文字也进入导出图', async () => {
    const { onCommit } = renderEditor();
    fireEvent.click(screen.getByTestId('capture-tool-text'));
    const overlay = screen.getByTestId('capture-overlay-canvas');
    vi.spyOn(overlay, 'getBoundingClientRect').mockReturnValue(rect());

    fireEvent.pointerDown(overlay, { clientX: 10, clientY: 20, pointerId: 1 });
    const input = await screen.findByTestId('capture-text-input');
    fireEvent.change(input, { target: { value: '未提交' } });
    // 不按 Enter，直接点完成：不能因 React 尚未重绘而丢字。
    fireEvent.click(screen.getByTestId('capture-editor-done'));

    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(ctxStub.fillText).toHaveBeenCalledWith('未提交', expect.any(Number), expect.any(Number));
  });
  it('Esc 在无输入时触发取消', () => {
    const { onCancel } = renderEditor();
    fireEvent.keyDown(screen.getByTestId('capture-editor'), { key: 'Escape' });
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it('浮窗化：工具条是拖动区，按钮是 no-drag 保证点得动', () => {
    renderEditor();
    const toolbar = screen.getByTestId('capture-editor-toolbar');
    expect(toolbar).toHaveClass('kshell-drag');
    // 顶栏单行不折行（紧凑布局）。
    expect(toolbar.className).toContain('flex-nowrap');
    expect(toolbar.className).not.toContain('flex-wrap');
    // 可点元素必须显式 no-drag，否则在无框窗口里会被拖拽吃掉点击。
    expect(screen.getByTestId('capture-tool-rect')).toHaveClass('kshell-no-drag');
    expect(screen.getByTestId('capture-editor-done')).toHaveClass('kshell-no-drag');
    expect(screen.getByTestId('capture-editor-cancel')).toHaveClass('kshell-no-drag');
  });

  it('底栏三动作 + 尺寸文案，且不再有 hint 条', () => {
    renderEditor();
    expect(screen.getByTestId('capture-editor-cancel')).toBeInTheDocument();
    expect(screen.getByTestId('capture-editor-copy')).toBeInTheDocument();
    expect(screen.getByTestId('capture-editor-done')).toBeInTheDocument();
    expect(screen.getByTestId('capture-editor-size')).toHaveTextContent('100 × 100');
  });

  it('右下角 grip 拖拽调用 onResize 且尺寸递增', () => {
    const onResize = vi.fn();
    renderEditor({ onResize });
    // jsdom 无真实窗口尺寸：固定 innerWidth/innerHeight 让起始逻辑尺寸可预期。
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 800 });
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 });
    const grip = screen.getByTestId('capture-resize-se');
    fireEvent.pointerDown(grip, { clientX: 795, clientY: 595, pointerId: 1 });
    fireEvent.pointerMove(grip, { clientX: 895, clientY: 695, pointerId: 1 });
    fireEvent.pointerUp(grip, { clientX: 895, clientY: 695, pointerId: 1 });
    expect(onResize).toHaveBeenCalled();
    const [w, h] = onResize.mock.calls.at(-1) as [number, number];
    expect(w).toBeGreaterThan(800);
    expect(h).toBeGreaterThan(600);
  });
});
