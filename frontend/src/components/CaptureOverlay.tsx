// CaptureOverlay：微信截图风格的整屏浮层。
//
// 快照 PNG 由宿主经 <img> 铺满窗口（后台已抓帧，浮层本身不在图内），这里只负责：
//   1. 遮罩 + 选区框 + 8 个控制点（拖拽新建 / 移动 / 缩放 / 方向键微调）；
//   2. 选区内的标注（矩形 / 箭头 / 画笔 / 文字，撤销重做）；
//   3. 浮动工具条与快捷键；确认时才离屏合成「选区裁剪 + 标注」并交给宿主提交。
//
// 坐标：state 里一律是快照物理像素；渲染按 view/snapshot 实测比例换算成 CSS。
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowUpRight,
  Check,
  Copy,
  Pencil,
  Redo2,
  Save,
  Square,
  Type,
  Undo2,
  X,
  MousePointer2,
} from 'lucide-react';
import { bytesToBase64 } from '../lib/base64';
import {
  appendPoint,
  clampUndoIndex,
  drawShapes,
  normalizeRect,
  type Shape,
  type ToolKind,
} from '../lib/captureAnnotate';
import {
  HANDLE_IDS,
  handleCenter,
  hitHandle,
  insideSel,
  isUsable,
  moveSel,
  nudgeSel,
  placeToolbar,
  resizeSel,
  selFromDrag,
  toCssRect,
  type HandleId,
  type Sel,
} from '../lib/captureOverlay';
import type { CaptureDeliver } from '../lib/captureOverlay';
import { backendError } from '../lib/errors';
import { useAppStore } from '../state/store';
import { cn } from '../lib/cn';

const COLORS = ['#ef4444', '#f59e0b', '#22c55e', '#3b82f6', '#ffffff', '#111827'];
const LINE_WIDTHS = [2, 4, 8];
const TEXT_FONT_SIZE = 28;
/** 控制点视觉半径（CSS 像素）。 */
const HANDLE_RADIUS = 5;
/** 控制点命中容差（CSS 像素）。 */
const HANDLE_TOL = 9;

type Tool = 'select' | ToolKind;

interface CaptureOverlayProps {
  width: number;
  height: number;
  /** 快照图片（已解码，铺满窗口）。 */
  image: CanvasImageSource;
  onCommit: (pngBase64: string, deliver: CaptureDeliver) => Promise<void>;
  onCancel: () => void;
}

interface DragState {
  mode: 'new' | 'move' | 'resize' | 'draw';
  startX: number;
  startY: number;
  origin: Sel | null;
  handle: HandleId | null;
  base: Sel | null;
}

export default function CaptureOverlay({ width, height, image, onCommit, onCancel }: CaptureOverlayProps) {
  const { t } = useTranslation();
  const notify = useAppStore((s) => s.notify);
  const rootRef = useRef<HTMLDivElement>(null);
  const baseRef = useRef<HTMLCanvasElement>(null);
  const shapeRef = useRef<HTMLCanvasElement>(null);
  const sourceRef = useRef<ImageData | null>(null);
  const draftRef = useRef<Shape | null>(null);
  const dragRef = useRef<DragState | null>(null);

  const [view, setView] = useState({ width, height });
  const [sel, setSel] = useState<Sel | null>(null);
  const [tool, setTool] = useState<Tool>('select');
  const [color, setColor] = useState(COLORS[0]);
  const [lineWidth, setLineWidth] = useState(LINE_WIDTHS[1]);
  const [shapes, setShapes] = useState<Shape[]>([]);
  const [undoIndex, setUndoIndex] = useState(0);
  const [textInput, setTextInput] = useState<{ x: number; y: number; value: string } | null>(null);
  const [committing, setCommitting] = useState(false);
  const [toolbarSize, setToolbarSize] = useState({ width: 0, height: 0 });

  const visibleShapes = useMemo(() => shapes.slice(0, undoIndex), [shapes, undoIndex]);
  // 视口 / 快照比例：指针与渲染都经它换算（x、y 可能不等比）。
  const kx = width > 0 ? view.width / width : 1;
  const ky = height > 0 ? view.height / height : 1;
  const bounds = useMemo(() => ({ width, height }), [width, height]);

  // 快照铺满窗口：读一次源像素供导出与预览重放（标注是矢量，导出时再画）。
  useEffect(() => {
    const c = document.createElement('canvas');
    c.width = width;
    c.height = height;
    const ctx = c.getContext('2d');
    if (!ctx) return;
    ctx.drawImage(image, 0, 0, width, height);
    try {
      sourceRef.current = ctx.getImageData(0, 0, width, height);
    } catch {
      sourceRef.current = null;
    }
  }, [image, width, height]);

  // 底图：整屏快照（浮层是唯一的可见画面，遮罩/选区另外叠）。
  useEffect(() => {
    const ctx = baseRef.current?.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, width, height);
    ctx.drawImage(image, 0, 0, width, height);
  }, [image, width, height]);

  // 标注层：只画已生效形状（草稿层在指针事件里直接重绘，见 paintDraft）。
  useEffect(() => {
    const ctx = shapeRef.current?.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, width, height);
    drawShapes(ctx, visibleShapes);
  }, [visibleShapes, width, height]);

  const measureRef = useRef<() => void>(() => undefined);

  useLayoutEffect(() => {
    const measure = () => {
      const el = rootRef.current;
      // 优先 rect（与指针换算同一来源）；测试/未布局环境下回退窗口尺寸，避免退化成 0×0。
      const box = el?.getBoundingClientRect();
      const w = Math.round(box?.width || el?.clientWidth || window.innerWidth || width);
      const h = Math.round(box?.height || el?.clientHeight || window.innerHeight || height);
      setView((prev) => (prev.width === w && prev.height === h ? prev : { width: w, height: h }));
    };
    measureRef.current = measure;
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [width, height]);

  // 工具条尺寸变化时重新定位（首次渲染后测量）。
  useLayoutEffect(() => {
    const el = document.querySelector<HTMLElement>('[data-testid="capture-overlay-toolbar"]');
    if (!el) return;
    const next = { width: el.offsetWidth, height: el.offsetHeight };
    setToolbarSize((prev) => (prev.width === next.width && prev.height === next.height ? prev : next));
  }, [sel, view.width, view.height]);

  useEffect(() => {
    rootRef.current?.focus();
  }, []);

  const cssSel = sel ? toCssRect(sel, bounds, view) : null;

  const toSnapshot = useCallback(
    (clientX: number, clientY: number) => {
      const box = rootRef.current?.getBoundingClientRect();
      const left = box?.left ?? 0;
      const top = box?.top ?? 0;
      return {
        x: Math.min(width, Math.max(0, (clientX - left) * kx)),
        y: Math.min(height, Math.max(0, (clientY - top) * ky)),
      };
    },
    [kx, ky, width, height],
  );

  const paintDraft = useCallback(() => {
    const ctx = shapeRef.current?.getContext('2d');
    if (!ctx) return;
    ctx.clearRect(0, 0, width, height);
    drawShapes(ctx, visibleShapes);
    const draft = draftRef.current;
    if (draft) drawShapes(ctx, [draft]);
  }, [visibleShapes, width, height]);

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

  const finishStroke = useCallback(() => {
    const draft = draftRef.current;
    draftRef.current = null;
    const drag = dragRef.current;
    dragRef.current = null;
    if (!draft) {
      paintDraft();
      return;
    }
    if (draft.kind === 'rect') {
      const r = normalizeRect(draft.x0, draft.y0, draft.x1, draft.y1);
      if (r.w < 1 || r.h < 1) {
        paintDraft();
        return;
      }
    }
    if (draft.kind === 'arrow' && draft.x0 === draft.x1 && draft.y0 === draft.y1) {
      paintDraft();
      return;
    }
    if (draft.kind === 'pen' && draft.points.length < 2) {
      draft.points.push([draft.points[0][0] + 0.01, draft.points[0][1] + 0.01]);
    }
    commitShape(draft);
    if (!drag) paintDraft();
  }, [commitShape, paintDraft]);

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (committing) return;
    // 指针按下时重测一次视口：窗口刚显示/刚迁移 DPI 时挂载期的测量可能过期。
    measureRef.current();
    const p = toSnapshot(e.clientX, e.clientY);

    // 文字输入聚焦时先提交再处理新点击（避免文字丢失）。
    if (textInput) submitText();

    // 1) 已有选区：先判控制点，再判选区内部。
    if (sel) {
      const tol = HANDLE_TOL / Math.max(kx, 0.0001);
      const handle = hitHandle(sel, p.x, p.y, tol);
      if (handle) {
        e.currentTarget.setPointerCapture?.(e.pointerId);
        dragRef.current = { mode: 'resize', startX: p.x, startY: p.y, origin: sel, handle, base: sel };
        return;
      }
      if (insideSel(sel, p.x, p.y)) {
        if (tool === 'select') {
          e.currentTarget.setPointerCapture?.(e.pointerId);
          dragRef.current = { mode: 'move', startX: p.x, startY: p.y, origin: sel, handle: null, base: sel };
          return;
        }
        if (tool === 'text') {
          setTextInput({ x: p.x, y: p.y, value: '' });
          return;
        }
        // 标注工具 + 落在选区内：开始绘制。
        e.currentTarget.setPointerCapture?.(e.pointerId);
        dragRef.current = { mode: 'draw', startX: p.x, startY: p.y, origin: null, handle: null, base: sel };
        if (tool === 'pen') {
          draftRef.current = { kind: 'pen', points: [[p.x, p.y]], color, width: lineWidth };
        } else {
          draftRef.current = { kind: tool, x0: p.x, y0: p.y, x1: p.x, y1: p.y, color, width: lineWidth };
        }
        paintDraft();
        return;
      }
    }

    // 2) 无选区（或点击在选区外）：开始新选区。
    e.currentTarget.setPointerCapture?.(e.pointerId);
    dragRef.current = { mode: 'new', startX: p.x, startY: p.y, origin: sel, handle: null, base: sel };
    setSel({ x: p.x, y: p.y, w: 0, h: 0 });
  };

  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    if (!drag) return;
    const p = toSnapshot(e.clientX, e.clientY);

    if (drag.mode === 'new') {
      setSel(selFromDrag(drag.startX, drag.startY, p.x, p.y, bounds));
      return;
    }
    if (drag.mode === 'move' && drag.origin) {
      setSel(moveSel(drag.origin, p.x - drag.startX, p.y - drag.startY, bounds));
      return;
    }
    if (drag.mode === 'resize' && drag.base && drag.handle) {
      setSel(resizeSel(drag.base, drag.handle, p.x, p.y, bounds));
      return;
    }
    if (drag.mode === 'draw') {
      const draft = draftRef.current;
      if (!draft) return;
      if (draft.kind === 'pen') {
        if (!appendPoint(draft.points, p.x, p.y)) return;
      } else if (draft.kind === 'rect' || draft.kind === 'arrow') {
        draft.x1 = p.x;
        draft.y1 = p.y;
      }
      paintDraft();
    }
  };

  const onPointerUp = () => {
    const drag = dragRef.current;
    if (!drag) return;
    if (drag.mode === 'new') {
      dragRef.current = null;
      // 只是点了一下（没拖出可用尺寸）：不保留选区。
      setSel((prev) => (isUsable(prev) ? prev : null));
      return;
    }
    if (drag.mode === 'draw') {
      finishStroke();
      return;
    }
    dragRef.current = null;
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
    if (committing || !isUsable(sel)) return;
    setCommitting(true);
    try {
      // 离屏合成：裁剪选区 + 重放标注（含未提交的文字），与所见一致。
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(sel.w);
      canvas.height = Math.round(sel.h);
      const ctx = canvas.getContext('2d');
      if (!ctx) throw new Error('err.capture.edit_invalid_image');
      ctx.drawImage(image, sel.x, sel.y, sel.w, sel.h, 0, 0, canvas.width, canvas.height);
      ctx.translate(-sel.x, -sel.y);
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
      drawShapes(ctx, extras.length > 0 ? [...visibleShapes, ...extras] : visibleShapes);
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
    if (textInput) return; // 输入框自己处理 Enter/Esc
    if (e.key === 'Enter') {
      e.preventDefault();
      void finish('attach');
      return;
    }
    const ctrl = e.ctrlKey || e.metaKey;
    if (ctrl) {
      const key = e.key.toLowerCase();
      if (key === 'c') {
        e.preventDefault();
        void finish('copy');
        return;
      }
      if (key === 's') {
        e.preventDefault();
        void finish('save');
        return;
      }
      if (key === 'z') {
        e.preventDefault();
        if (e.shiftKey) redo();
        else undo();
        return;
      }
      if (key === 'y') {
        e.preventDefault();
        redo();
        return;
      }
      return;
    }
    if (sel && !textInput) {
      const next = nudgeSel(sel, e.key, e.shiftKey, bounds);
      if (next) {
        e.preventDefault();
        setSel(next);
      }
    }
  };

  const tools: { kind: Tool; icon: typeof Square; label: string; testId: string }[] = [
    { kind: 'select', icon: MousePointer2, label: t('ui.capture.overlay.select'), testId: 'capture-overlay-tool-select' },
    { kind: 'rect', icon: Square, label: t('ui.capture.overlay.rect'), testId: 'capture-overlay-tool-rect' },
    { kind: 'arrow', icon: ArrowUpRight, label: t('ui.capture.overlay.arrow'), testId: 'capture-overlay-tool-arrow' },
    { kind: 'pen', icon: Pencil, label: t('ui.capture.overlay.pen'), testId: 'capture-overlay-tool-pen' },
    { kind: 'text', icon: Type, label: t('ui.capture.overlay.text'), testId: 'capture-overlay-tool-text' },
  ];

  const toolbarPos = cssSel ? placeToolbar(cssSel, view, toolbarSize.width > 0 ? toolbarSize : { width: 420, height: 40 }) : null;
  const maskPath = cssSel
    ? `M0 0H${view.width}V${view.height}H0Z M${cssSel.x} ${cssSel.y}H${cssSel.x + cssSel.w}V${cssSel.y + cssSel.h}H${cssSel.x}Z`
    : `M0 0H${view.width}V${view.height}H0Z`;

  return (
    <div
      ref={rootRef}
      data-testid="capture-overlay"
      tabIndex={-1}
      role="dialog"
      aria-modal="true"
      aria-label={t('ui.capture.overlay.title')}
      className="fixed inset-0 z-[60] cursor-crosshair select-none outline-none"
      onKeyDown={onKeyDown}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerUp}
      onContextMenu={(e) => {
        e.preventDefault();
        if (!committing) onCancel();
      }}
    >
      <canvas ref={baseRef} width={width} height={height} className="absolute inset-0 h-full w-full" />
      <canvas ref={shapeRef} width={width} height={height} className="absolute inset-0 h-full w-full" />
      {/* 遮罩：整屏压暗，选区开洞（evenodd），并描一圈白边示意边界。 */}
      <svg data-testid="capture-overlay-mask" className="pointer-events-none absolute inset-0 h-full w-full">
        <path d={maskPath} fillRule="evenodd" fill="rgba(0,0,0,0.45)" />
        {cssSel && (
          <rect
            data-testid="capture-overlay-sel-frame"
            x={cssSel.x}
            y={cssSel.y}
            width={cssSel.w}
            height={cssSel.h}
            fill="none"
            stroke="#22d3ee"
            strokeWidth={1}
          />
        )}
      </svg>

      {/* 控制点：8 个小方块，仅在有选区时出现。 */}
      {cssSel &&
        HANDLE_IDS.map((id) => {
          const c = handleCenter(sel!, id);
          return (
            <span
              key={id}
              data-testid={`capture-overlay-handle-${id}`}
              className="pointer-events-none absolute rounded-sm border border-white/80 bg-[#22d3ee]"
              style={{
                left: c.x * kx - HANDLE_RADIUS,
                top: c.y * ky - HANDLE_RADIUS,
                width: HANDLE_RADIUS * 2,
                height: HANDLE_RADIUS * 2,
              }}
            />
          );
        })}

      {/* 尺寸提示：贴选区左上角外侧。 */}
      {sel && isUsable(sel) && (
        <span
          data-testid="capture-overlay-size"
          className="pointer-events-none absolute rounded bg-black/60 px-1.5 py-0.5 text-[11px] tabular-nums text-white/85"
          style={{ left: Math.max(4, sel.x * kx), top: Math.max(4, sel.y * ky - 22) }}
        >
          {Math.round(sel.w)} × {Math.round(sel.h)}
        </span>
      )}

      {textInput && (
        <input
          data-testid="capture-overlay-text-input"
          autoFocus
          value={textInput.value}
          placeholder={t('ui.capture.overlay.text_placeholder')}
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
            left: textInput.x * kx,
            top: textInput.y * ky,
            fontSize: Math.max(12, TEXT_FONT_SIZE * kx),
            color,
          }}
        />
      )}

      {/* 浮动工具条：跟随选区，下方优先；无选区时只提示操作方式。 */}
      {toolbarPos ? (
        <div
          data-testid="capture-overlay-toolbar"
          className="kshell-no-drag absolute flex flex-wrap items-center gap-1 rounded-lg border border-white/15 bg-black/70 px-2 py-1 shadow-xl"
          style={{ left: toolbarPos.x, top: toolbarPos.y }}
          onPointerDown={(e) => e.stopPropagation()}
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
                  'rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white',
                  tool === item.kind && 'bg-white/20 text-white',
                )}
              >
                <Icon size={15} />
              </button>
            );
          })}
          <span className="mx-0.5 h-5 w-px bg-white/20" aria-hidden />
          {COLORS.map((c) => (
            <button
              key={c}
              type="button"
              data-testid={`capture-overlay-color-${c.slice(1)}`}
              title={t('ui.capture.overlay.color')}
              aria-label={t('ui.capture.overlay.color')}
              aria-pressed={color === c}
              onClick={() => setColor(c)}
              className={cn('h-4 w-4 rounded-full border border-white/40', color === c && 'ring-2 ring-white')}
              style={{ backgroundColor: c }}
            />
          ))}
          <span className="mx-0.5 h-5 w-px bg-white/20" aria-hidden />
          {LINE_WIDTHS.map((w, i) => (
            <button
              key={w}
              type="button"
              data-testid={`capture-overlay-width-${i}`}
              title={t(`ui.capture.overlay.width_${i === 0 ? 'thin' : i === 1 ? 'medium' : 'thick'}`)}
              aria-label={t(`ui.capture.overlay.width_${i === 0 ? 'thin' : i === 1 ? 'medium' : 'thick'}`)}
              aria-pressed={lineWidth === w}
              onClick={() => setLineWidth(w)}
              className={cn('flex h-5 w-5 items-center justify-center rounded hover:bg-white/10', lineWidth === w && 'bg-white/20')}
            >
              <span className="block rounded-full bg-white" style={{ width: 3 + i * 3, height: 3 + i * 3 }} />
            </button>
          ))}
          <span className="mx-0.5 h-5 w-px bg-white/20" aria-hidden />
          <button
            type="button"
            data-testid="capture-overlay-undo"
            title={`${t('ui.capture.overlay.undo')} (Ctrl+Z)`}
            aria-label={t('ui.capture.overlay.undo')}
            disabled={undoIndex === 0}
            onClick={undo}
            className="rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-30"
          >
            <Undo2 size={15} />
          </button>
          <button
            type="button"
            data-testid="capture-overlay-redo"
            title={`${t('ui.capture.overlay.redo')} (Ctrl+Y)`}
            aria-label={t('ui.capture.overlay.redo')}
            disabled={undoIndex >= shapes.length}
            onClick={redo}
            className="rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-30"
          >
            <Redo2 size={15} />
          </button>
          <span className="mx-0.5 h-5 w-px bg-white/20" aria-hidden />
          <button
            type="button"
            data-testid="capture-overlay-close"
            title={`${t('ui.capture.overlay.cancel')} (Esc)`}
            aria-label={t('ui.capture.overlay.cancel')}
            onClick={onCancel}
            disabled={committing}
            className="rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white"
          >
            <X size={15} />
          </button>
          <button
            type="button"
            data-testid="capture-overlay-save"
            title={`${t('ui.capture.overlay.save')} (Ctrl+S)`}
            aria-label={t('ui.capture.overlay.save')}
            onClick={() => void finish('save')}
            disabled={committing || !isUsable(sel)}
            className="rounded p-1.5 text-white/80 hover:bg-white/10 hover:text-white disabled:opacity-30"
          >
            <Save size={15} />
          </button>
          <button
            type="button"
            data-testid="capture-overlay-copy"
            title={`${t('ui.capture.overlay.copy')} (Ctrl+C)`}
            aria-label={t('ui.capture.overlay.copy')}
            onClick={() => void finish('copy')}
            disabled={committing || !isUsable(sel)}
            className="rounded border border-white/20 px-2 py-1 text-white/85 hover:bg-white/10 hover:text-white disabled:opacity-40"
          >
            <Copy size={15} />
          </button>
          <button
            type="button"
            data-testid="capture-overlay-attach"
            title={`${t('ui.capture.overlay.attach')} (Enter)`}
            aria-label={t('ui.capture.overlay.attach')}
            onClick={() => void finish('attach')}
            disabled={committing || !isUsable(sel)}
            className="flex items-center gap-1 rounded bg-primary px-2 py-1 text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-40"
          >
            <Check size={14} />
            {t('ui.capture.overlay.attach_short')}
          </button>
        </div>
      ) : (
        <div
          data-testid="capture-overlay-hint"
          className="pointer-events-none absolute inset-x-0 top-6 flex justify-center"
        >
          <span className="rounded bg-black/60 px-3 py-1.5 text-sm text-white/85">{t('ui.capture.overlay.hint')}</span>
        </div>
      )}
    </div>
  );
}

