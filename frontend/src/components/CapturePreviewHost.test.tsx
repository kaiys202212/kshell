import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

const notify = vi.fn();

type PreviewEvent = { Kind: string; Path: string; Width: number; Height: number };
const listeners: ((p: PreviewEvent) => void)[] = [];

const api = vi.hoisted(() => ({
  getGifPreview: vi.fn(),
  commitGifPreview: vi.fn(),
  closeGifPreview: vi.fn(),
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
  onCaptureGifPreview: (cb: (p: PreviewEvent) => void) => {
    listeners.push(cb);
    return () => {
      const i = listeners.indexOf(cb);
      if (i >= 0) listeners.splice(i, 1);
    };
  },
}));

import CapturePreviewHost from './CapturePreviewHost';

function firePreview(p: PreviewEvent) {
  for (const cb of listeners.slice()) cb(p);
}

beforeEach(() => {
  vi.clearAllMocks();
  listeners.length = 0;
  api.closeGifPreview.mockResolvedValue(undefined);
  api.commitGifPreview.mockResolvedValue({});
  api.getGifPreview.mockResolvedValue({ Base64: 'AAAA', Mime: 'image/gif', Size: 4, AbsPath: 'C:/x.gif' });
  // clearAllMocks 会清掉声明处的默认实现，这里补回「补拉快照默认空」。
  api.getCaptureSnapshot.mockResolvedValue(null);
});

afterEach(() => cleanup());

describe('CapturePreviewHost', () => {
  it('收到 capture:gifpreview 后拉数据并渲染预览', async () => {
    render(<CapturePreviewHost />);
    firePreview({ Kind: 'gif', Path: 'C:/x.gif', Width: 100, Height: 80 });

    await waitFor(() => expect(api.getGifPreview).toHaveBeenCalledTimes(1));
    const img = await screen.findByTestId('gif-preview-image');
    expect(img).toHaveAttribute('src', 'data:image/gif;base64,AAAA');
    // 预览挂载后才通知后端显示浮窗。
    await waitFor(() => expect(api.captureEditorReady).toHaveBeenCalledTimes(1));
  });

  it('添加到输入框：调 commitGifPreview(attach) 后卸载', async () => {
    render(<CapturePreviewHost />);
    firePreview({ Kind: 'gif', Path: 'C:/x.gif', Width: 100, Height: 80 });
    fireEvent.click(await screen.findByTestId('gif-preview-attach'));

    await waitFor(() => expect(api.commitGifPreview).toHaveBeenCalledWith('attach'));
    await waitFor(() => expect(screen.queryByTestId('gif-preview')).toBeNull());
  });

  it('关闭：调 closeGifPreview 并发卸载', async () => {
    render(<CapturePreviewHost />);
    firePreview({ Kind: 'gif', Path: 'C:/x.gif', Width: 100, Height: 80 });
    fireEvent.click(await screen.findByTestId('gif-preview-close'));

    await waitFor(() => expect(api.closeGifPreview).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId('gif-preview')).toBeNull();
  });

  it('拉数据失败：提示并退出', async () => {
    api.getGifPreview.mockRejectedValueOnce(new Error('err.capture.preview_expired|x'));
    render(<CapturePreviewHost />);
    firePreview({ Kind: 'gif', Path: 'C:/x.gif', Width: 100, Height: 80 });

    await waitFor(() => expect(notify).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(api.closeGifPreview).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId('gif-preview')).toBeNull();
  });

  it('原生窗挂载后主动拉取快照补发丢失的 capture:gifpreview', async () => {
    api.getCaptureSnapshot.mockResolvedValue({
      state: 'gifpreview',
      editSeq: 0,
      editWidth: 0,
      editHeight: 0,
      gifPreview: { Kind: 'gif', Path: 'C:/x.gif', Width: 100, Height: 80 },
    });
    render(<CapturePreviewHost />);
    // 不触发 capture:gifpreview 事件，仅靠挂载补拉。
    await waitFor(() => expect(api.getGifPreview).toHaveBeenCalledTimes(1));
    await screen.findByTestId('gif-preview-image');
  });
});
