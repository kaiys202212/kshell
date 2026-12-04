import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it, vi } from 'vitest';
import { applyUiFontSize, clampUiFontSize, terminalTheme } from './appearance';

describe('clampUiFontSize', () => {
  it('缺省与越界钳到 10–20，默认 13', () => {
    expect(clampUiFontSize(Number.NaN)).toBe(13);
    expect(clampUiFontSize(0)).toBe(13);
    expect(clampUiFontSize(-2)).toBe(13);
    expect(clampUiFontSize(7)).toBe(10);
    expect(clampUiFontSize(16)).toBe(16);
    expect(clampUiFontSize(25)).toBe(20);
  });
});

describe('applyUiFontSize', () => {
  it('写入 CSS 变量、html rem 基准与 localStorage', () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem');
    applyUiFontSize(16);
    expect(document.documentElement.style.getPropertyValue('--app-font-size')).toBe('16px');
    expect(document.documentElement.style.fontSize).toBe(`${(16 * 16) / 13}px`);
    expect(setItem).toHaveBeenCalledWith('kshell-font-size', '16');
    setItem.mockRestore();
  });
});

// WCAG 相对亮度与对比度（仅用于 6 位 hex 断言）
function relLuminance(hex: string): number {
  const channel = (i: number) => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
}

function contrastOnWhite(hex: string): number {
  const l = relLuminance(hex);
  return 1.05 / (l + 0.05);
}

// 与 style.css 的浅色 token 做一次真实路径校验：盘按白底取色，
// 若将来 --card 改成非白，这里会失败并提醒重新评估对比度。
function lightToken(name: string): string | null {
  const css = readFileSync(resolve(process.cwd(), 'src/style.css'), 'utf8');
  const block = css.match(/\[data-theme="light"\]\s*\{([\s\S]*?)\}/)?.[1] ?? '';
  return block.match(new RegExp(`${name}:\\s*(#[0-9a-f]{6})`, 'i'))?.[1] ?? null;
}

const LIGHT_ANSI_KEYS = [
  'black',
  'red',
  'green',
  'yellow',
  'blue',
  'magenta',
  'cyan',
  'white',
  'brightBlack',
  'brightRed',
  'brightGreen',
  'brightYellow',
  'brightBlue',
  'brightMagenta',
  'brightCyan',
  'brightWhite',
] as const;

describe('terminalTheme', () => {
  // jsdom 的 getComputedStyle 对 CSS 变量返回空串，这里天然走回退常量路径。
  it('深色回退常量：保持只覆盖 bg/fg，不影响深色默认盘', () => {
    expect(terminalTheme('dark')).toEqual({ background: '#131b18', foreground: '#dce8e4' });
  });

  it('浅色回退常量：白底深字 + 完整 16 色 ANSI 盘', () => {
    const theme = terminalTheme('light') as Record<string, string>;
    expect(theme).toMatchObject({ background: '#ffffff', foreground: '#1c2a27' });
    for (const key of LIGHT_ANSI_KEYS) {
      expect(theme[key], `缺少 ANSI 颜色 ${key}`).toMatch(/^#[0-9a-f]{6}$/i);
    }
  });

  it('浅色所有前景色对白底达到 WCAG AA（正文 ≥ 4.5:1）', () => {
    const theme = terminalTheme('light') as Record<string, string>;
    for (const key of ['foreground', ...LIGHT_ANSI_KEYS]) {
      expect(contrastOnWhite(theme[key]), `${key} 对比度不足`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('真实 style.css token 下（--card 白底）浅色盘仍达到 AA', () => {
    const card = lightToken('--card');
    const fg = lightToken('--foreground');
    expect(card, 'style.css 缺少浅色 --card').toBeTruthy();
    expect(fg, 'style.css 缺少浅色 --foreground').toBeTruthy();

    const theme = terminalTheme('light', (name) => (name === '--card' ? card : name === '--foreground' ? fg : null)) as Record<string, string>;
    expect(theme).toMatchObject({ background: card, foreground: fg });
    for (const key of ['foreground', ...LIGHT_ANSI_KEYS]) {
      expect(contrastOnWhite(theme[key]), `${key} 在真实 token 背景下对比度不足`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('浅色光标与选区不再沿用深色默认白', () => {
    const theme = terminalTheme('light') as Record<string, string>;
    expect(theme.cursor?.toLowerCase()).not.toBe('#ffffff');
    expect(theme.selectionBackground).toMatch(/^rgba\(/);
    expect(theme.selectionBackground).not.toBe('rgba(255, 255, 255, 0.3)');
  });

  it('能读到 CSS 变量时 token 优先', () => {
    const resolve = (name: string) => (name === '--card' ? '#abc' : '#def');
    expect(terminalTheme('dark', resolve)).toEqual({ background: '#abc', foreground: '#def' });
    expect(terminalTheme('light', resolve)).toMatchObject({ background: '#abc', foreground: '#def' });
  });

  it('token 缺失其一（如 --foreground 读不到）时回退常量', () => {
    const resolve = (name: string) => (name === '--card' ? '#abc' : null);
    expect(terminalTheme('light', resolve)).toMatchObject({
      background: '#ffffff',
      foreground: '#1c2a27',
    });
  });
});
