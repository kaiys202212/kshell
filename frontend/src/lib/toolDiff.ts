// ACP toolCall.content 里的 diff 块解析与行级差异计算。
// 前端只做展示：oldText/newText 由 agent 随工具调用结果给出，不依赖 git。
import type { ChatToolCall } from './api';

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

// 编辑类工具识别：部分 agent 只在 RawInput 给 old/new 字符串而不产出 diff 块，
// 需要据此回退构造差异视图；同时避免 shell 等工具误判。
const EDIT_NAME_RE = /edit|write|apply_patch|str_replace/i;
const OLD_NEW_KEYS: Array<[string, string]> = [
  ['old_string', 'new_string'],
  ['old_text', 'new_text'],
  ['oldText', 'newText'],
  ['old_str', 'new_str'],
  ['before', 'after'],
];
const PATH_KEYS = ['file_path', 'filePath', 'path', 'target_file', 'file'];

function isEditTool(tool: ChatToolCall): boolean {
  const kind = (tool.Kind ?? '').toLowerCase();
  if (kind === 'edit' || kind === 'write') return true;
  return EDIT_NAME_RE.test(tool.Name ?? '');
}

function parseRawInput(raw: unknown): Record<string, unknown> | null {
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) return raw as Record<string, unknown>;
  if (typeof raw === 'string') {
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as Record<string, unknown>;
      }
    } catch {
      // 非 JSON 字符串（如补丁文本）无法结构化解析，忽略
    }
  }
  return null;
}

function pickPath(obj: Record<string, unknown>): string {
  for (const k of PATH_KEYS) {
    const v = obj[k];
    if (typeof v === 'string' && v) return v;
  }
  return '';
}

function rawInputDiffs(tool: ChatToolCall): ToolDiff[] {
  if (!isEditTool(tool)) return [];
  const obj = parseRawInput(tool.RawInput);
  if (!obj) return [];
  const path = pickPath(obj);
  for (const [oldKey, newKey] of OLD_NEW_KEYS) {
    const oldRaw = obj[oldKey];
    const newRaw = obj[newKey];
    if (typeof oldRaw !== 'string' && typeof newRaw !== 'string') continue;
    const oldText = typeof oldRaw === 'string' ? oldRaw : '';
    const newText = typeof newRaw === 'string' ? newRaw : '';
    if (!oldText && !newText && !path) continue;
    if (oldText === newText) continue;
    return [{ path, oldText, newText }];
  }
  // 整文件写入：content 视为全新增
  if (typeof obj.content === 'string' && obj.content) {
    return [{ path, oldText: '', newText: obj.content }];
  }
  return [];
}

// 优先使用 content 里的 diff 块；编辑类工具缺失时从 RawInput 推导。
export function resolveToolDiffs(tool: ChatToolCall): ToolDiff[] {
  const fromContent = toolDiffs(tool.Content);
  if (fromContent.length > 0) return fromContent;
  return rawInputDiffs(tool);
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
