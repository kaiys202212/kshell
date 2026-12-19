// 时间线折叠行的行内摘要：思考正文、工具调用的相关数据（命令/路径/输出首行）。
// 只做单行压缩，超长省略交给 CSS truncate。
import type { ChatToolCall } from './api';

const SUMMARY_KEYS = [
  'command',
  'cmd',
  'file_path',
  'filePath',
  'path',
  'target_file',
  'pattern',
  'query',
  'url',
  'description',
  'prompt',
  'title',
];

function squash(s: string): string {
  return s.replace(/\s+/g, ' ').trim();
}

export function thoughtSummary(text: string | undefined): string {
  return squash(text ?? '');
}

export function toolSummary(tool: ChatToolCall): string {
  const raw = tool.RawInput;
  if (typeof raw === 'string') {
    const s = squash(raw);
    if (s) return s;
  } else if (raw && typeof raw === 'object') {
    const obj = raw as Record<string, unknown>;
    for (const k of SUMMARY_KEYS) {
      const v = obj[k];
      if (typeof v === 'string' && squash(v)) return squash(v);
    }
    for (const v of Object.values(obj)) {
      if (typeof v === 'string' && squash(v)) return squash(v);
    }
  }
  // 无 RawInput 可用信息时退回文本 content 的首个非空行
  for (const block of tool.Content ?? []) {
    const item = block as { type?: string; content?: { type?: string; text?: string } };
    if (item?.type === 'content' && item.content?.type === 'text' && item.content.text) {
      const line = item.content.text.split('\n').map((l) => l.trim()).find(Boolean);
      if (line) return line;
    }
  }
  return '';
}
