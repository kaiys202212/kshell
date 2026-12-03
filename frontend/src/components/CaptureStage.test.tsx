import { describe, expect, it, vi } from 'vitest';
import { render } from '@testing-library/react';

// CaptureStage 只负责装载截图浮层/预览宿主并接线拖拽/语言；子宿主较重，
// 这里 mock 掉，验证「挂载了两个宿主 + 调用了 getLanguage + 拖拽触发 RPC」。
vi.mock('./CaptureOverlayHost', () => ({ default: () => <div data-testid="overlay-host" /> }));
vi.mock('./CapturePreviewHost', () => ({ default: () => <div data-testid="preview-host" /> }));
vi.mock('./ui/toaster', () => ({ Toaster: () => <div data-testid="toaster" /> }));

const getLanguage = vi.fn().mockResolvedValue({ resolved: 'en', options: [] });
vi.mock('../lib/api', () => ({ getLanguage: () => getLanguage() }));

const postRpc = vi.fn();
vi.mock('../lib/captureBridge', () => ({ postRpc: (...a: unknown[]) => postRpc(...a) }));

import CaptureStage from './CaptureStage';

describe('CaptureStage', () => {
  it('挂载截图浮层/预览宿主与 toast，并拉取语言', async () => {
    const { findByTestId } = render(<CaptureStage />);
    expect(await findByTestId('overlay-host')).toBeTruthy();
    expect(await findByTestId('preview-host')).toBeTruthy();
    expect(await findByTestId('toaster')).toBeTruthy();
    expect(getLanguage).toHaveBeenCalled();
  });

  it('在 .kshell-drag 区域按下主键触发原生拖动 RPC，no-drag 区域不触发', async () => {
    const { container } = render(
      <div>
        <div className="kshell-drag" data-testid="bar">
          <span data-testid="bar-body">拖我</span>
        </div>
        <button className="kshell-no-drag" data-testid="btn">别拖</button>
      </div>,
    );
    // CaptureStage 的拖拽监听挂在 document 上，渲染一次即已注册。
    render(<CaptureStage />);
    postRpc.mockClear();

    const body = container.querySelector('[data-testid="bar-body"]')!;
    body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
    expect(postRpc).toHaveBeenCalledWith('CaptureStartDrag', []);

    postRpc.mockClear();
    const btn = container.querySelector('[data-testid="btn"]')!;
    btn.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
    expect(postRpc).not.toHaveBeenCalled();
  });
});
