import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

const notify = vi.fn();
vi.mock('../state/store', () => ({
  useAppStore: (selector: (s: { notify: typeof notify }) => unknown) => selector({ notify }),
}));

import CaptureOverlay from './CaptureOverlay';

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
};

/** 浮层根节点的视口：1000x800，快照同为 1000x800（1:1，便于断言快照像素）。 */
function mockRoot() {
  const root = screen.getByTestId('capture-overlay');
  vi.spyOn(root, 'getBoundingClientRect').mockReturnValue({
    left: 0,
    top: 0,
    width: 1000,
    height: 800,
    right: 1000,
    bottom: 800,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  } as DOMRect);
  Object.defineProperty(root, 'clientWidth', { configurable: true, value: 1000 });
  Object.defineProperty(root, 'clientHeight', { configurable: true, value: 800 });
  return root;
}

beforeEach(() => {
  vi.clearAllMocks();
  // 视口固定 1000x800 且与快照 1:1，指针坐标即快照坐标（jsdom 默认视口会造成比例漂移）。
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1000 });
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 });
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctxStub as unknown as CanvasRenderingContext2D);
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((cb: BlobCallback) => {
    cb(new Blob([new Uint8Array([7, 8, 9])], { type: 'image/png' }));
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderOverlay(over: { onCommit?: (b64: string, deliver: string) => Promise<void>; onCancel?: () => void } = {}) {
  const onCommit = over.onCommit ?? vi.fn().mockResolvedValue(undefined);
  const onCancel = over.onCancel ?? vi.fn();
  render(<CaptureOverlay width={1000} height={800} image={{} as CanvasImageSource} onCommit={onCommit} onCancel={onCancel} />);
  return { onCommit, onCancel, root: mockRoot() };
}

/** 从 (x0,y0) 拖到 (x1,y1) 建选区。 */
function dragSelect(root: HTMLElement, x0: number, y0: number, x1: number, y1: number) {
  fireEvent.pointerDown(root, { clientX: x0, clientY: y0, pointerId: 1 });
  fireEvent.pointerMove(root, { clientX: x1, clientY: y1, pointerId: 1 });
  fireEvent.pointerUp(root, { clientX: x1, clientY: y1, pointerId: 1 });
}

describe('CaptureOverlay', () => {
  it('无选区时显示操作提示，不显示工具条', () => {
    renderOverlay();
    expect(screen.getByTestId('capture-overlay-hint')).toBeInTheDocument();
    expect(screen.queryByTestId('capture-overlay-toolbar')).toBeNull();
  });

  it('拖拽建立选区后显示尺寸提示、8 个控制点与浮动工具条', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 220);

    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 120'));
    for (const id of ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w']) {
      expect(screen.getByTestId(`capture-overlay-handle-${id}`)).toBeInTheDocument();
    }
    expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument();
    expect(screen.queryByTestId('capture-overlay-hint')).toBeNull();
  });

  it('点一下不拖拽不产生选区', () => {
    const { root } = renderOverlay();
    dragSelect(root, 50, 50, 50, 50);
    expect(screen.queryByTestId('capture-overlay-size')).toBeNull();
  });

  it('拖动选区内部移动选区（select 工具）', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 200);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 100'));

    fireEvent.pointerDown(root, { clientX: 200, clientY: 150, pointerId: 1 });
    fireEvent.pointerMove(root, { clientX: 250, clientY: 180, pointerId: 1 });
    fireEvent.pointerUp(root, { clientX: 250, clientY: 180, pointerId: 1 });
    // 移动不改变尺寸。
    expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 100');
  });

  it('拖右下控制点缩放选区', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 200);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 100'));

    fireEvent.pointerDown(root, { clientX: 300, clientY: 200, pointerId: 1 });
    fireEvent.pointerMove(root, { clientX: 400, clientY: 260, pointerId: 1 });
    fireEvent.pointerUp(root, { clientX: 400, clientY: 260, pointerId: 1 });
    expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('300 × 160');
  });

  it('方向键微调选区位置（Shift 走 10px）', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 200);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 100'));

    fireEvent.keyDown(root, { key: 'ArrowRight' });
    fireEvent.keyDown(root, { key: 'ArrowDown', shiftKey: true });
    // 尺寸不变，位置变化不体现在尺寸文案；用截图帧左边缘来验证。
    await waitFor(() => {
      const frame = screen.getByTestId('capture-overlay-sel-frame');
      expect(frame.getAttribute('x')).toBe('101');
      expect(frame.getAttribute('y')).toBe('110');
    });
  });

  it('确认时导出选区裁剪图并以 attach 提交', async () => {
    const { onCommit, root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 200);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('200 × 100'));

    fireEvent.click(screen.getByTestId('capture-overlay-attach'));
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(vi.mocked(onCommit).mock.calls[0][0]).toBe('BwgJ');
    expect(vi.mocked(onCommit).mock.calls[0][1]).toBe('attach');
  });

  it.each([
    ['c', 'copy'],
    ['s', 'save'],
  ])('Ctrl+%s 以 %s 提交', async (key, deliver) => {
    const { onCommit, root } = renderOverlay();
    dragSelect(root, 10, 10, 110, 60);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('100 × 50'));

    fireEvent.keyDown(root, { key, ctrlKey: true });
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(vi.mocked(onCommit).mock.calls[0][1]).toBe(deliver);
  });

  it('Enter 等同添加到输入框', async () => {
    const { onCommit, root } = renderOverlay();
    dragSelect(root, 10, 10, 110, 60);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-size')).toBeInTheDocument());
    fireEvent.keyDown(root, { key: 'Enter' });
    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(vi.mocked(onCommit).mock.calls[0][1]).toBe('attach');
  });

  it('无选区时确认按钮禁用、快捷键不提交', async () => {
    const { onCommit } = renderOverlay();
    expect(screen.queryByTestId('capture-overlay-attach')).toBeNull();
    fireEvent.keyDown(screen.getByTestId('capture-overlay'), { key: 'Enter' });
    expect(onCommit).not.toHaveBeenCalled();
  });

  it('提交失败：提示错误并保持浮层打开可重试', async () => {
    const onCommit = vi.fn().mockRejectedValue(new Error('err.capture.save_failed|x'));
    const { root } = renderOverlay({ onCommit });
    dragSelect(root, 10, 10, 110, 60);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-attach')).not.toBeDisabled());

    fireEvent.click(screen.getByTestId('capture-overlay-attach'));
    await waitFor(() => expect(notify).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('capture-overlay')).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId('capture-overlay-attach')).not.toBeDisabled());
  });

  it('Esc 取消；右键同样取消', () => {
    const { onCancel } = renderOverlay();
    fireEvent.keyDown(screen.getByTestId('capture-overlay'), { key: 'Escape' });
    expect(onCancel).toHaveBeenCalledTimes(1);
    fireEvent.contextMenu(screen.getByTestId('capture-overlay'));
    expect(onCancel).toHaveBeenCalledTimes(2);
  });

  it('文字工具：选区内点击出现输入框，Enter 提交后可撤销', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 400, 300);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('capture-overlay-tool-text'));
    fireEvent.pointerDown(root, { clientX: 150, clientY: 150, pointerId: 1 });
    const input = await screen.findByTestId('capture-overlay-text-input');
    fireEvent.change(input, { target: { value: '你好' } });
    fireEvent.keyDown(input, { key: 'Enter' });

    await waitFor(() => expect(screen.queryByTestId('capture-overlay-text-input')).toBeNull());
    expect(screen.getByTestId('capture-overlay-undo')).not.toBeDisabled();
    expect(ctxStub.fillText).toHaveBeenCalledWith('你好', expect.any(Number), expect.any(Number));
  });

  it('文字输入中 Esc 只放弃输入，不退出浮层', async () => {
    const { onCancel, root } = renderOverlay();
    dragSelect(root, 100, 100, 400, 300);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('capture-overlay-tool-text'));
    fireEvent.pointerDown(root, { clientX: 150, clientY: 150, pointerId: 1 });
    const input = await screen.findByTestId('capture-overlay-text-input');
    fireEvent.keyDown(input, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByTestId('capture-overlay-text-input')).toBeNull());
    expect(onCancel).not.toHaveBeenCalled();
  });

  it('画矩形后 Ctrl+Z 撤销、Ctrl+Y 重做', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 400, 300);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('capture-overlay-tool-rect'));
    fireEvent.pointerDown(root, { clientX: 150, clientY: 150, pointerId: 1 });
    fireEvent.pointerMove(root, { clientX: 250, clientY: 220, pointerId: 1 });
    fireEvent.pointerUp(root, { clientX: 250, clientY: 220, pointerId: 1 });

    const undo = screen.getByTestId('capture-overlay-undo');
    expect(undo).not.toBeDisabled();
    fireEvent.click(undo);
    expect(screen.getByTestId('capture-overlay-redo')).not.toBeDisabled();
    fireEvent.click(screen.getByTestId('capture-overlay-redo'));
    expect(screen.getByTestId('capture-overlay-undo')).not.toBeDisabled();
  });

  it('点确认时未提交的文字也进入导出图', async () => {
    const { onCommit, root } = renderOverlay();
    dragSelect(root, 100, 100, 400, 300);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('capture-overlay-tool-text'));
    fireEvent.pointerDown(root, { clientX: 150, clientY: 160, pointerId: 1 });
    const input = await screen.findByTestId('capture-overlay-text-input');
    fireEvent.change(input, { target: { value: '未提交' } });
    fireEvent.click(screen.getByTestId('capture-overlay-attach'));

    await waitFor(() => expect(onCommit).toHaveBeenCalledTimes(1));
    expect(ctxStub.fillText).toHaveBeenCalledWith('未提交', expect.any(Number), expect.any(Number));
  });

  it('遮罩在选区内开洞（evenodd）', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 300, 200);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-mask')).toBeInTheDocument());
    const path = screen.getByTestId('capture-overlay-mask').querySelector('path');
    expect(path?.getAttribute('fill-rule')).toBe('evenodd');
  });

  it('工具条按钮不触发选区拖拽（停止冒泡）', async () => {
    const { root } = renderOverlay();
    dragSelect(root, 100, 100, 400, 300);
    await waitFor(() => expect(screen.getByTestId('capture-overlay-toolbar')).toBeInTheDocument());
    // 点工具条空白处不应开始新选区。
    fireEvent.pointerDown(screen.getByTestId('capture-overlay-toolbar'), { clientX: 420, clientY: 310, pointerId: 1 });
    expect(screen.getByTestId('capture-overlay-size')).toHaveTextContent('300 × 200');
  });
});
