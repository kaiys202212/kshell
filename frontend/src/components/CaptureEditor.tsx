// 截图预览编辑器：全屏 overlay + 双 canvas（底图重放 + 草稿层）。
// 坐标一律按原图像素处理：canvas 内部分辨率 = 截图尺寸，CSS 只做等比缩放，
// 因此标注与最终导出的 PNG 天然 1:1，不需要 DPI 换算。
//
// 完成 = 前端合成 PNG 交给后端落盘 + 写剪贴板；取消 = 丢弃，不产生文件。
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ArrowUpRight, Check, Copy, Grid3X3, Pencil, Redo2, Square, Type, Undo2, X } from 'lucide-react';
import { bytesToBase64 } from '../lib/base64';
import {
  appendPoint,
  clampUndoIndex,
  drawShape,
  drawShapes,
  normalizeRect,
  type Shape,
  type ToolKind,
} from '../lib/captureEditor';
import { backendError } from '../lib/errors';
import { useAppStore } from '../state/store';
import { cn } from '../lib/cn';
import WindowResizeGrips from './WindowResizeGrips';

export type CaptureDeliver = 'attach' | 'copy';

const COLORS = ['#ef4444', '#f59e0b', '#22c55e', '#3b82f6', '#ffffff', '#111827'];
const LINE_WIDTHS = [2, 4, 8];
const MOSAIC_BLOCK = 12;
const TEXT_FONT_SIZE = 28;

// 马赛克源像素：从原图取一次，重放/预览都从同一份数据取样，重叠涂抹不会二次劣化。
function readSourcePixels(image: CanvasImageSource | null, width: number, height: number): ImageData | null {
  if (!image || width <= 0 || height <= 0) return null;
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;
  ctx.drawImage(image, 0, 0, width, height);
  try {
    return ctx.getImageData(0, 0, width, height);
  } catch {
    return null;
  }
}

interface CaptureEditorProps {
  width: number;
  height: number;
  image: CanvasImageSource;
  /** 用户取消：由上层调 cancelScreenshotEdit 并关闭。 */
  onCancel: () => void;
  /** 用户完成：参数是合成后的 base64 PNG 与去向（attach=添加到输入框 / copy=仅剪贴板）；
   * 抛错则保持编辑器打开。 */
  onCommit: (pngBase64: string, deliver: CaptureDeliver) => Promise<void>;
  /** 调整浮窗尺寸（逻辑像素）；缺省则不挂缩放手柄。 */
  onResize?: (width: number, height: number) => void;
}

export default function CaptureEditor({ width, height, image, onCancel, onCommit, onResize }: CaptureEditorProps) {
  const { t } = useTranslation();
  const notify = useAppStore((s) => s.notify);
  const rootRef = useRef<HTMLDivElement>(null);
  const stageRef = useRef<HTMLDivElement>(null);
  const baseRef = useRef<HTMLCanvasElement>(null);
  const overlayRef = useRef<HTMLCanvasElement>(null);
  const sourceRef = useRef<ImageData | null>(null);
  const draftRef = useRef<Shape | null>(null);
  const drawingRef = useRef(false);

  const [scale, setScale] = useState(1);
  const [tool, setTool] = useState<ToolKind>('rect');
  const [color, setColor] = useState(COLORS[0]);
  const [lineWidth, setLineWidth] = useState(LINE_WIDTHS[1]);
  const [shapes, setShapes] = useState<Shape[]>([]);
  const [undoIndex, setUndoIndex] = useState(0);
  const [textInput, setTextInput] = useState<{ x: number; y: number; value: string } | null>(null);
  const [committing, setCommitting] = useState(false);

  const visibleShapes = useMemo(() => shapes.slice(0, undoIndex), [shapes, undoIndex]);

  // 适配舞台：缩小到可用区域内，小图不放大（最大 1:1）。
  const measure = useCallback(() => {
    const stage = stageRef.current;
    if (!stage || width <= 0 || height <= 0) return;
    const availW = Math.max(1, stage.clientWidth - 32);
    const availH = Math.max(1, stage.clientHeight - 32);
    setScale(Math.min(1, availW / width, availH / height));
  }, [width, height]);

  useLayoutEffect(() => {
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [measure]);

  // 聚焦根节点，保证键盘快捷键落在编辑器而不是终端/全局快捷键。
  useEffect(() => {
    rootRef.current?.focus();
  }, []);

  // 源像素只随图片变化读一次（大图 getImageData 有成本）。
  useEffect(() => {
    sourceRef.current = readSourcePixels(image, width, height);
  }, [image, width, height]);

  // 重绘底图：原图 + 已生效形状（撤销指针之前的部分）。
  useEffect(() => {
    const ctx = baseRef.current?.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, width, height);
    ctx.drawImage(image, 0, 0, width, height);
    drawShapes(ctx, visibleShapes, sourceRef.current);
  }, [image, visibleShapes, width, height]);

  const paintDraft = useCallback(() => {
    const ctx = overlayRef.current?.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, width, height);
    const draft = draftRef.current;
    if (!draft) return;
    if (draft.kind === 'mosaic') {
      drawShapes(ctx, [draft], sourceRef.current);
      return;
    }
    drawShape(ctx, draft);
  }, [width, height]);

  const toCoords = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      const rect = e.currentTarget.getBoundingClientRect();
      const ratio = rect.width > 0 ? width / rect.width : 1;
      const x = Math.min(width, Math.max(0, (e.clientX - rect.left) * ratio));
      const y = Math.min(height, Math.max(0, (e.clientY - rect.top) * ratio));
      return { x, y };
    },
    [width, height],
  );

  const commitShape = useCallback(
    (shape: Shape) => {
      setShapes((prev) => {
        const next = [...prev.slice(0, undoIndex), shape];
        setUndoIndex(next.length);
        return next;
      });
    },
    [undoIndex],
  );

  const onPointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (committing) return;
    const p = toCoords(e);
    if (tool === 'text') {
      setTextInput({ x: p.x, y: p.y, value: '' });
      return;
    }
    e.currentTarget.setPointerCapture?.(e.pointerId);
    drawingRef.current = true;
    if (tool === 'pen') {
      draftRef.current = { kind: 'pen', points: [[p.x, p.y]], color, width: lineWidth };
    } else if (tool === 'mosaic') {
      draftRef.current = { kind: 'mosaic', points: [[p.x, p.y]], block: MOSAIC_BLOCK };
    } else {
      draftRef.current = { kind: tool, x0: p.x, y0: p.y, x1: p.x, y1: p.y, color, width: lineWidth };
    }
    paintDraft();
  };

  const onPointerMove = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (!drawingRef.current || !draftRef.current) return;
    const p = toCoords(e);
    const draft = draftRef.current;
    if (draft.kind === 'pen' || draft.kind === 'mosaic') {
      if (!appendPoint(draft.points, p.x, p.y)) return;
    } else if (draft.kind === 'rect' || draft.kind === 'arrow') {
      draft.x1 = p.x;
      draft.y1 = p.y;
    }
    paintDraft();
  };

  const finishStroke = () => {
    if (!drawingRef.current) return;
    drawingRef.current = false;
    const draft = draftRef.current;
    draftRef.current = null;
    const ctx = overlayRef.current?.getContext('2d');
    if (ctx) ctx.clearRect(0, 0, width, height);
    if (!draft) return;
    // 零面积的点/线不落库，避免撤销一次却「什么都没撤掉」。
    if (draft.kind === 'rect') {
      const r = normalizeRect(draft.x0, draft.y0, draft.x1, draft.y1);
      if (r.w < 1 || r.h < 1) return;
    }
    if (draft.kind === 'arrow' && draft.x0 === draft.x1 && draft.y0 === draft.y1) return;
    if ((draft.kind === 'pen' || draft.kind === 'mosaic') && draft.points.length < 2) {
      // 单击也应留下一个点：画笔补一个微位移点，马赛克保留单块。
      if (draft.kind === 'pen') draft.points.push([draft.points[0][0] + 0.01, draft.points[0][1] + 0.01]);
    }
    commitShape(draft);
  };

  const submitText = () => {
    if (!textInput) return;
    const value = textInput.value.trim();
    if (value) {
      commitShape({ kind: 'text', x: textInput.x, y: textInput.y, text: value, color, fontSize: TEXT_FONT_SIZE });
    }
    setTextInput(null);
  };

  const undo = () => setUndoIndex((i) => clampUndoIndex(i - 1, shapes.length));
  const redo = () => setUndoIndex((i) => clampUndoIndex(i + 1, shapes.length));

  const finish = async (deliver: CaptureDeliver) => {
    if (committing) return;
    setCommitting(true);
    try {
      // 导出走独立离屏 canvas：原图 + 已生效标注 + 尚未提交的文字，一次性合成。
      // 不依赖 React 已把最新 state 画到可见画布，避免「最后一段文字没进图」。
      const extras: Shape[] = [];
      const pendingText = textInput?.value.trim();
      if (textInput && pendingText) {
        extras.push({
          kind: 'text',
          x: textInput.x,
          y: textInput.y,
          text: pendingText,
          color,
          fontSize: TEXT_FONT_SIZE,
        });
      }
      const canvas = document.createElement('canvas');
      canvas.width = width;
      canvas.height = height;
      const ctx = canvas.getContext('2d');
      if (!ctx) throw new Error('err.capture.edit_invalid_image');
      ctx.drawImage(image, 0, 0, width, height);
      drawShapes(ctx, extras.length > 0 ? [...visibleShapes, ...extras] : visibleShapes, sourceRef.current);
      const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'));
      if (!blob) throw new Error('err.capture.edit_invalid_image');
      const bytes = new Uint8Array(await blob.arrayBuffer());
      await onCommit(bytesToBase64(bytes), deliver);
    } catch (e) {
      notify(backendError(e), 'error');
      setCommitting(false);
    }
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    // 编辑器是模态层：阻断冒泡，避免全局快捷键（切页签、终端输入）被触发。
    e.stopPropagation();
    if (e.key === 'Escape') {
      e.preventDefault();
      if (textInput) {
        setTextInput(null);
        return;
      }
      onCancel();
      return;
    }
    if (e.key === 'Enter') {
      if (textInput) return; // 文字输入框自己处理 Enter
      e.preventDefault();
      // Enter 等同主按钮「添加到输入框」。
      void finish('attach');
      return;
    }
    const ctrl = e.ctrlKey || e.metaKey;
    if (!ctrl) return;
    const key = e.key.toLowerCase();
    if (key === 'z') {
      e.preventDefault();
      if (e.shiftKey) redo();
      else undo();
      return;
    }
    if (key === 'y') {
      e.preventDefault();
      redo();
    }
  };

  const tools: { kind: ToolKind; icon: typeof Square; label: string; testId: string }[] = [
    { kind: 'rect', icon: Square, label: t('ui.capture.editor.rect'), testId: 'capture-tool-rect' },
    { kind: 'arrow', icon: ArrowUpRight, label: t('ui.capture.editor.arrow'), testId: 'capture-tool-arrow' },
    { kind: 'pen', icon: Pencil, label: t('ui.capture.editor.pen'), testId: 'capture-tool-pen' },
    { kind: 'text', icon: Type, label: t('ui.capture.editor.text'), testId: 'capture-tool-text' },
    { kind: 'mosaic', icon: Grid3X3, label: t('ui.capture.editor.mosaic'), testId: 'capture-tool-mosaic' },
  ];

  return (
    <div
      ref={rootRef}
      data-testid="capture-editor"
      tabIndex={-1}
      role="dialog"
      aria-modal="true"
      aria-label={t('ui.capture.editor.title')}
      className="fixed inset-0 z-[60] flex flex-col bg-[#0f1115] outline-none"
      onKeyDown={onKeyDown}
    >
      {onResize && <WindowResizeGrips onResize={onResize} />}
      <div
        data-testid="capture-editor-toolbar"
        className="kshell-drag flex h-11 shrink-0 flex-nowrap items-center justify-center gap-1.5 overflow-hidden border-b border-white/10 bg-black/50 px-3"
      >
        {tools.map((item) => {
          const Icon = item.icon;
          return (
            <button
              key={item.kind}
              type="button"
              data-testid={item.testId}
              title={item.label}
              aria-label={item.label}
              aria-pressed={tool === item.kind}
              disabled={committing}
              onClick={() => setTool(item.kind)}
              className={cn(
                'kshell-no-drag rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white',
                tool === item.kind && 'bg-white/20 text-white',
              )}
            >
              <Icon size={16} />
            </button>
          );
        })}
        <span className="mx-1 h-5 w-px bg-white/20" aria-hidden />
        {COLORS.map((c) => (
          <button
            key={c}
            type="button"
            data-testid={`capture-color-${c.slice(1)}`}
            title={t('ui.capture.editor.color')}
            aria-label={t('ui.capture.editor.color')}
            aria-pressed={color === c}
            onClick={() => setColor(c)}
            className={cn('kshell-no-drag h-5 w-5 rounded-full border border-white/40', color === c && 'ring-2 ring-white')}
            style={{ backgroundColor: c }}
          />
        ))}
        <span className="mx-1 h-5 w-px bg-white/20" aria-hidden />
        {LINE_WIDTHS.map((w, i) => (
          <button
            key={w}
            type="button"
            data-testid={`capture-width-${i}`}
            title={t(`ui.capture.editor.width_${i === 0 ? 'thin' : i === 1 ? 'medium' : 'thick'}`)}
            aria-label={t(`ui.capture.editor.width_${i === 0 ? 'thin' : i === 1 ? 'medium' : 'thick'}`)}
            aria-pressed={lineWidth === w}
            onClick={() => setLineWidth(w)}
            className={cn('kshell-no-drag flex h-6 w-6 items-center justify-center rounded hover:bg-white/10', lineWidth === w && 'bg-white/20')}
          >
            <span className="block rounded-full bg-white" style={{ width: 4 + i * 4, height: 4 + i * 4 }} />
          </button>
        ))}
        <span className="mx-1 h-5 w-px bg-white/20" aria-hidden />
        <button
          type="button"
          data-testid="capture-undo"
          title={`${t('ui.capture.editor.undo')} (Ctrl+Z)`}
          aria-label={t('ui.capture.editor.undo')}
          disabled={undoIndex === 0}
          onClick={undo}
          className="kshell-no-drag rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-30"
        >
          <Undo2 size={16} />
        </button>
        <button
          type="button"
          data-testid="capture-redo"
          title={`${t('ui.capture.editor.redo')} (Ctrl+Y)`}
          aria-label={t('ui.capture.editor.redo')}
          disabled={undoIndex >= shapes.length}
          onClick={redo}
          className="kshell-no-drag rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-30"
        >
          <Redo2 size={16} />
        </button>
      </div>

      <div ref={stageRef} className="flex min-h-0 flex-1 items-center justify-center overflow-hidden p-4">
        <div className="relative shadow-2xl" style={{ width: width * scale, height: height * scale }}>
          <canvas
            ref={baseRef}
            width={width}
            height={height}
            data-testid="capture-base-canvas"
            className="block h-full w-full select-none"
          />
          <canvas
            ref={overlayRef}
            width={width}
            height={height}
            data-testid="capture-overlay-canvas"
            className={cn(
              'absolute inset-0 block h-full w-full touch-none select-none',
              tool === 'text' ? 'cursor-text' : 'cursor-crosshair',
            )}
            onPointerDown={onPointerDown}
            onPointerMove={onPointerMove}
            onPointerUp={finishStroke}
            onPointerCancel={finishStroke}
          />
          {textInput && (
            <input
              data-testid="capture-text-input"
              autoFocus
              value={textInput.value}
              placeholder={t('ui.capture.editor.text_placeholder')}
              onChange={(e) => setTextInput((prev) => (prev ? { ...prev, value: e.target.value } : prev))}
              onKeyDown={(e) => {
                e.stopPropagation();
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  submitText();
                } else if (e.key === 'Escape') {
                  e.preventDefault();
                  setTextInput(null);
                }
              }}
              onBlur={submitText}
              className="absolute rounded border border-white/40 bg-black/50 px-1 text-white outline-none"
              style={{
                left: textInput.x * scale,
                top: textInput.y * scale,
                fontSize: Math.max(12, TEXT_FONT_SIZE * scale),
                color,
              }}
            />
          )}
        </div>
      </div>

      <div
        data-testid="capture-editor-actions"
        className="kshell-drag flex h-10 shrink-0 items-center justify-between gap-2 border-t border-white/10 bg-black/50 px-3"
      >
        <span data-testid="capture-editor-size" className="shrink-0 text-[11px] tabular-nums text-white/40">
          {width} × {height}
        </span>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            data-testid="capture-editor-cancel"
            onClick={onCancel}
            disabled={committing}
            className="kshell-no-drag flex items-center gap-1 rounded px-2 py-1 text-sm text-white/80 hover:bg-white/10 hover:text-white"
          >
            <X size={14} />
            {t('ui.capture.editor.cancel')}
          </button>
          <button
            type="button"
            data-testid="capture-editor-copy"
            onClick={() => void finish('copy')}
            disabled={committing}
            className="kshell-no-drag flex items-center gap-1 rounded border border-white/20 px-2 py-1 text-sm text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-60"
          >
            <Copy size={14} />
            {t('ui.capture.editor.copy')}
          </button>
          <button
            type="button"
            data-testid="capture-editor-done"
            onClick={() => void finish('attach')}
            disabled={committing}
            className="kshell-no-drag flex items-center gap-1 rounded bg-primary px-3 py-1 text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-60"
          >
            <Check size={14} />
            {t('ui.capture.editor.attach')}
          </button>
        </div>
      </div>
    </div>
  );
}
