import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';

import GifPreview from './GifPreview';

afterEach(() => cleanup());

describe('GifPreview', () => {
  it('渲染 GIF <img> 与尺寸文案', () => {
    render(<GifPreview width={320} height={240} src="data:image/gif;base64,AAAA" onClose={vi.fn()} onCommit={vi.fn()} />);
    expect(screen.getByTestId('gif-preview-image')).toHaveAttribute('src', 'data:image/gif;base64,AAAA');
    expect(screen.getByTestId('gif-preview-size')).toHaveTextContent('320 × 240');
  });

  it('三个动作按钮分别触发关闭/仅复制/添加', () => {
    const onClose = vi.fn();
    const onCommit = vi.fn().mockResolvedValue(undefined);
    render(<GifPreview width={320} height={240} src="data:image/gif;base64,AAAA" onClose={onClose} onCommit={onCommit} />);

    fireEvent.click(screen.getByTestId('gif-preview-close'));
    expect(onClose).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId('gif-preview-copy'));
    expect(onCommit).toHaveBeenLastCalledWith('copy');

    fireEvent.click(screen.getByTestId('gif-preview-attach'));
    expect(onCommit).toHaveBeenLastCalledWith('attach');
  });

  it('无数据时显示加载提示', () => {
    render(<GifPreview width={320} height={240} src={null} onClose={vi.fn()} onCommit={vi.fn()} />);
    expect(screen.queryByTestId('gif-preview-image')).toBeNull();
  });
});
