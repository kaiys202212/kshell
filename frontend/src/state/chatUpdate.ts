// ACP 聊天时间线的纯归并逻辑：把 Go 侧推送的 ChatUpdate 流合并进时间线数组。
// 独立成纯函数便于测试；按 Seq 去重可同时容忍 History 回放与实时事件的重叠。
import type { ChatAttachmentMeta, ChatPlanEntry, ChatToolCall, ChatUpdate } from '../lib/api';

export interface TimelineItem {
  key: string;
  // 跨轮复用 MessageID 时新条目 key 会加轮次后缀保证唯一，mergeKey 保留原 MessageID
  // 供后续分片继续并入该条目（而不是命中旧轮同 MessageID 条目）
  mergeKey?: string;
  type: 'user' | 'assistant' | 'thought' | 'tool' | 'plan' | 'turn_done' | 'error';
  text?: string;
  tool?: ChatToolCall;
  plan?: ChatPlanEntry[];
  attachments?: ChatAttachmentMeta[];
  stopReason?: string;
  // viaHub 标记该 user 条目由 AgentHub 代发（ChatUpdate.ViaHub），卡片渲染代发标签
  viaHub?: boolean;
  seq: number;
}

// 全新的空时间线（与 store 的 chatItems[id] 默认值一致）
export function emptyChatItems(): TimelineItem[] {
  return [];
}

// applyChatUpdate 是纯函数：按 Seq 去重后归并一条更新，返回新数组（不改入参）。
export function applyChatUpdate(items: TimelineItem[], u: ChatUpdate): TimelineItem[] {
  // 只要已存在任一 Seq >= 当前，就视为重复/乱序，直接丢弃
  if (items.some((it) => it.seq >= u.Seq)) return items;

  if (u.Type === 'assistant' || u.Type === 'thought' || u.Type === 'user') {
    const baseKey = u.MessageID ?? `${u.Type}:${u.Seq}`;
    // 从尾部找最后一个同消息条目：跨轮分界后新建的条目 key 带后缀，但 mergeKey
    // 仍指向原 MessageID，后续分片必须并入最新条目而不是命中旧轮条目。
    let idx = -1;
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      if (it.type === u.Type && (it.key === baseKey || it.mergeKey === baseKey)) {
        idx = i;
        break;
      }
    }
    // turn_done/error 是轮次分界：命中条目之后若存在分界项，说明这是旧轮的旧
    // 消息（agent 跨轮复用 messageId），再合并会把新文本「长进历史」——auto-scroll
    // 钉在底部时表现为界面停止输出。此时新建尾条目。同轮 text-tool-text 交错
    // 中间只有 tool/plan 项，仍正常合并。
    const separated =
      idx >= 0 &&
      items.slice(idx + 1).some((it) => it.type === 'turn_done' || it.type === 'error');
    if (idx >= 0 && !separated) {
      const next = items.slice();
      const cur = next[idx];
      const merged: TimelineItem = { ...cur, text: (cur.text ?? '') + (u.Text ?? ''), seq: u.Seq };
      // image/resource_link 块作为独立分片推送：归并时追加而非丢弃；
      // 无新附件时保留原数组引用，避免无关分片引发下游重渲染
      if (u.Attachments && u.Attachments.length > 0) {
        merged.attachments = [...(cur.attachments ?? []), ...u.Attachments];
      }
      next[idx] = merged;
      return next;
    }
    // 跨轮复用 MessageID：key 加后缀避免 React key 冲突与组件状态（展开态）串用
    const keyTaken = items.some((it) => it.key === baseKey);
    const key = keyTaken ? `${baseKey}#${u.Seq}` : baseKey;
    return [
      ...items,
      {
        key,
        mergeKey: keyTaken ? baseKey : undefined,
        type: u.Type as TimelineItem['type'],
        text: u.Text ?? '',
        attachments: u.Attachments,
        viaHub: u.Type === 'user' ? u.ViaHub : undefined,
        seq: u.Seq,
      },
    ];
  }

  if (u.Type === 'tool' && u.Tool) {
    const key = u.ToolCallID ?? u.Tool.ToolCallID;
    const idx = items.findIndex((it) => it.key === key && it.type === 'tool');
    if (idx >= 0) {
      const next = items.slice();
      next[idx] = { ...next[idx], tool: u.Tool, seq: u.Seq };
      return next;
    }
    return [...items, { key, type: 'tool', tool: u.Tool, seq: u.Seq }];
  }

  if (u.Type === 'plan') {
    return [...items, { key: `plan:${u.Seq}`, type: 'plan', plan: u.Plan ?? [], seq: u.Seq }];
  }

  // turn_done / error：作为分界事件追加（不参与文本合并）
  return [...items, {
    key: `${u.Type}:${u.Seq}`,
    type: u.Type as TimelineItem['type'],
    text: u.Text,
    stopReason: u.StopReason,
    seq: u.Seq,
  }];
}
