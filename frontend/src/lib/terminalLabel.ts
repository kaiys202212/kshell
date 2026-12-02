// 终端页签标签统一口径：手动重命名 > 后端自动标题（首条任务/命令）> 调用方占位。
// 自动标题由 Go 侧 feedPrompt 写入 Info.Title；手动名保存在 store.terminalTitles（仅内存）。
import { displayTitle } from './title';

export function terminalLabel(
  term: { Title: string },
  override: string | undefined,
  fallback: string,
): string {
  const manual = (override ?? '').trim();
  if (manual) return manual;
  return displayTitle(term.Title) || fallback;
}
