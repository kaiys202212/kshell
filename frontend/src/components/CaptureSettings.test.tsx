import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';
import { tt } from '../test/i18n';
import type { CaptureSettingsView } from '../lib/api';

function deferred<T = void>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => { resolve = r; });
  return { promise, resolve };
}

const api = vi.hoisted(() => ({
  getCaptureSettings: vi.fn(),
  setCaptureSettings: vi.fn(),
  captureScreenshot: vi.fn(),
  openCapturesDir: vi.fn(),
  pickDirectory: vi.fn(),
  onCaptureStatus: vi.fn((_cb: (v: CaptureSettingsView) => void) => () => {}),
  onCaptureError: vi.fn(() => () => {}),
}));
vi.mock('../lib/api', () => api);

import CaptureSettings from './CaptureSettings';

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
    EffectiveOutputDir: 'C:/captures',
    GIF: { FPS: 8, MaxSeconds: 15, MaxWidth: 1280, Colors: 256, Loop: true },
    HotkeyStatus: [
      { Action: 'screenshot', Combo: 'Alt+A', Registered: true },
      { Action: 'gif', Combo: 'Alt+V', Registered: false, ErrorKey: 'err.capture.hotkey_in_use' },
      { Action: 'toggle_window', Combo: 'Alt+Shift+K', Registered: true },
    ],
    State: 'idle',
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  api.onCaptureStatus.mockReturnValue(() => {});
  api.onCaptureError.mockReturnValue(() => {});
  api.setCaptureSettings.mockResolvedValue(undefined);
  api.getCaptureSettings.mockResolvedValue(view());
});

afterEach(cleanup);

describe('CaptureSettings', () => {
  it('不支持平台整块不渲染', async () => {
    api.getCaptureSettings.mockResolvedValue(view({ Supported: false }));
    const { container } = render(<CaptureSettings />);
    await waitFor(() => expect(api.getCaptureSettings).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it('渲染热键状态：被占用显示提示', async () => {
    render(<CaptureSettings />);
    expect(await screen.findByText(tt('ui.settings.capture.title'))).toBeInTheDocument();
    expect(screen.getByText(tt('ui.settings.capture.hotkey_in_use'))).toBeInTheDocument();
  });

  it('录制细节默认折叠，点击后展开并持久化展开状态', async () => {
    render(<CaptureSettings />);
    const toggle = await screen.findByRole('button', {
      name: tt('ui.settings.capture.recording_details'),
    });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByDisplayValue('8')).toBeNull();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByDisplayValue('8')).toBeInTheDocument();
    expect(localStorage.getItem('kshell-capture-details-open')).toBe('1');

    cleanup();
    render(<CaptureSettings />);
    // 再次进入设置页沿用上次的展开状态
    expect(
      await screen.findByRole('button', { name: tt('ui.settings.capture.recording_details') }),
    ).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByDisplayValue('8')).toBeInTheDocument();
  });

  it('收起录制细节后保存仍提交草稿中的 GIF 参数', async () => {
    render(<CaptureSettings />);
    const toggle = await screen.findByRole('button', {
      name: tt('ui.settings.capture.recording_details'),
    });
    fireEvent.click(toggle);
    const fps = await screen.findByDisplayValue('8');
    fireEvent.change(fps, { target: { value: '10' } });
    fireEvent.click(toggle); // 收起不丢草稿
    expect(screen.queryByDisplayValue('10')).toBeNull();

    fireEvent.click(screen.getByText(tt('ui.settings.capture.save')));
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(1));
    expect(api.setCaptureSettings.mock.calls[0][0].GIF.FPS).toBe(10);
  });

  it('保存时提交完整表单（含 GIF 参数）', async () => {
    render(<CaptureSettings />);
    fireEvent.click(
      await screen.findByRole('button', { name: tt('ui.settings.capture.recording_details') }),
    );
    const fps = await screen.findByDisplayValue('8');
    fireEvent.change(fps, { target: { value: '10' } });
    fireEvent.click(screen.getByText(tt('ui.settings.capture.save')));
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(1));
    const input = api.setCaptureSettings.mock.calls[0][0];
    expect(input.GIF.FPS).toBe(10);
    expect(input.ScreenshotHotkey).toBe('Alt+A');
  });

  it('录入热键后立即提交，无需点保存', async () => {
    render(<CaptureSettings />);
    const input = await screen.findByTestId('capture-hotkey-shot');
    fireEvent.keyDown(input, { key: 'b', ctrlKey: true, altKey: true });
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(1));
    const sent = api.setCaptureSettings.mock.calls[0][0];
    expect(sent.ScreenshotHotkey).toBe('Ctrl+Alt+B');
    // 其余字段随整表提交，不因热键单独保存而丢失。
    expect(sent.GIFHotkey).toBe('Alt+V');
    expect(sent.GIF.FPS).toBe(8);
  });

  it('热键即时提交失败展示后端错误', async () => {
    api.setCaptureSettings.mockRejectedValue(new Error('err.capture.hotkey_invalid'));
    render(<CaptureSettings />);
    const input = await screen.findByTestId('capture-hotkey-shot');
    fireEvent.keyDown(input, { key: 'b', ctrlKey: true, altKey: true });
    expect(await screen.findByText(tt('err.capture.hotkey_invalid'))).toBeInTheDocument();
    // 后端拒绝后输入框回滚到上次有效值，避免展示一个未生效的组合。
    expect(input).toHaveValue('Alt+A');
  });

  it('清除热键后立即按恢复默认提交', async () => {
    render(<CaptureSettings />);
    // 点击截图热键旁的「清除」即提交，无需再点保存。
    const clears = await screen.findAllByText(tt('ui.settings.capture.hotkey_clear'));
    fireEvent.click(clears[0]);
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(1));
    expect(api.setCaptureSettings.mock.calls[0][0].ScreenshotHotkey).toBe('Alt+A');
  });

  it('连续修改热键时只认最新一次提交的响应', async () => {
    const p1 = deferred();
    const p2 = deferred();
    api.setCaptureSettings.mockReturnValueOnce(p1.promise).mockReturnValueOnce(p2.promise);
    api.getCaptureSettings
      .mockResolvedValueOnce(view()) // 首次载入
      .mockResolvedValueOnce(view({ ScreenshotHotkey: 'Ctrl+Alt+B', GIFHotkey: 'Alt+Q' }));
    render(<CaptureSettings />);
    const shot = await screen.findByTestId('capture-hotkey-shot');
    const gif = screen.getByTestId('capture-hotkey-gif');
    fireEvent.keyDown(shot, { key: 'b', ctrlKey: true, altKey: true });
    fireEvent.keyDown(gif, { key: 'q', altKey: true });
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(2));

    // 后一次先返回：回写其回读结果。
    p2.resolve();
    await waitFor(() => expect(screen.getByTestId('capture-hotkey-gif')).toHaveValue('Alt+Q'));
    // 前一次迟到：不得覆盖，也不得再发起回读。
    p1.resolve();
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getByTestId('capture-hotkey-gif')).toHaveValue('Alt+Q');
    expect(api.getCaptureSettings).toHaveBeenCalledTimes(2);
  });

  it('回读失败（不支持）时不隐藏设置分区、不丢用户输入', async () => {
    api.getCaptureSettings
      .mockResolvedValueOnce(view()) // 首次载入
      .mockResolvedValueOnce({ ...view(), Supported: false }); // 回读失败哨兵
    render(<CaptureSettings />);
    const input = await screen.findByTestId('capture-hotkey-shot');
    fireEvent.keyDown(input, { key: 'b', ctrlKey: true, altKey: true });
    await waitFor(() => expect(api.getCaptureSettings).toHaveBeenCalledTimes(2));
    expect(screen.getByText(tt('ui.settings.capture.title'))).toBeInTheDocument();
    expect(screen.getByTestId('capture-hotkey-shot')).toHaveValue('Ctrl+Alt+B');
  });

  it('回读不覆盖状态事件带来的新热键徽标', async () => {
    let pushStatus: ((v: CaptureSettingsView) => void) | undefined;
    api.onCaptureStatus.mockImplementation((cb: (v: CaptureSettingsView) => void) => {
      pushStatus = cb;
      return () => {};
    });
    const p = deferred();
    api.setCaptureSettings.mockReturnValueOnce(p.promise);
    // 回读可能早于热键线程；这里刻意返回「注册前」的旧状态（gif 被占用）。
    api.getCaptureSettings
      .mockResolvedValueOnce(view())
      .mockResolvedValueOnce(view({ ScreenshotHotkey: 'Ctrl+Alt+B' }));
    render(<CaptureSettings />);
    const input = await screen.findByTestId('capture-hotkey-shot');
    fireEvent.keyDown(input, { key: 'b', ctrlKey: true, altKey: true });
    await waitFor(() => expect(api.setCaptureSettings).toHaveBeenCalledTimes(1));

    // 重注册完成后事件先到：三项均注册成功。
    act(() => pushStatus?.(view({
      ScreenshotHotkey: 'Ctrl+Alt+B',
      HotkeyStatus: [
        { Action: 'screenshot', Combo: 'Ctrl+Alt+B', Registered: true },
        { Action: 'gif', Combo: 'Alt+V', Registered: true },
        { Action: 'toggle_window', Combo: 'Alt+Shift+K', Registered: true },
      ],
    })));
    p.resolve();
    await waitFor(() => expect(input).toHaveValue('Ctrl+Alt+B'));
    // 迟到的回读不得把刚到达的「已注册」徽标刷回旧值。
    expect(screen.queryByText(tt('ui.settings.capture.hotkey_in_use'))).toBeNull();
  });

  it('立即截图测试调用绑定并展示尺寸', async () => {
    api.captureScreenshot.mockResolvedValue({ Width: 800, Height: 600, Bytes: 2048 });
    render(<CaptureSettings />);
    fireEvent.click(await screen.findByText(tt('ui.settings.capture.test_screenshot')));
    await waitFor(() => expect(api.captureScreenshot).toHaveBeenCalledTimes(1));
    expect(await screen.findByText(/800×600/)).toBeInTheDocument();
  });
});