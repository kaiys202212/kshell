// 中心「终端」页签内容：shell/ssh 多页签 + +。常挂载 TerminalView。
// 标签优先手动重命名，其次后端自动标题（首条命令），shell 在首条命令前按序号区分。
import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { cn } from '../lib/cn';
import { displayTitle } from '../lib/title';
import { TAB_ACTIVE, TAB_BASE, TAB_UNDERLINE } from '../lib/ui';
import type { TerminalInfo } from '../lib/api';
import TerminalView from './TerminalView';
import { EmptyState } from './ui/empty-state';

const subTabBase = `group ${TAB_BASE} h-7 max-w-44 text-xs`;
const subTabActive = TAB_ACTIVE;

/** 本地 shell 首条命令前按出现顺序编号；有自动标题/手动名后用它。SSH 用标题（连接名或首条命令）。 */
export function toolTermLabel(
  terms: TerminalInfo[],
  target: TerminalInfo,
  t: TFunction,
  override?: string,
): string {
  const manual = (override ?? '').trim();
  if (manual) return manual;
  const auto = displayTitle(target.Title);
  if (target.Kind === 'ssh') return auto || t('ui.terminal.ssh_label');
  // shell 启动时 Title 是「终端」占位，未提交过命令就继续用序号，避免多个同名页签
  if (target.Prompted && auto) return auto;
  const shells = terms.filter((x) => x.Kind === 'shell');
  const idx = shells.findIndex((x) => x.ID === target.ID);
  return idx <= 0 ? t('ui.terminal.label') : t('ui.terminal.label_n', { n: idx + 1 });
}

export default function PreviewToolPane({
  terms,
  active,
  subTab,
  onSubTab,
  onCloseTerminal,
  onNewShell,
  titles,
  onRename,
}: {
  terms: TerminalInfo[];
  active: boolean;
  subTab: string;
  onSubTab: (id: string) => void;
  onCloseTerminal: (id: string) => void;
  onNewShell: () => void;
  /** 手动重命名的标签（终端 ID → 名称） */
  titles?: Record<string, string>;
  /** 双击页签提交重命名；空串表示恢复自动标题 */
  onRename?: (id: string, label: string) => void;
}) {
  const { t } = useTranslation();
  const [editingId, setEditingId] = useState<string | null>(null);
  const [draft, setDraft] = useState('');
  // Escape 取消后浏览器仍可能补一个 blur：用一次性的跳过标记避免把草稿提交掉
  const skipBlurRef = useRef(false);

  const startRename = (id: string, label: string) => {
    skipBlurRef.current = false;
    setDraft(label);
    setEditingId(id);
  };
  const commitRename = (id: string) => {
    onRename?.(id, draft);
    setEditingId(null);
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div
        className="flex shrink-0 items-stretch overflow-x-auto border-b border-border bg-muted/30"
        role="tablist"
        aria-label={t('ui.terminal.tabs_aria')}
      >
        {/* 二级页签默认靠右：ml-auto 在有空余时贴右；页签多到溢出时自动回落到左侧可滚动 */}
        <div className="ml-auto flex shrink-0 items-stretch">
          {terms.map((term) => {
            const label = toolTermLabel(terms, term, t, titles?.[term.ID]);
            const selected = subTab === term.ID;
            const editing = editingId === term.ID;
            return (
              <div
                key={term.ID}
                className={cn(subTabBase, selected && subTabActive)}
                draggable={!editing}
                onClick={() => onSubTab(term.ID)}
                onAuxClick={(e) => {
                  if (e.button === 1) {
                    e.preventDefault();
                    onCloseTerminal(term.ID);
                  }
                }}
              >
                {term.Status === 'exited' && (
                  <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-muted-foreground" />
                )}
                {editing ? (
                  <input
                    autoFocus
                    value={draft}
                    aria-label={t('ui.terminal.rename_aria', { label })}
                    className="w-32 min-w-0 rounded-sm bg-background px-1 text-xs text-foreground outline-none ring-1 ring-primary/50"
                    onChange={(e) => setDraft(e.target.value)}
                    onClick={(e) => e.stopPropagation()}
                    onDoubleClick={(e) => e.stopPropagation()}
                    onPointerDown={(e) => e.stopPropagation()}
                    onBlur={() => {
                      if (skipBlurRef.current) {
                        skipBlurRef.current = false;
                        return;
                      }
                      commitRename(term.ID);
                    }}
                    onKeyDown={(e) => {
                      e.stopPropagation();
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        e.currentTarget.blur();
                      } else if (e.key === 'Escape') {
                        e.preventDefault();
                        skipBlurRef.current = true;
                        setEditingId(null);
                      }
                    }}
                  />
                ) : (
                  <button
                    role="tab"
                    aria-selected={selected}
                    className="min-w-0 truncate text-xs"
                    // 双击改名不是显式按钮，hover 提示里写出来，否则用户不知道能改
                    title={onRename ? t('ui.terminal.rename_hint', { label }) : label}
                    onDoubleClick={(e) => {
                      if (!onRename) return;
                      e.preventDefault();
                      e.stopPropagation();
                      startRename(term.ID, label);
                    }}
                  >
                    {label}
                  </button>
                )}
                <button
                  className={cn(
                    'ml-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-sm text-sm leading-none text-muted-foreground transition-opacity hover:bg-muted hover:text-foreground',
                    selected ? 'opacity-70 hover:opacity-100' : 'opacity-0 group-hover:opacity-100',
                  )}
                  aria-label={t('ui.terminal.close_tab', { label })}
                  onClick={(e) => {
                    e.stopPropagation();
                    onCloseTerminal(term.ID);
                  }}
                >
                  ×
                </button>
                {selected && <span className={TAB_UNDERLINE} />}
              </div>
            );
          })}
          <button
            type="button"
            className={cn(subTabBase, 'px-2 text-muted-foreground')}
            aria-label={t('ui.terminal.new')}
            title={t('ui.terminal.new_local')}
            onClick={onNewShell}
          >
            +
          </button>
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-hidden">
        {terms.length === 0 && <EmptyState title={t('ui.terminal.empty_hint')} />}
        {terms.map((term) => (
          <div
            key={term.ID}
            className={cn('h-full', subTab !== term.ID && 'hidden')}
            style={{ animation: 'kshell-fade-in var(--duration-fast) var(--ease-out)' }}
          >
            <TerminalView term={term} active={active && subTab === term.ID} />
          </div>
        ))}
      </div>
    </div>
  );
}
