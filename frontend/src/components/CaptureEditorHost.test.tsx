import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

const notify = vi.fn();

interface EditEvent {
  Seq: number;
  Width: number;
  Height: number;
}

const listeners: ((p: EditEvent) => void)[] = [];

const api = vi.hoisted(() => ({
  getScreenshotEdit: vi.fn(),
  commitScreenshotEdit: vi.fn(),
  cancelScreenshotEdit: vi.fn(),
  resizeCaptureEditorWindow: vi.fn(),
  captureEditorReady: vi.fn(),
  // 原生窗挂载补拉当前态；默认空，等价无操作（不干扰既有事件驱动用例）。
  getCaptureSnapshot: vi.fn().mockResolvedValue(null),
}));

vi.mock('../state/store', () => ({
  useAppStore: (selector: (s: { notify: typeof notify }) => unknown) => selector({ notify }),
}));

vi.mock('../lib/api', () => ({
  ...api,
  // 订阅回调由用例手动触发，模拟后端 capture:edit 推送。
  onCaptureEdit: (cb: (p: EditEvent) => void) => {
    listeners.push(cb);
    return () => {
      const i = listeners.indexOf(cb);
      if (i >= 0) listeners.splice(i, 1);
    };
  },
}));

import CaptureEditorHost from './CaptureEditorHost';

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
  getImageData: vi.fn(() => ({ width: 10, height: 10, data: new Uint8ClampedArray(10 * 10 * 4) })),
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

function fireEdit(p: EditEvent) {
  for (const cb of [...listeners]) cb(p);
}

beforeEach(() => {
  vi.clearAllMocks();
  listeners.length = 0;
  api.cancelScreenshotEdit.mockResolvedValue(undefined);
  // clearAllMocks 会清掉声明处的默认实现，这里补回「补拉快照默认空」。
  api.getCaptureSnapshot.mockResolvedValue(null);
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctxStub as unknown as CanvasRenderingContext2D);
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((cb: BlobCallback) => {
    cb(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }));
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('CaptureEditorHost', () => {
  it('capture:edit 后拉图并挂载编辑器', async () => {
    const bitmap = { close: vi.fn() };
    vi.stubGlobal('createImageBitmap', vi.fn(async () => bitmap));
    api.getScreenshotEdit.mockResolvedValue({ Seq: 7, Width: 10, Height: 10, PNG: 'AQID' });

    render(<CaptureEditorHost />);
    fireEdit({ Seq: 7, Width: 10, Height: 10 });

    await waitFor(() => expect(screen.getByTestId('capture-editor')).toBeInTheDocument());
    expect(api.getScreenshotEdit).toHaveBeenCalledWith(7);
    // 编辑器挂载后才通知后端显示浮窗（后端进入时保持隐藏，靠这一次握手显示）。
    await waitFor(() => expect(api.captureEditorReady).toHaveBeenCalledTimes(1));
  });

  it('新截图复用宿主时释放上一张 bitmap', async () => {
    const first = { close: vi.fn() };
    const second = { close: vi.fn() };
    const create = vi
      .fn()
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(second);
    vi.stubGlobal('createImageBitmap', create);
    api.getScreenshotEdit.mockResolvedValue({ Seq: 1, Width: 10, Height: 10, PNG: 'AQID' });

    render(<CaptureEditorHost />);
    fireEdit({ Seq: 1, Width: 10, Height: 10 });
    await waitFor(() => expect(screen.getByTestId('capture-editor')).toBeInTheDocument());

    fireEdit({ Seq: 2, Width: 10, Height: 10 });
    await waitFor(() => expect(api.getScreenshotEdit).toHaveBeenCalledWith(2));
    await waitFor(() => expect(first.close).toHaveBeenCalledTimes(1));
  });

  it('拉图失败时取消后端 pending，避免后续截图卡在 busy', async () => {
    api.getScreenshotEdit.mockRejectedValue(new Error('err.capture.edit_expired|x'));

    render(<CaptureEditorHost />);
    fireEdit({ Seq: 3, Width: 10, Height: 10 });

    await waitFor(() => expect(notify).toHaveBeenCalledTimes(1));
    expect(api.cancelScreenshotEdit).toHaveBeenCalledWith(3);
    expect(screen.queryByTestId('capture-editor')).toBeNull();
  });

  it('提交成功后调用后端并关闭编辑器', async () => {
    vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ close: vi.fn() })));
    api.getScreenshotEdit.mockResolvedValue({ Seq: 5, Width: 10, Height: 10, PNG: 'AQID' });
    api.commitScreenshotEdit.mockResolvedValue({});

    render(<CaptureEditorHost />);
    fireEdit({ Seq: 5, Width: 10, Height: 10 });
    fireEvent.click(await screen.findByTestId('capture-editor-done'));

    await waitFor(() => expect(api.commitScreenshotEdit).toHaveBeenCalledWith(5, 'AQID', 'attach'));
    await waitFor(() => expect(screen.queryByTestId('capture-editor')).toBeNull());
  });

  it('提交遇过期 seq：提示后关闭编辑器，不再无限重试', async () => {
    vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ close: vi.fn() })));
    api.getScreenshotEdit.mockResolvedValue({ Seq: 6, Width: 10, Height: 10, PNG: 'AQID' });
    api.commitScreenshotEdit.mockRejectedValue(new Error('err.capture.edit_expired|stale'));

    render(<CaptureEditorHost />);
    fireEdit({ Seq: 6, Width: 10, Height: 10 });
    fireEvent.click(await screen.findByTestId('capture-editor-done'));

    await waitFor(() => expect(screen.queryByTestId('capture-editor')).toBeNull());
    expect(notify).toHaveBeenCalledTimes(1);
  });

  it('原生窗挂载后主动拉取快照补发丢失的 capture:edit', async () => {
    vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ close: vi.fn() })));
    api.getCaptureSnapshot.mockResolvedValue({
      state: 'editing',
      editSeq: 9,
      editWidth: 10,
      editHeight: 10,
      gifPreview: null,
    });
    api.getScreenshotEdit.mockResolvedValue({ Seq: 9, Width: 10, Height: 10, PNG: 'AQID' });

    render(<CaptureEditorHost />);
    // 不触发 capture:edit 事件，仅靠挂载补拉。
    await waitFor(() => expect(api.getScreenshotEdit).toHaveBeenCalledWith(9));
    await waitFor(() => expect(screen.getByTestId('capture-editor')).toBeInTheDocument());
  });
});
