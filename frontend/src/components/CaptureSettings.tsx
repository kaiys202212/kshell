// CaptureSettings：设置页「屏幕抓取」分区。
// Supported=false 时整块不渲染（非 Windows 构建不注入入口，见设计 13.1）。
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronRight } from 'lucide-react';
import * as api from '../lib/api';
import type { CaptureSettingsView, HotkeyStatusView } from '../lib/api';
import { backendError, translateBackend } from '../lib/errors';
import { cn } from '../lib/cn';
import { Button } from './ui/button';
import HotkeyInput from './HotkeyInput';

// 空串=恢复默认：交给后端归一化会报非法，这里显式补默认值，用户「清除」即可复位。
const withDefault = (v: string, def: string) => (v.trim() === '' ? def : v);

// 「录制细节」默认收起，只把用户主动展开的选择记在本地（跨会话保留）。
const DETAILS_STORAGE_KEY = 'kshell-capture-details-open';

function loadDetailsOpen(): boolean {
  try {
    return localStorage.getItem(DETAILS_STORAGE_KEY) === '1';
  } catch {
    return false; // 隐私模式等禁用存储时退回默认收起
  }
}

function hotkeyBadge(t: (k: string) => string, st: HotkeyStatusView | undefined) {
  if (!st) return null;
  if (st.Registered) {
    return <span className="text-xs text-emerald-500">{t('ui.settings.capture.hotkey_ok')}</span>;
  }
  const key = st.ErrorKey === 'err.capture.hotkey_in_use'
    ? 'ui.settings.capture.hotkey_in_use'
    : st.ErrorKey === 'err.capture.hotkey_unknown_action'
      ? 'ui.settings.capture.hotkey_unknown'
      : 'ui.settings.capture.hotkey_invalid';
  return <span className="text-xs text-destructive">{t(key)}</span>;
}

export default function CaptureSettings() {
  const { t } = useTranslation();
  const [view, setView] = useState<CaptureSettingsView | null>(null);
  const [draft, setDraft] = useState<CaptureSettingsView | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  // 连续快速改键时只认最新一次提交的响应，避免前一次迟到的整表提交/回读回滚后一次。
  const applySeq = useRef(0);
  // 录制细节（GIF 参数）默认收起；展开态写 localStorage，用户下次进入沿用。
  const [detailsOpen, setDetailsOpen] = useState(loadDetailsOpen);
  const toggleDetails = () => {
    const next = !detailsOpen;
    setDetailsOpen(next);
    try {
      localStorage.setItem(DETAILS_STORAGE_KEY, next ? '1' : '0');
    } catch {
      // 存储不可用时只影响持久化，当前会话内仍可展开/收起
    }
  };

  useEffect(() => {
    let alive = true;
    // 整体 mock 掉 lib/api 的用例可能缺抓取导出：缺失时整块不渲染。
    if (typeof api.getCaptureSettings !== 'function') return;
    void api.getCaptureSettings().then((v) => {
      if (!alive) return;
      setView(v);
      setDraft(v);
    });
    const off = typeof api.onCaptureStatus === 'function' ? api.onCaptureStatus((v) => {
      if (!alive) return;
      setView(v);
      // 状态变化只刷新只读部分，不覆盖用户正在编辑的草稿。
      setDraft((d) => (d ? { ...d, State: v.State, HotkeyStatus: v.HotkeyStatus } : v));
    }) : () => {};
    const offErr = typeof api.onCaptureError === 'function' ? api.onCaptureError((p) => {
      if (!alive) return;
      setMessage(translateBackend(p.Key));
    }) : () => {};
    return () => {
      alive = false;
      off();
      offErr();
    };
  }, []);

  if (!view || !draft || !view.Supported) return null;

  const update = (patch: Partial<CaptureSettingsView>) => setDraft((d) => (d ? { ...d, ...patch } : d));
  const status = (action: string) => (view.HotkeyStatus ?? []).find((s) => s.Action === action);

  const submit = (src: CaptureSettingsView) => api.setCaptureSettings({
    Enabled: src.Enabled,
    ScreenshotHotkey: withDefault(src.ScreenshotHotkey, 'Alt+A'),
    GIFHotkey: withDefault(src.GIFHotkey, 'Alt+V'),
    ToggleWindowHotkey: withDefault(src.ToggleWindowHotkey, 'Alt+Shift+K'),
    IncludeCursor: src.IncludeCursor,
    HideWindow: src.HideWindow,
    SaveScreenshots: src.SaveScreenshots,
    OutputDir: src.OutputDir,
    GIF: src.GIF,
  });

  // 热键录入/清除后立即提交并回读归一化结果：录完组合键即生效，无需再点保存。
  const applyHotkey = async (patch: Partial<CaptureSettingsView>) => {
    const next = { ...draft, ...patch };
    setDraft(next);
    if (typeof api.setCaptureSettings !== 'function') return;
    const seq = ++applySeq.current;
    setBusy(true);
    setMessage('');
    try {
      await submit(next);
      if (seq !== applySeq.current) return;
      setMessage(t('ui.settings.capture.saved'));
      if (typeof api.getCaptureSettings === 'function') {
        // 包装层失败时返回 Supported=false 而不是抛错：必须忽略，否则整块 UI 消失。
        const v = await api.getCaptureSettings();
        if (seq !== applySeq.current || !v.Supported) return;
        // 回读可能早于热键线程完成重注册：徽标以 capture:status 事件为准，
        // 保留当前状态，避免把刚到达的新结果刷回旧值。
        setView((cur) => ({ ...v, HotkeyStatus: (cur ?? v).HotkeyStatus }));
        // 只回写热键相关字段，保留用户其它未保存的编辑。
        setDraft((d) => (d ? {
          ...d,
          ScreenshotHotkey: v.ScreenshotHotkey,
          GIFHotkey: v.GIFHotkey,
          ToggleWindowHotkey: v.ToggleWindowHotkey,
        } : d));
      }
    } catch (e) {
      if (seq !== applySeq.current) return;
      setMessage(backendError(e));
      // 后端未接受该组合：草稿回滚到上次有效值，避免输入框显示一个没生效的键。
      setDraft((d) => (d ? {
        ...d,
        ScreenshotHotkey: view.ScreenshotHotkey,
        GIFHotkey: view.GIFHotkey,
        ToggleWindowHotkey: view.ToggleWindowHotkey,
      } : d));
    } finally {
      if (seq === applySeq.current) setBusy(false);
    }
  };

  const save = async () => {
    if (typeof api.setCaptureSettings !== 'function') return;
    // 与热键即时提交共用序号：显式保存会作废仍在途的改键响应，
    // 避免两者交错时旧回读覆盖新结果。
    const seq = ++applySeq.current;
    setBusy(true);
    setMessage('');
    try {
      await submit(draft);
      if (seq === applySeq.current) setMessage(t('ui.settings.capture.saved'));
    } catch (e) {
      if (seq === applySeq.current) setMessage(backendError(e));
    } finally {
      if (seq === applySeq.current) setBusy(false);
    }
  };

  const testShot = async () => {
    if (typeof api.captureScreenshot !== 'function') return;
    setBusy(true);
    setMessage('');
    try {
      const res = await api.captureScreenshot();
      setMessage(`${res.Width}×${res.Height} · ${Math.round(res.Bytes / 1024)}KB`);
    } catch (e) {
      setMessage(backendError(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="mb-5 rounded border border-border bg-card p-3.5">
      <div className="mb-3 flex items-center gap-3">
        <h2 className="text-sm font-medium">{t('ui.settings.capture.title')}</h2>
        <span className="text-xs text-muted-foreground">
          {t(`ui.settings.capture.state.${view.State}`)}
        </span>
      </div>

      <label className="mb-3 flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={draft.Enabled}
          onChange={(e) => update({ Enabled: e.currentTarget.checked })}
        />
        {t('ui.settings.capture.enabled')}
      </label>

      <dl className="grid grid-cols-[max-content_1fr] items-center gap-x-4 gap-y-2 text-sm">
        <dt>{t('ui.settings.capture.hotkey_screenshot')}</dt>
        <dd className="flex items-center gap-2">
          <HotkeyInput
            testId="capture-hotkey-shot"
            ariaLabel={t('ui.settings.capture.hotkey_screenshot')}
            value={draft.ScreenshotHotkey}
            onChange={(v) => void applyHotkey({ ScreenshotHotkey: v })}
            disabled={busy}
          />
          {hotkeyBadge(t, status('screenshot'))}
        </dd>

        <dt>{t('ui.settings.capture.hotkey_gif')}</dt>
        <dd className="flex items-center gap-2">
          <HotkeyInput
            testId="capture-hotkey-gif"
            ariaLabel={t('ui.settings.capture.hotkey_gif')}
            value={draft.GIFHotkey}
            onChange={(v) => void applyHotkey({ GIFHotkey: v })}
            disabled={busy}
          />
          {hotkeyBadge(t, status('gif'))}
        </dd>

        <dt>{t('ui.settings.capture.hotkey_toggle')}</dt>
        <dd className="flex items-center gap-2">
          <HotkeyInput
            testId="capture-hotkey-toggle"
            ariaLabel={t('ui.settings.capture.hotkey_toggle')}
            value={draft.ToggleWindowHotkey}
            onChange={(v) => void applyHotkey({ ToggleWindowHotkey: v })}
            disabled={busy}
          />
          {hotkeyBadge(t, status('toggle_window'))}
        </dd>

        <dt>{t('ui.settings.capture.scope')}</dt>
        <dd className="text-muted-foreground">{t('ui.settings.capture.scope_monitor')}</dd>

        <dt>{t('ui.settings.capture.output_dir')}</dt>
        <dd className="flex items-center gap-2">
          <span className="min-w-0 truncate text-muted-foreground" title={draft.EffectiveOutputDir}>
            {draft.OutputDir || draft.EffectiveOutputDir}
          </span>
          <Button
            size="sm"
            variant="secondary"
            onClick={async () => {
              if (typeof api.pickDirectory !== 'function') return;
              const dir = await api.pickDirectory(t('ui.settings.capture.output_dir'));
              if (dir) update({ OutputDir: dir });
            }}
          >
            {t('ui.settings.capture.output_dir_pick')}
          </Button>
        </dd>
      </dl>

      <div className="mt-3 flex flex-wrap gap-4 text-sm">
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={draft.IncludeCursor}
            onChange={(e) => update({ IncludeCursor: e.currentTarget.checked })}
          />
          {t('ui.settings.capture.include_cursor')}
        </label>
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={draft.HideWindow}
            onChange={(e) => update({ HideWindow: e.currentTarget.checked })}
          />
          {t('ui.settings.capture.hide_window')}
        </label>
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={draft.SaveScreenshots}
            onChange={(e) => update({ SaveScreenshots: e.currentTarget.checked })}
          />
          {t('ui.settings.capture.save_screenshots')}
        </label>
      </div>

      <button
        type="button"
        className="mt-3 flex w-full items-center gap-1.5 text-sm text-muted-foreground transition-colors hover:text-foreground"
        aria-expanded={detailsOpen}
        aria-controls={detailsOpen ? 'capture-recording-details' : undefined}
        onClick={toggleDetails}
      >
        <ChevronRight
          className={cn('h-3.5 w-3.5 transition-transform', detailsOpen && 'rotate-90')}
          aria-hidden="true"
        />
        {t('ui.settings.capture.recording_details')}
      </button>

      {detailsOpen && (
        <div id="capture-recording-details">
          <div className="mt-2 grid grid-cols-2 gap-3 text-sm sm:grid-cols-4">
            <label className="flex flex-col gap-1">
              <span>{t('ui.settings.capture.fps')}</span>
              <input
                type="number"
                min={5}
                max={15}
                value={draft.GIF.FPS}
                onChange={(e) => update({ GIF: { ...draft.GIF, FPS: Number(e.currentTarget.value) } })}
                className="rounded border border-border bg-background px-2 py-1"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>{t('ui.settings.capture.max_seconds')}</span>
              <input
                type="number"
                min={3}
                max={60}
                value={draft.GIF.MaxSeconds}
                onChange={(e) => update({ GIF: { ...draft.GIF, MaxSeconds: Number(e.currentTarget.value) } })}
                className="rounded border border-border bg-background px-2 py-1"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>{t('ui.settings.capture.max_width')}</span>
              <input
                type="number"
                min={320}
                max={3840}
                step={80}
                value={draft.GIF.MaxWidth}
                onChange={(e) => update({ GIF: { ...draft.GIF, MaxWidth: Number(e.currentTarget.value) } })}
                className="rounded border border-border bg-background px-2 py-1"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span>{t('ui.settings.capture.colors')}</span>
              <select
                value={draft.GIF.Colors}
                onChange={(e) => update({ GIF: { ...draft.GIF, Colors: Number(e.currentTarget.value) } })}
                className="rounded border border-border bg-card px-2 py-1"
              >
                <option value={16}>16</option>
                <option value={64}>64</option>
                <option value={256}>256</option>
              </select>
            </label>
          </div>

          <label className="mt-3 flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={draft.GIF.Loop}
              onChange={(e) => update({ GIF: { ...draft.GIF, Loop: e.currentTarget.checked } })}
            />
            {t('ui.settings.capture.loop')}
          </label>
        </div>
      )}

      <p className="mt-3 text-xs text-muted-foreground">{t('ui.settings.capture.hotkey_hint')}</p>
      <p className="mt-1 text-xs text-muted-foreground">{t('ui.settings.capture.conflict_alt_a')}</p>
      <p className="mt-1 text-xs text-muted-foreground">{t('ui.settings.capture.privacy')}</p>

      <div className="mt-3 flex items-center gap-2">
        <Button size="sm" disabled={busy} onClick={() => void save()}>
          {t('ui.settings.capture.save')}
        </Button>
        <Button size="sm" variant="secondary" disabled={busy} onClick={() => void testShot()}>
          {t('ui.settings.capture.test_screenshot')}
        </Button>
        <Button size="sm" variant="secondary" onClick={() => void api.openCapturesDir?.()}>
          {t('ui.settings.capture.open_dir')}
        </Button>
        {message && <span className="text-xs text-muted-foreground">{message}</span>}
      </div>
    </section>
  );
}