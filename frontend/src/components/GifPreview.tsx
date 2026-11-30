// GifPreview：GIF 录制完成后贴合 GIF 尺寸的预览浮窗（复用 CaptureEditor 的无框浮窗外壳）。
// 顶栏标题 + 尺寸（拖动区），底栏三动作：关闭 / 仅复制到剪贴板 / 添加到输入框。
// GIF 用 <img> 直接播放动画；缩放手柄与编辑器共用 WindowResizeGrips。
import { useTranslation } from 'react-i18next';
import { Check, Copy, X } from 'lucide-react';
import type { CaptureDeliver } from './CaptureEditor';
import WindowResizeGrips from './WindowResizeGrips';

interface GifPreviewProps {
  width: number;
  height: number;
  /** data URL（image/gif;base64,...）或空（加载中）。 */
  src: string | null;
  onClose: () => void;
  onCommit: (deliver: CaptureDeliver) => Promise<void>;
  onResize?: (width: number, height: number) => void;
  committing?: boolean;
}

export default function GifPreview({ width, height, src, onClose, onCommit, onResize, committing }: GifPreviewProps) {
  const { t } = useTranslation();
  return (
    <div
      data-testid="gif-preview"
      role="dialog"
      aria-modal="true"
      aria-label={t('ui.capture.editor.preview_title')}
      className="fixed inset-0 z-[60] flex flex-col bg-[#0f1115] outline-none"
    >
      {onResize && <WindowResizeGrips onResize={onResize} />}
      <div
        data-testid="gif-preview-toolbar"
        className="kshell-drag flex h-11 shrink-0 flex-nowrap items-center justify-between gap-2 overflow-hidden border-b border-white/10 bg-black/50 px-3"
      >
        <span className="min-w-0 truncate text-sm font-medium text-white/90">{t('ui.capture.editor.preview_title')}</span>
        <span data-testid="gif-preview-size" className="shrink-0 text-[11px] tabular-nums text-white/40">
          {width} × {height}
        </span>
      </div>

      <div className="flex min-h-0 flex-1 items-center justify-center overflow-hidden p-4">
        {src ? (
          <img data-testid="gif-preview-image" src={src} alt="" className="max-h-full max-w-full object-contain shadow-2xl" />
        ) : (
          <p className="text-sm text-white/50">{t('ui.files.loading')}</p>
        )}
      </div>

      <div
        data-testid="gif-preview-actions"
        className="kshell-drag flex h-10 shrink-0 items-center justify-end gap-1.5 border-t border-white/10 bg-black/50 px-3"
      >
        <button
          type="button"
          data-testid="gif-preview-close"
          onClick={onClose}
          disabled={committing}
          className="kshell-no-drag flex items-center gap-1 rounded px-2 py-1 text-sm text-white/80 hover:bg-white/10 hover:text-white"
        >
          <X size={14} />
          {t('ui.capture.editor.preview_close')}
        </button>
        <button
          type="button"
          data-testid="gif-preview-copy"
          onClick={() => void onCommit('copy')}
          disabled={committing}
          className="kshell-no-drag flex items-center gap-1 rounded border border-white/20 px-2 py-1 text-sm text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-60"
        >
          <Copy size={14} />
          {t('ui.capture.editor.copy')}
        </button>
        <button
          type="button"
          data-testid="gif-preview-attach"
          onClick={() => void onCommit('attach')}
          disabled={committing}
          className="kshell-no-drag flex items-center gap-1 rounded bg-primary px-3 py-1 text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60"
        >
          <Check size={14} />
          {t('ui.capture.editor.attach')}
        </button>
      </div>
    </div>
  );
}
