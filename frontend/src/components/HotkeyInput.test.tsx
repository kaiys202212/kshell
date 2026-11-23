import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import '../test/i18n';
import { tt } from '../test/i18n';
import HotkeyInput, { normalizeKeyEvent } from './HotkeyInput';

afterEach(cleanup);

describe('normalizeKeyEvent', () => {
  it('按固定顺序输出修饰键', () => {
    expect(
      normalizeKeyEvent({ ctrlKey: true, altKey: true, shiftKey: true, metaKey: true, key: 'a' }),
    ).toBe('Ctrl+Alt+Shift+Win+A');
  });

  it('支持功能键且大小写归一', () => {
    expect(normalizeKeyEvent({ ctrlKey: false, altKey: true, shiftKey: false, metaKey: false, key: 'F12' })).toBe(
      'Alt+F12',
    );
  });

  it('纯修饰键/特殊键返回空串', () => {
    expect(normalizeKeyEvent({ ctrlKey: true, altKey: false, shiftKey: false, metaKey: false, key: 'Control' })).toBe('');
    expect(normalizeKeyEvent({ ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, key: 'ArrowLeft' })).toBe('');
  });
});

describe('HotkeyInput', () => {
  it('聚焦后按键写入组合并回调', () => {
    const onChange = vi.fn();
    render(<HotkeyInput value="Alt+A" ariaLabel="shot" onChange={onChange} testId="hk" />);
    const input = screen.getByTestId('hk');
    fireEvent.focus(input);
    fireEvent.keyDown(input, { key: 'a', ctrlKey: true, altKey: true });
    expect(onChange).toHaveBeenCalledWith('Ctrl+Alt+A');
  });

  it('修饰键单独按下不触发回调', () => {
    const onChange = vi.fn();
    render(<HotkeyInput value="Alt+A" ariaLabel="shot" onChange={onChange} testId="hk" />);
    const input = screen.getByTestId('hk');
    fireEvent.focus(input);
    fireEvent.keyDown(input, { key: 'Shift', shiftKey: true });
    expect(onChange).not.toHaveBeenCalled();
  });

  it('清除按钮回传空串', () => {
    const onChange = vi.fn();
    render(<HotkeyInput value="Alt+A" ariaLabel="shot" onChange={onChange} testId="hk" />);
    fireEvent.click(screen.getByText(tt('ui.settings.capture.hotkey_clear')));
    expect(onChange).toHaveBeenCalledWith('');
  });
});