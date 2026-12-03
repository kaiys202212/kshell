import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

const notify = vi.fn();

interface OverlayEvent {
  Seq: number;
  Width: number;
  Height: number;
}

const listeners: ((p: OverlayEvent) => void)[] = [];

const api = vi.hoisted(() => ({
  getScreenshotOverlay: vi.fn(),
  commitScreenshotOverlay: vi.fn(),
  cancelScreenshotOverlay: vi.fn(),
  captureEditorReady: vi.fn(),
  getCaptureSnapshot: vi.fn().mockResolvedValue(null),
}));

vi.mock('../state/store', () => ({
  useAppStore: (selector: (s: { notify: typeof notify }) => unknown) => selector({ notify }),
}));

vi.mock('../lib/api', () => ({
  ...api,
  onCaptureOverlay: (cb: (p: OverlayEvent) => void) => {
    listeners.push(cb);
    return () => {
      const i = listeners.indexOf(cb);
      if (i >= 0) listeners.splice(i, 1);
    };
  },
}));

import CaptureOverlayHost from './CaptureOverlayHost';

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
  fillText: vi.fn(),
  save: vi.fn(),
  restore: vi.fn(),
  translate: vi.fn(),
};

function fireOverlay(p: OverlayEvent) {
  for (const cb of [...listeners]) cb(p);
}

const blob = new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' });

beforeEach(() => {
  vi.clearAllMocks();
  // 视口与快照一致（10x10），指针坐标即快照坐标。
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 10 });
  Object.defineProperty(window, 'innerHeight', { configurable: true, value: 10 });
  listeners.length = 0;
  api.cancelScreenshotOverlay.mockResolvedValue(undefined);
  api.commitScreenshotOverlay.mockResolvedValue({});
  api.getCaptureSnapshot.mockResolvedValue(null);
  api.getScreenshotOverlay.mockResolvedValue({ Seq: 7, Width: 10, Height: 10, URL: '/capture-snapshot.png?seq=7' });
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, blob: async () => blob })));
  vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ close: vi.fn() })));
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctxStub as unknown as CanvasRenderingContext2D);
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((cb: BlobCallback) => {
    cb(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }));
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('CaptureOverlayHost', () => {
  it('capture:overlay 后按资源地址取图并挂载浮层', async () => {
    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 7, Width: 10, Height: 10 });

    expect(await screen.findByTestId('capture-overlay')).toBeInTheDocument();
    expect(api.getScreenshotOverlay).toHaveBeenCalledWith(7);
    expect(fetch).toHaveBeenCalledWith('/capture-snapshot.png?seq=7', { cache: 'no-store' });
    // 浮层挂载后才通知后端显示窗口。
    await waitFor(() => expect(api.captureEditorReady).toHaveBeenCalledTimes(1));
  });

  it('连续截图时释放上一张 bitmap', async () => {
    const first = { close: vi.fn() };
    const second = { close: vi.fn() };
    vi.mocked(createImageBitmap as unknown as (b: Blob) => Promise<{ close: () => void }>)
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(second);
    api.getScreenshotOverlay.mockResolvedValueOnce({ Seq: 1, Width: 10, Height: 10, URL: '/a.png?seq=1' });
    api.getScreenshotOverlay.mockResolvedValueOnce({ Seq: 2, Width: 10, Height: 10, URL: '/a.png?seq=2' });

    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 1, Width: 10, Height: 10 });
    await waitFor(() => expect(screen.getByTestId('capture-overlay')).toBeInTheDocument());

    fireOverlay({ Seq: 2, Width: 10, Height: 10 });
    await waitFor(() => expect(api.getScreenshotOverlay).toHaveBeenCalledWith(2));
    await waitFor(() => expect(first.close).toHaveBeenCalledTimes(1));
  });

  it('取图失败时取消后端 pending，避免后续截图卡 busy', async () => {
    api.getScreenshotOverlay.mockRejectedValue(new Error('err.capture.edit_expired|x'));

    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 3, Width: 10, Height: 10 });

    await waitFor(() => expect(notify).toHaveBeenCalledTimes(1));
    expect(api.cancelScreenshotOverlay).toHaveBeenCalledWith(3);
    expect(screen.queryByTestId('capture-overlay')).toBeNull();
  });

  it('快照资源 404 时也按失败收口', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, blob: async () => blob })));
    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 4, Width: 10, Height: 10 });
    await waitFor(() => expect(api.cancelScreenshotOverlay).toHaveBeenCalledWith(4));
    expect(screen.queryByTestId('capture-overlay')).toBeNull();
  });

  it('提交成功后关闭浮层', async () => {
    api.getScreenshotOverlay.mockResolvedValue({ Seq: 5, Width: 10, Height: 10, URL: '/capture-snapshot.png?seq=5' });
    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 5, Width: 10, Height: 10 });
    const root = await screen.findByTestId('capture-overlay');
    vi.spyOn(root, 'getBoundingClientRect').mockReturnValue({
      left: 0,
      top: 0,
      width: 10,
      height: 10,
      right: 10,
      bottom: 10,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    } as DOMRect);

    fireEvent.pointerDown(root, { clientX: 1, clientY: 1, pointerId: 1 });
    fireEvent.pointerMove(root, { clientX: 9, clientY: 9, pointerId: 1 });
    fireEvent.pointerUp(root, { clientX: 9, clientY: 9, pointerId: 1 });
    fireEvent.click(await screen.findByTestId('capture-overlay-attach'));

    await waitFor(() => expect(api.commitScreenshotOverlay).toHaveBeenCalledTimes(1));
    expect(vi.mocked(api.commitScreenshotOverlay).mock.calls[0][0]).toBe(5);
    await waitFor(() => expect(screen.queryByTestId('capture-overlay')).toBeNull());
  });

  it('提交遇过期 seq：提示后关闭浮层', async () => {
    api.getScreenshotOverlay.mockResolvedValue({ Seq: 6, Width: 10, Height: 10, URL: '/capture-snapshot.png?seq=6' });
    api.commitScreenshotOverlay.mockRejectedValue(new Error('err.capture.edit_expired|stale'));
    render(<CaptureOverlayHost />);
    fireOverlay({ Seq: 6, Width: 10, Height: 10 });
    const root = await screen.findByTestId('capture-overlay');
    vi.spyOn(root, 'getBoundingClientRect').mockReturnValue({
      left: 0,
      top: 0,
      width: 10,
      height: 10,
      right: 10,
      bottom: 10,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    } as DOMRect);

    fireEvent.pointerDown(root, { clientX: 1, clientY: 1, pointerId: 1 });
    fireEvent.pointerMove(root, { clientX: 9, clientY: 9, pointerId: 1 });
    fireEvent.pointerUp(root, { clientX: 9, clientY: 9, pointerId: 1 });
    fireEvent.click(await screen.findByTestId('capture-overlay-attach'));

    await waitFor(() => expect(screen.queryByTestId('capture-overlay')).toBeNull());
    expect(notify).toHaveBeenCalledTimes(1);
  });

  it('原生窗挂载后补拉丢失的 capture:overlay', async () => {
    api.getCaptureSnapshot.mockResolvedValue({
      state: 'overlay',
      overlaySeq: 9,
      overlayWidth: 10,
      overlayHeight: 10,
      gifPreview: null,
    });
    api.getScreenshotOverlay.mockResolvedValue({ Seq: 9, Width: 10, Height: 10, URL: '/capture-snapshot.png?seq=9' });

    render(<CaptureOverlayHost />);
    // 不触发事件，仅靠挂载补拉。
    await waitFor(() => expect(api.getScreenshotOverlay).toHaveBeenCalledWith(9));
    await waitFor(() => expect(screen.getByTestId('capture-overlay')).toBeInTheDocument());
  });
});
