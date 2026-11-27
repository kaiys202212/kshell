import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';
import { tt } from '../test/i18n';
import type { CaptureSettingsView } from '../lib/api';

const api = vi.hoisted(() => ({
  captureScreenshot: vi.fn(),
  captureScreenshotRegion: vi.fn(),
  cancelCaptureSelection: vi.fn(),
  captureGifRegion: vi.fn(),
  cancelGifRegion: vi.fn(),
  stopGifRecording: vi.fn(),
  getCaptureSettings: vi.fn(),
  onCaptureStatus: vi.fn(() => () => {}),
}));
vi.mock('../lib/api', () => api);

import CaptureButtons from './CaptureButtons';

function view(over: Partial<CaptureSettingsView> = {}): CaptureSettingsView {
  return {
    Supported: true,
    Enabled: true,
    ScreenshotHotkey: 'Alt+A',
    GIFHotkey: 'Alt+V',
    ToggleWindowHotkey: 'Alt+Shift+K',
    IncludeCursor: true,
    HideWindow: true,
    SaveScreenshots: true,
    OutputDir: '',
    EffectiveOutputDir: 'C:/x',
    GIF: { FPS: 8, MaxSeconds: 15, MaxWidth: 1280, Colors: 256, Loop: true },
    HotkeyStatus: [],
    State: 'idle',
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  api.onCaptureStatus.mockReturnValue(() => {});
  api.captureScreenshot.mockResolvedValue({});
  api.captureScreenshotRegion.mockResolvedValue(undefined);
  api.cancelCaptureSelection.mockResolvedValue(undefined);
  api.captureGifRegion.mockResolvedValue(undefined);
  api.stopGifRecording.mockResolvedValue(undefined);
  api.cancelGifRegion.mockResolvedValue(undefined);
});

afterEach(cleanup);

describe('CaptureButtons', () => {
  it('未支持平台不渲染任何入口', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ Supported: false }));
    const { container } = render(<CaptureButtons />);
    await waitFor(() => expect(api.getCaptureSettings).toHaveBeenCalled());
    expect(container.querySelector('[data-testid="hub-capture-shot"]')).toBeNull();
  });

  it('点击截图调用区域截图入口', async () => {
    api.getCaptureSettings.mockResolvedValue(view());
    render(<CaptureButtons />);
    const btn = await screen.findByTestId('hub-capture-shot');
    fireEvent.click(btn);
    await waitFor(() => expect(api.captureScreenshotRegion).toHaveBeenCalledTimes(1));
    expect(api.captureScreenshot).not.toHaveBeenCalled();
  });

  it('框选中再次点击截图：取消当前框选而非启动新框选', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ State: 'selecting' }));
    render(<CaptureButtons />);
    const btn = await screen.findByTestId('hub-capture-shot');
    fireEvent.click(btn);
    await waitFor(() => expect(api.cancelCaptureSelection).toHaveBeenCalledTimes(1));
    expect(api.captureScreenshotRegion).not.toHaveBeenCalled();
  });

  it('空闲时点击录制发起框选', async () => {
    api.getCaptureSettings.mockResolvedValue(view());
    render(<CaptureButtons />);
    fireEvent.click(await screen.findByTestId('hub-capture-gif'));
    await waitFor(() => expect(api.captureGifRegion).toHaveBeenCalledTimes(1));
  });

  it('录制中显示停止并调用停止绑定', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ State: 'recording' }));
    render(<CaptureButtons />);
    const btn = await screen.findByTestId('hub-capture-gif');
    expect(btn).toHaveTextContent(tt('ui.hub.capture_stop'));
    fireEvent.click(btn);
    await waitFor(() => expect(api.stopGifRecording).toHaveBeenCalledTimes(1));
  });

  it('录制中禁用截图入口', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ State: 'recording' }));
    render(<CaptureButtons />);
    expect(await screen.findByTestId('hub-capture-shot')).toBeDisabled();
  });

  it('抓取开关关闭时不渲染入口', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ Enabled: false }));
    const { container } = render(<CaptureButtons />);
    await waitFor(() => expect(api.getCaptureSettings).toHaveBeenCalled());
    expect(container.querySelector('[data-testid="hub-capture-shot"]')).toBeNull();
    expect(container.querySelector('[data-testid="hub-capture-gif"]')).toBeNull();
  });

  it('收尾中禁用录制入口', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ State: 'finalizing' }));
    render(<CaptureButtons />);
    expect(await screen.findByTestId('hub-capture-gif')).toBeDisabled();
  });
});