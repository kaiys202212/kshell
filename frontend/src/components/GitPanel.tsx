// 右栏 Git SCM 面板（对齐 VS Code Source Control + Graph）。
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { KeyboardEvent as ReactKeyboardEvent, PointerEvent as ReactPointerEvent } from 'react';
import {
  ArrowDownUp,
  Check,
  ChevronDown,
  CloudDownload,
  Download,
  Ellipsis,
  Loader2,
  RefreshCw,
  Sparkles,
} from 'lucide-react';
import {
  generateCommitMessage,
  gitCheckout,
  gitCommit,
  gitCommitStat,
  gitCreateBranch,
  gitDiscard,
  gitFetch,
  gitFetchAll,
  gitLog,
  gitPull,
  gitPush,
  gitRefs,
  gitSCM,
  gitStage,
  gitStashApply,
  gitStashDrop,
  gitStashPop,
  gitStashPush,
  gitUnstage,
  onFilesChanged,
  onGitChanged,
} from '../lib/api';
import type { GitDiffSide, GitLogCommit, GitRef, GitSCMEntry, GitSCMSnapshot } from '../lib/api';
import { backendError } from '../lib/errors';
import { refreshGitStatus } from '../lib/git';
import { sameWorkspacePath } from '../lib/workspacePath';
import { loadLogSel, resolveLogFilter, saveLogSel } from '../lib/gitLogSel';
import { loadSyncRemote, saveSyncRemote } from '../lib/gitSyncRemote';
import { clampSplit, loadSplit, saveSplit } from '../lib/gitSplit';
import type { GraphCommit } from '../lib/gitGraph';
import { cn } from '../lib/cn';
import { PANE_HEADER } from '../lib/ui';
import { useAppStore } from '../state/store';
import { Button } from './ui/button';
import { EmptyState } from './ui/empty-state';
import { Input } from './ui/input';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from './ui/dropdown-menu';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from './ui/tooltip';
import { GitChangeTree } from './GitChangeTree';
import { GitLogGraph } from './GitLogGraph';

export type GitDiffSpec =
  | { kind?: 'file'; repoRel: string; path: string; side: GitDiffSide; preview: boolean }
  | { kind: 'commit'; repoRel: string; hash: string; preview: boolean };

function toGraph(commits: GitLogCommit[]): GraphCommit[] {
  return commits.map((c) => ({
    hash: c.Hash,
    parents: c.Parents ?? [],
    subject: c.Subject,
    author: c.Author,
    date: c.Date,
    decorations: c.Decorations ?? [],
  }));
}

// 选中的嵌套仓库（常见是 agent 建了又清理的 worktree）被回收后，git -C <不存在目录> 一律退出 128，
// 而 fatal 文案走 stderr 被后端丢弃，只剩裸 `exit status 128` 弹给用户。这里重取一次仓库列表判定：
// 已消失则让调用方降级回主工作区。查询失败按「未消失」处理，避免后端抖动时误降级。
async function repoReclaimed(wsPath: string, repoRel: string): Promise<boolean> {
  if (!repoRel) return false;
  try {
    const s = await gitSCM(wsPath, '', '');
    return !(s.Repos ?? []).some((r) => r.Rel === repoRel);
  } catch {
    return false;
  }
}

/** 原生 select 长路径前省略：rtl 显示 + option 仍 ltr。 */
const selectEllipsis =
  'w-full min-w-0 max-w-full truncate rounded-md border border-border bg-card px-1 text-left [direction:rtl] [text-align:left] [&_option]:[direction:ltr]';

export default function GitPanel({
  wsPath,
  visible,
  onOpenDiff,
}: {
  wsPath: string;
  visible: boolean;
  onOpenDiff: (spec: GitDiffSpec) => void;
}) {
  const { t, i18n } = useTranslation();
  const notify = useAppStore((s) => s.notify);
  const [snap, setSnap] = useState<GitSCMSnapshot | null>(null);
  const [repoRel, setRepoRel] = useState('');
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const [genBusy, setGenBusy] = useState(false);
  const [refs, setRefs] = useState<GitRef[]>([]);
  const [commits, setCommits] = useState<GitLogCommit[]>([]);
  const [hasMore, setHasMore] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [logSel, setLogSel] = useState(() => loadLogSel(wsPath, ''));
  const [picked, setPicked] = useState('');
  const [split, setSplit] = useState(() => loadSplit(wsPath, ''));
  const splitRef = useRef<HTMLDivElement>(null);
  const splitDrag = useRef<{ startY: number; startSplit: number } | null>(null);
  const logReq = useRef(0);
  const loadMoreReq = useRef(0);
  const loadReq = useRef(0);
  const commitsRef = useRef(commits);
  commitsRef.current = commits;
  const hasMoreRef = useRef(hasMore);
  hasMoreRef.current = hasMore;
  const loadingMoreRef = useRef(loadingMore);
  loadingMoreRef.current = loadingMore;

  const { mode: logMode, ref: logRef } = resolveLogFilter(logSel);
  const LOG_PAGE = 100;

  const load = useCallback(async () => {
    // 快速连续切换同步源会并发多次 gitSCM，seq 用来丢弃过期响应，
    // 否则晚到的旧快照会把 SyncRemote 滚回旧源，与 localStorage 记忆打架。
    const seq = ++loadReq.current;
    try {
      const s = await gitSCM(wsPath, repoRel, loadSyncRemote(wsPath, repoRel));
      if (seq !== loadReq.current) return;
      setSnap(s);
      const list = s.Repos ?? [];
      if (repoRel && list.length > 0 && !list.some((r) => r.Rel === repoRel)) {
        // 选中的嵌套仓库已被回收（典型是 agent 建了又清理的 worktree）：降级回主工作区。
        // 不降级的话 git log / refs 会一直打不存在的目录，只回裸 exit status 128。
        // 列表为空时不判定：远端短暂不可达也会得到空列表，误降级会丢用户选择。
        setRepoRel('');
        return;
      }
      if (!repoRel && list.length > 0 && !s.IsRepo) {
        const first = list[0];
        if (first.Rel) setRepoRel(first.Rel);
      }
    } catch (e) {
      if (seq !== loadReq.current) return;
      notify(t('ui.git.read_failed', { err: backendError(e) }), 'error');
    }
    // t 保留在依赖：load 仅重取 git 状态（setSnap），不触碰用户输入/选择（msg/repoRel），
    // 切语言重跑无副作用，保留可让错误 toast 用当前语言；故与文件加载 effect 的取舍不同。
  }, [wsPath, repoRel, notify, t]);

  const loadLog = useCallback(async () => {
    const seq = ++logReq.current;
    loadMoreReq.current += 1; // 作废进行中的触底加载
    loadingMoreRef.current = false;
    setLoadingMore(false);
    try {
      const [r, logs] = await Promise.all([
        gitRefs(wsPath, repoRel),
        gitLog(wsPath, repoRel, logMode, logRef, LOG_PAGE, 0),
      ]);
      if (seq !== logReq.current) return;
      setRefs(r ?? []);
      const list = logs ?? [];
      setCommits(list);
      const more = list.length === LOG_PAGE;
      hasMoreRef.current = more;
      setHasMore(more);
    } catch (e) {
      // 选中的嵌套仓库已消失时 load()/loadLog() 可能并发跑到，两个响应都会撞 128；
      // loadLog 先失败也不能弹裸 128，改为降级回主工作区由 effect 重拉。
      if (await repoReclaimed(wsPath, repoRel)) {
        if (seq !== logReq.current) return;
        setRepoRel('');
        return;
      }
      if (seq !== logReq.current) return;
      // 失败不再静默空白：与状态区 load() 一致给出 toast，便于远端排查（如 git 不在 PATH）
      notify(t('ui.git.log_read_failed', { err: backendError(e) }), 'error');
      setCommits([]);
      hasMoreRef.current = false;
      setHasMore(false);
    }
    // t 保留在依赖：与 load() 同款取舍，切语言重拉日志无副作用，可让错误 toast 用当前语言。
  }, [wsPath, repoRel, logMode, logRef, notify, t]);

  const loadMoreLog = useCallback(async () => {
    if (!hasMoreRef.current || loadingMoreRef.current) return;
    const skip = commitsRef.current.length;
    const seq = ++loadMoreReq.current;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    try {
      const logs = await gitLog(wsPath, repoRel, logMode, logRef, LOG_PAGE, skip);
      if (seq !== loadMoreReq.current) return;
      const page = logs ?? [];
      const seen = new Set(commitsRef.current.map((c) => c.Hash));
      const extra = page.filter((c) => !seen.has(c.Hash));
      if (extra.length) {
        setCommits([...commitsRef.current, ...extra]);
      }
      // 不足一页，或满页但无新增（重叠/历史变动）时静默停止
      const more = page.length === LOG_PAGE && extra.length > 0;
      hasMoreRef.current = more;
      setHasMore(more);
    } catch {
      if (seq !== loadMoreReq.current) return;
      // 保留已有列表与 hasMore，便于再次触底重试
    } finally {
      if (seq === loadMoreReq.current) {
        loadingMoreRef.current = false;
        setLoadingMore(false);
      }
    }
  }, [wsPath, repoRel, logMode, logRef]);

  useEffect(() => {
    setLogSel(loadLogSel(wsPath, repoRel));
    setSplit(loadSplit(wsPath, repoRel));
  }, [wsPath, repoRel]);

  useEffect(() => {
    if (visible) void load();
  }, [visible, load]);

  useEffect(() => {
    if (visible) void loadLog();
  }, [visible, loadLog]);

  // 主动发现 git 变化：.git 元数据变更（stage/commit/checkout/fetch）刷新状态与日志；
  // 工作区文件变更只影响 staged/working 列表（不影响提交历史），只刷状态。
  // 后端已按 300ms 去抖；仅可见时订阅，隐藏页签不重复请求。
  useEffect(() => {
    if (!visible) return;
    const offGit = onGitChanged((path) => {
      if (!sameWorkspacePath(path, wsPath)) return;
      void load();
      void loadLog();
    });
    const offFiles = onFilesChanged((path) => {
      if (!sameWorkspacePath(path, wsPath)) return;
      void load();
    });
    return () => {
      offGit();
      offFiles();
    };
  }, [visible, wsPath, load, loadLog]);

  const setLogSelPersist = (sel: string) => {
    setLogSel(sel);
    saveLogSel(wsPath, repoRel, sel);
  };

  const run = async (fn: () => Promise<void>, ok?: string) => {
    setBusy(true);
    try {
      await fn();
      if (ok) notify(ok, 'success');
    } catch (e) {
      notify(backendError(e), 'error');
    } finally {
      // 失败也要刷新：fetch/pull 可能已改动远端跟踪引用，留着旧 ↑↓ 会与磁盘状态不符，
      // 用户只能靠手动刷新才发现。刷新本身出错就保持原状，由下次手动刷新兜底。
      try {
        await refreshGitStatus(wsPath);
        await load();
        await loadLog();
      } catch {
        /* 忽略刷新失败 */
      }
      setBusy(false);
    }
  };

  const staged = useMemo(() => (snap?.Entries ?? []).filter((e) => e.Staged), [snap]);
  const working = useMemo(
    () => (snap?.Entries ?? []).filter((e) => e.Unstaged || e.Untracked),
    [snap],
  );
  const repos = snap?.Repos ?? [];
  const canSync = Boolean(snap?.HasUpstream && ((snap.Ahead ?? 0) > 0 || (snap.Behind ?? 0) > 0));
  const dirty = staged.length + working.length > 0;
  const canCommit = Boolean(msg.trim() && staged.length > 0);
  const loadStat = useCallback(
    (hash: string) => gitCommitStat(wsPath, repoRel, hash),
    [wsPath, repoRel],
  );

  const doCommit = () => {
    const m = msg.trim();
    if (!m || staged.length === 0) return;
    setMsg('');
    void run(() => gitCommit(wsPath, repoRel, m), t('ui.git.committed'));
  };

  const doGenerateMsg = async () => {
    if (genBusy || busy || staged.length === 0) return;
    setGenBusy(true);
    try {
      const m = await generateCommitMessage(
        wsPath,
        repoRel,
        i18n.language.toLowerCase().startsWith('zh') ? 'zh' : 'en',
      );
      if (m.trim()) setMsg(m.trim());
    } catch (e) {
      notify(backendError(e), 'error');
    } finally {
      setGenBusy(false);
    }
  };

  const openEntry = (e: GitSCMEntry, side: GitDiffSide, preview: boolean) => {
    onOpenDiff({ repoRel, path: e.Path, side, preview });
  };

  const openCommit = (hash: string, preview: boolean) => {
    onOpenDiff({ kind: 'commit', repoRel, hash, preview });
  };

  const onSplitPointer = (ev: ReactPointerEvent<HTMLDivElement>) => {
    const el = splitRef.current;
    if (!el) return;
    ev.preventDefault();
    // 增量拖动：相对按下点移动，避免绝对坐标把分割线“吸”到指针造成跳动/偏移。
    splitDrag.current = { startY: ev.clientY, startSplit: split };
    try {
      ev.currentTarget.setPointerCapture(ev.pointerId);
    } catch {
      /* 部分环境无 capture，仍靠 window 监听 */
    }
    const move = (e: PointerEvent) => {
      const drag = splitDrag.current;
      if (!drag) return;
      const rect = el.getBoundingClientRect();
      if (rect.height <= 0) return;
      const next = clampSplit(drag.startSplit + (e.clientY - drag.startY) / rect.height);
      setSplit(next);
    };
    const up = () => {
      splitDrag.current = null;
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      setSplit((cur) => {
        saveSplit(wsPath, repoRel, cur);
        return cur;
      });
    };
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
  };

  // 先 fetch 再同步：面板里的 ↑↓ 来自本地缓存的远端跟踪引用，可能已过期；
  // 直接按旧计数 pull/push 会出现「远端已有新提交却什么都不做」。fetch 后重取快照，
  // 按最新差异决定拉取/推送；pull 产生合并提交会改变领先数，需再取一次。
  const sync = () =>
    run(async () => {
      const remote = snap?.SyncRemote ?? '';
      await gitFetch(wsPath, repoRel, remote);
      let next = await gitSCM(wsPath, repoRel, remote);
      if ((next?.Behind ?? 0) > 0) {
        await gitPull(wsPath, repoRel, remote);
        next = await gitSCM(wsPath, repoRel, remote);
      }
      if ((next?.Ahead ?? 0) > 0) await gitPush(wsPath, repoRel, remote);
    }, t('ui.git.synced'));

  const onMsgKey = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      doCommit();
    }
  };

  if (!visible && !snap) {
    return <div className="hidden" />;
  }

  if (snap && !snap.IsRepo && repos.length === 0) {
    return <EmptyState title={t('ui.git.not_a_repo')} />;
  }

  const localRefs = refs.filter((r) => r.Kind === 'local');
  const remoteRefs = refs.filter((r) => r.Kind === 'remote');
  const branchLabel = snap?.Branch || 'master';

  return (
    <TooltipProvider delayDuration={300}>
      <div ref={splitRef} className="flex h-full min-h-0 flex-col overflow-hidden text-xs">
        {repos.length > 1 && (
          <select
            className={cn(selectEllipsis, 'mb-1 h-7 shrink-0')}
            aria-label={t('ui.git.select_repo')}
            title={repoRel ? repoRel : t('ui.git.workspace_root')}
            value={repoRel}
            onChange={(e) => setRepoRel(e.target.value)}
          >
            {repos.map((r) => (
              <option key={r.Rel || '__root'} value={r.Rel}>
                {r.Rel ? r.Rel : t('ui.git.workspace_root')} ({r.Branch || '?'})
              </option>
            ))}
          </select>
        )}

        <div className="flex shrink-0 items-center gap-1 px-0.5 pb-1">
          <span className="min-w-0 truncate font-medium" title={snap?.Branch}>
            {snap?.Branch || '—'}
          </span>
          {snap?.HasUpstream && (
            <span className="text-muted-foreground">
              ↑{snap.Ahead} ↓{snap.Behind}
            </span>
          )}
          {(snap?.Remotes ?? []).length > 0 && (
            <select
              className={cn(selectEllipsis, 'h-7 max-w-28 shrink-0 text-muted-foreground')}
              aria-label={t('ui.git.sync_source_aria')}
              title={t('ui.git.sync_source_title')}
              value={snap?.SyncRemote ?? ''}
              onChange={(e) => {
                saveSyncRemote(wsPath, repoRel, e.target.value);
                void load();
              }}
            >
              {(snap?.Remotes ?? []).map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>
          )}
          <div className="ml-auto flex items-center gap-0.5">
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={busy}
                  aria-label={t('ui.git.refresh_scm')}
                  onClick={() => void load()}
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent>{t('ui.git.refresh_scm')}</TooltipContent>
            </Tooltip>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button size="icon" variant="ghost" aria-label={t('ui.git.actions_aria')} disabled={busy}>
                  <Ellipsis className="h-3.5 w-3.5" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger>{t('ui.git.pull')}</DropdownMenuSubTrigger>
                  <DropdownMenuSubContent>
                    <DropdownMenuItem
                      onSelect={() => void run(() => gitPull(wsPath, repoRel, snap?.SyncRemote ?? ''), t('ui.git.pulled'))}
                    >
                      {t('ui.git.pull')}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      onSelect={() => void run(() => gitFetch(wsPath, repoRel, snap?.SyncRemote ?? ''), t('ui.git.fetched'))}
                    >
                      {t('ui.git.fetch')}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => void run(() => gitFetchAll(wsPath, repoRel), t('ui.git.fetched_all'))}>
                      {t('ui.git.fetch_all')}
                    </DropdownMenuItem>
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
                <DropdownMenuItem
                  onSelect={() => void run(() => gitPush(wsPath, repoRel, snap?.SyncRemote ?? ''), t('ui.git.pushed'))}
                >{t('ui.git.push')}</DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!msg.trim() || staged.length === 0}
                  onSelect={() => {
                    const m = msg.trim();
                    setMsg('');
                    void run(() => gitCommit(wsPath, repoRel, m), t('ui.git.committed'));
                  }}
                >
                  {t('ui.git.commit')}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger>{t('ui.git.checkout_branch')}</DropdownMenuSubTrigger>
                  <DropdownMenuSubContent className="max-h-64">
                    <DropdownMenuLabel>{t('ui.git.local')}</DropdownMenuLabel>
                    {localRefs.map((r) => (
                      <DropdownMenuItem key={r.Name} onSelect={() => void run(() => gitCheckout(wsPath, repoRel, r.Name))}>
                        {r.Name}
                        {r.Current ? ' ·' : ''}
                      </DropdownMenuItem>
                    ))}
                    <DropdownMenuLabel>{t('ui.git.remote')}</DropdownMenuLabel>
                    {remoteRefs.map((r) => (
                      <DropdownMenuItem key={r.Name} onSelect={() => void run(() => gitCheckout(wsPath, repoRel, r.Name))}>
                        {r.Name}
                      </DropdownMenuItem>
                    ))}
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      onSelect={() => {
                        const name = window.prompt(t('ui.git.new_branch_prompt'));
                        if (!name?.trim()) return;
                        void run(() => gitCreateBranch(wsPath, repoRel, name.trim()));
                      }}
                    >
                      {t('ui.git.new_branch')}
                    </DropdownMenuItem>
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
                <DropdownMenuSub>
                  <DropdownMenuSubTrigger>{t('ui.git.stash')}</DropdownMenuSubTrigger>
                  <DropdownMenuSubContent>
                    <DropdownMenuItem onSelect={() => void run(() => gitStashPush(wsPath, repoRel, ''))}>{t('ui.git.stash_all')}</DropdownMenuItem>
                    <DropdownMenuItem
                      disabled={(snap?.Stashes ?? []).length === 0}
                      onSelect={() => void run(() => gitStashPop(wsPath, repoRel, 0))}
                    >
                      {t('ui.git.pop_latest')}
                    </DropdownMenuItem>
                  </DropdownMenuSubContent>
                </DropdownMenuSub>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        <div className="flex min-h-0 flex-col" style={{ height: `${split * 100}%` }}>
          <div className="mb-1 flex w-full shrink-0 items-center gap-1">
            <Input
              size="sm"
              className="w-full min-w-0 flex-1"
              placeholder={t('ui.git.commit_placeholder', { branch: branchLabel })}
              value={msg}
              onChange={(e) => setMsg(e.target.value)}
              onKeyDown={onMsgKey}
              aria-label={t('ui.git.commit_message_aria')}
            />
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-8 w-8 shrink-0 px-0"
                  disabled={genBusy || busy || staged.length === 0}
                  aria-busy={genBusy}
                  aria-label={t('ui.git.ai_generate_aria')}
                  title={t('ui.git.ai_generate')}
                  onClick={() => void doGenerateMsg()}
                >
                  {genBusy ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
                  ) : (
                    <Sparkles className="h-3.5 w-3.5" aria-hidden />
                  )}
                </Button>
              </TooltipTrigger>
              <TooltipContent>{t('ui.git.ai_generate')}</TooltipContent>
            </Tooltip>
          </div>
          <div className="mb-1 flex w-full shrink-0">
            <Button
              size="sm"
              className="h-8 min-w-0 flex-1 rounded-r-none"
              disabled={busy || genBusy || (dirty ? !canCommit : !canSync)}
              aria-label={t('ui.git.primary_action_aria')}
              onClick={() => {
                if (dirty) doCommit();
                else void sync();
              }}
            >
              {busy ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden />
              ) : dirty ? (
                <Check className="h-3.5 w-3.5" />
              ) : (
                <ArrowDownUp className="h-3.5 w-3.5" />
              )}
              {dirty ? t('ui.git.commit') : t('ui.git.sync')}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  size="sm"
                  className="h-8 w-8 shrink-0 rounded-l-none border-l border-primary-foreground/25 px-0"
                  disabled={busy || genBusy}
                  aria-label={t('ui.git.more_commit_aria')}
                >
                  <ChevronDown className="h-3.5 w-3.5" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem disabled={!canCommit || genBusy} onSelect={() => doCommit()}>
                  {t('ui.git.commit')}
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!canCommit || genBusy}
                  onSelect={() => {
                    const m = msg.trim();
                    if (!m) return;
                    setMsg('');
                    void run(async () => {
                      await gitCommit(wsPath, repoRel, m);
                      await gitPush(wsPath, repoRel, snap?.SyncRemote ?? '');
                    }, t('ui.git.commit_and_push'));
                  }}
                >
                  {t('ui.git.commit_and_push')}
                </DropdownMenuItem>
                <DropdownMenuItem disabled={!canSync || busy || genBusy} onSelect={() => void sync()}>
                  {t('ui.git.sync')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
          <div className="min-h-0 flex-1 overflow-auto">
            <GitChangeTree
              title={t('ui.git.staged')}
              entries={staged}
              side="staged"
              onOpen={openEntry}
              onStage={null}
              onUnstage={(paths) => void run(() => gitUnstage(wsPath, repoRel, paths))}
              onDiscard={null}
            />
            <GitChangeTree
              title={t('ui.git.changes')}
              entries={working}
              side="working"
              onOpen={openEntry}
              onStage={(paths) => void run(() => gitStage(wsPath, repoRel, paths))}
              onUnstage={null}
              onDiscard={(paths, label) => {
                if (!window.confirm(t('ui.git.discard_confirm', { label }))) return;
                void run(() => gitDiscard(wsPath, repoRel, paths));
              }}
            />
            <div className="mt-1">
              <div className={cn(PANE_HEADER, 'mb-1 flex items-center justify-between')}>
                <span>Stash ({(snap?.Stashes ?? []).length})</span>
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => void run(() => gitStashPush(wsPath, repoRel, ''))}>
                  Stash
                </Button>
              </div>
              {(snap?.Stashes ?? []).map((st) => (
                <div key={st.Index} className="flex items-center gap-1 py-0.5">
                  <span className="min-w-0 flex-1 truncate" title={st.Message}>
                    {st.Message}
                  </span>
                  <Button size="sm" variant="ghost" onClick={() => void run(() => gitStashPop(wsPath, repoRel, st.Index))}>
                    Pop
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => void run(() => gitStashApply(wsPath, repoRel, st.Index))}>
                    Apply
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      if (!window.confirm(t('ui.git.stash_drop_confirm', { message: st.Message }))) return;
                      void run(() => gitStashDrop(wsPath, repoRel, st.Index));
                    }}
                  >
                    Drop
                  </Button>
                </div>
              ))}
            </div>
          </div>
        </div>

        <div
          role="separator"
          aria-orientation="horizontal"
          aria-label={t('ui.git.split_aria')}
          className="h-1.5 shrink-0 cursor-ns-resize bg-border/80 hover:bg-primary/40"
          onPointerDown={onSplitPointer}
        />

        <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
          <div className="flex shrink-0 items-center gap-1 py-1">
            <select
              className={cn(selectEllipsis, 'h-7 flex-1')}
              aria-label={t('ui.git.log_filter_aria')}
              value={logSel}
              onChange={(e) => setLogSelPersist(e.target.value)}
            >
              <option value="current">{t('ui.git.current_branch')}</option>
              <option value="all">{t('ui.git.all')}</option>
              <optgroup label={t('ui.git.local')}>
                {localRefs.map((r) => (
                  <option key={`l:${r.Name}`} value={r.Name}>
                    {r.Name}
                  </option>
                ))}
              </optgroup>
              <optgroup label={t('ui.git.remote')}>
                {remoteRefs.map((r) => (
                  <option key={`r:${r.Name}`} value={r.Name}>
                    {r.Name}
                  </option>
                ))}
              </optgroup>
            </select>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={busy}
                  aria-label={t('ui.git.fetch')}
                  onClick={() => void run(() => gitFetch(wsPath, repoRel, snap?.SyncRemote ?? ''))}
                >
                  <Download className="h-3.5 w-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent>{t('ui.git.fetch')}</TooltipContent>
            </Tooltip>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={busy}
                  aria-label={t('ui.git.fetch_all')}
                  onClick={() => void run(() => gitFetchAll(wsPath, repoRel))}
                >
                  <CloudDownload className="h-3.5 w-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent>{t('ui.git.fetch_all')}</TooltipContent>
            </Tooltip>
            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={busy}
                  aria-label={t('ui.git.refresh_log')}
                  onClick={() => void loadLog()}
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent>{t('ui.git.refresh_log')}</TooltipContent>
            </Tooltip>
          </div>
          <GitLogGraph
            commits={toGraph(commits)}
            selected={picked}
            onSelect={setPicked}
            onOpenCommit={openCommit}
            loadStat={loadStat}
            onNearEnd={loadMoreLog}
          />
        </div>
      </div>
    </TooltipProvider>
  );
}
