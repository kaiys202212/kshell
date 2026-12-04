// 颜色模式相关的前端工具：类型与 xterm 主题映射。
import type { ITheme } from '@xterm/xterm';

export type AppearanceMode = 'system' | 'light' | 'dark';
export type ResolvedTheme = 'light' | 'dark';

export interface AppearanceInfo {
  mode: AppearanceMode;
  resolved: ResolvedTheme;
  fontSize: number;
  showWhitespace?: boolean;
}

export const DEFAULT_UI_FONT_SIZE = 13;
export const MIN_UI_FONT_SIZE = 10;
export const MAX_UI_FONT_SIZE = 20;

export function clampUiFontSize(n: number): number {
  if (!Number.isFinite(n) || n <= 0) return DEFAULT_UI_FONT_SIZE;
  const rounded = Math.round(n);
  if (rounded < MIN_UI_FONT_SIZE) return MIN_UI_FONT_SIZE;
  if (rounded > MAX_UI_FONT_SIZE) return MAX_UI_FONT_SIZE;
  return rounded;
}

// applyUiFontSize 写 CSS 变量与 html rem 基准，并记住本地值避免启动闪默认字号。
export function applyUiFontSize(px: number): void {
  const n = clampUiFontSize(px);
  const root = document.documentElement;
  root.style.setProperty('--app-font-size', `${n}px`);
  root.style.fontSize = `${(16 * n) / DEFAULT_UI_FONT_SIZE}px`;
  try {
    localStorage.setItem('kshell-font-size', String(n));
  } catch {
    /* 忽略持久化失败 */
  }
}

// 读取根元素上的 CSS 变量；非浏览器环境或读不到时返回 null。
function cssVar(name: string): string | null {
  try {
    return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || null;
  } catch {
    return null;
  }
}

// 浅色终端 ANSI 盘：xterm 默认盘按深底设计，white/bright 在白底只有 1.2~1.6:1。
// 这里按 WCAG AA 重新取色（对白底全部 ≥4.5:1）；bright 组故意更深——
// 浅底下 "bright" 反而更淡，且 drawBoldTextInBrightColors 会把加粗文字映射到 bright。
// white/brightWhite 调深以修复 37/97 前景；代价是极少数拿 47/107 当背景色的界面会变深，
// 主流 TUI 的高亮行走反色 7m（交换 fg/bg），不受影响。
const LIGHT_ANSI_COLORS: ITheme = {
  black: '#1f2937',
  red: '#b42318',
  green: '#1a7f37',
  yellow: '#8a5a00',
  blue: '#0b5cad',
  magenta: '#8b2f8f',
  cyan: '#0e7490',
  white: '#3f4a47',
  brightBlack: '#52605c',
  brightRed: '#a11d15',
  brightGreen: '#15702f',
  brightYellow: '#7a5200',
  brightBlue: '#0a4f95',
  brightMagenta: '#7a267e',
  brightCyan: '#0b6377',
  brightWhite: '#2f3a37',
};

// 光标/选区/滚动条：xterm 默认值是白色或白色半透明，白底上不可见，浅色必须显式覆盖。
const LIGHT_TERMINAL_EXTRA: ITheme = {
  cursor: '#0f766e',
  cursorAccent: '#ffffff',
  selectionBackground: 'rgba(13, 148, 136, 0.28)',
  selectionInactiveBackground: 'rgba(13, 148, 136, 0.14)',
  scrollbarSliderBackground: 'rgba(28, 42, 39, 0.22)',
  scrollbarSliderHoverBackground: 'rgba(28, 42, 39, 0.35)',
  scrollbarSliderActiveBackground: 'rgba(28, 42, 39, 0.45)',
};

// 浅色最低对比度：兜底 256/truecolor 输出；深色保持 xterm 默认 1。
export function terminalMinimumContrast(theme: ResolvedTheme): number {
  return theme === 'light' ? 4.5 : 1;
}

// terminalTheme 按解析后的明暗返回 xterm 配色：优先读 style.css token（改 token 自动同步），读不到用回退常量。
// 浅色返回完整主题（ANSI 16 色 + 光标/选区），深色只覆盖 bg/fg、沿用 xterm 默认深色盘。
export function terminalTheme(
  theme: ResolvedTheme,
  resolve: (name: string) => string | null = cssVar,
): ITheme {
  const tokenBg = resolve('--card');
  const tokenFg = resolve('--foreground');

  if (tokenBg && tokenFg) {
    if (theme === 'light') {
      return {
        background: tokenBg,
        foreground: tokenFg,
        ...LIGHT_ANSI_COLORS,
        ...LIGHT_TERMINAL_EXTRA,
      };
    }
    return { background: tokenBg, foreground: tokenFg };
  }

  if (theme === 'light') {
    return {
      background: '#ffffff',
      foreground: '#1c2a27',
      ...LIGHT_ANSI_COLORS,
      ...LIGHT_TERMINAL_EXTRA,
    };
  }
  return { background: '#131b18', foreground: '#dce8e4' };
}
