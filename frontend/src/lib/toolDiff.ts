// ACP toolCall.content 里的 diff 块解析与行级差异计算。
// 前端只做展示：oldText/newText 由 agent 随工具调用结果给出，不依赖 git。

export interface ToolDiff {
  path: string;
  oldText: string;
  newText: string;
}

export interface DiffLine {
  kind: 'ctx' | 'add' | 'del';
  text: string;
}

// 大文本保护：裁剪公共前后缀后，中间段仍超过阈值时退化为「全删 + 全增」，
// 避免 O(n*m) LCS 表在长文件上卡住渲染。
const MAX_DIFF_LINES = 2000;
const MAX_DIFF_CELLS = 4_000_000;

function splitLines(text: string): string[] {
  if (!text) return [];
  // 统一 CRLF 并去掉末尾换行：避免把文件尾换行当成多余的空行参与 diff
  const norm = text.replace(/\r\n/g, '\n').replace(/\n$/, '');
  if (!norm) return [];
  return norm.split('\n');
}

export function toolDiffs(content: unknown[] | undefined): ToolDiff[] {
  if (!Array.isArray(content)) return [];
  const out: ToolDiff[] = [];
  for (const raw of content) {
    if (!raw || typeof raw !== 'object') continue;
    const item = raw as { type?: string; path?: unknown; oldText?: unknown; newText?: unknown };
    if (item.type !== 'diff') continue;
    const path = typeof item.path === 'string' ? item.path : '';
    const oldText = typeof item.oldText === 'string' ? item.oldText : '';
    const newText = typeof item.newText === 'string' ? item.newText : '';
    // 无路径且无内容的 diff 块没有可展示信息
    if (!path && !oldText && !newText) continue;
    out.push({ path, oldText, newText });
  }
  return out;
}

function diffMiddle(a: string[], b: string[]): DiffLine[] {
  if (a.length === 0) return b.map((text) => ({ kind: 'add' as const, text }));
  if (b.length === 0) return a.map((text) => ({ kind: 'del' as const, text }));
  if (a.length > MAX_DIFF_LINES || b.length > MAX_DIFF_LINES || a.length * b.length > MAX_DIFF_CELLS) {
    return [
      ...a.map((text) => ({ kind: 'del' as const, text })),
      ...b.map((text) => ({ kind: 'add' as const, text })),
    ];
  }

  const n = a.length;
  const m = b.length;
  const width = m + 1;
  // dp[i][j] = a[i..] 与 b[j..] 的 LCS 长度，从右下往左上填表
  const dp = new Uint32Array((n + 1) * width);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      dp[i * width + j] =
        a[i] === b[j]
          ? dp[(i + 1) * width + (j + 1)] + 1
          : Math.max(dp[(i + 1) * width + j], dp[i * width + (j + 1)]);
    }
  }

  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (a[i] === b[j]) {
      out.push({ kind: 'ctx', text: a[i] });
      i++;
      j++;
    } else if (dp[(i + 1) * width + j] >= dp[i * width + (j + 1)]) {
      out.push({ kind: 'del', text: a[i] });
      i++;
    } else {
      out.push({ kind: 'add', text: b[j] });
      j++;
    }
  }
  while (i < n) out.push({ kind: 'del', text: a[i++] });
  while (j < m) out.push({ kind: 'add', text: b[j++] });
  return out;
}

export function diffLines(oldText: string, newText: string): DiffLine[] {
  const a = splitLines(oldText);
  const b = splitLines(newText);
  if (a.length === 0) return b.map((text) => ({ kind: 'add' as const, text }));
  if (b.length === 0) return a.map((text) => ({ kind: 'del' as const, text }));

  // 先裁剪公共前后缀：大文件只改几行时，仅中间变化段参与 LCS
  let prefix = 0;
  const maxPrefix = Math.min(a.length, b.length);
  while (prefix < maxPrefix && a[prefix] === b[prefix]) prefix++;
  let suffix = 0;
  const maxSuffix = Math.min(a.length - prefix, b.length - prefix);
  while (suffix < maxSuffix && a[a.length - 1 - suffix] === b[b.length - 1 - suffix]) suffix++;

  const head: DiffLine[] = a.slice(0, prefix).map((text) => ({ kind: 'ctx', text }));
  const tail: DiffLine[] = a.slice(a.length - suffix).map((text) => ({ kind: 'ctx', text }));
  const mid = diffMiddle(a.slice(prefix, a.length - suffix), b.slice(prefix, b.length - suffix));
  return [...head, ...mid, ...tail];
}

export function diffStats(lines: DiffLine[]): { added: number; removed: number } {
  let added = 0;
  let removed = 0;
  for (const l of lines) {
    if (l.kind === 'add') added++;
    else if (l.kind === 'del') removed++;
  }
  return { added, removed };
}
