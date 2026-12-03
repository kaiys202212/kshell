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
  drawShapes,
  hitTextShape,
  normalizeRect,
  textFont,
  textShapeBounds,
  type Shape,
  type TextShape,
  type ToolKind,
} from '../lib/captureAnnotate';
import {
  HANDLE_IDS,
  cssToSnapshot,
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
  mode: 'new' | 'move' | 'resize' | 'draw' | 'shape';
  startX: number;
  startY: number;
  origin: Sel | null;
  handle: HandleId | null;
  base: Sel | null;
  /** mode='shape'：被拖动的文字下标与拖动起始形状。 */
  index?: number;
  shape?: TextShape;
  moved?: boolean;
}

/** 空形状表：历史为空时复用同一引用，避免 memo 失效。 */
const EMPTY_SHAPES: Shape[] = [];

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
  // 快照式历史：每次提交/拖动/编辑/删除都压入完整形状表，撤销重做只移动游标。
  // 旧实现用「shapes + 前缀下标」，只能表达追加，移动/删除后撤销会丢形状。
  const [history, setHistory] = useState<Shape[][]>([EMPTY_SHAPES]);
  const [historyIndex, setHistoryIndex] = useState(0);
  const [selectedShape, setSelectedShape] = useState<number | null>(null);
  const [dragShape, setDragShape] = useState<{ index: number; shape: TextShape } | null>(null);
  const [textInput, setTextInput] = useState<{
    x: number;
    y: number;
    value: string;
    /** 非空表示正在编辑已有文字；null 表示新增。 */
    editIndex: number | null;
    /** 输入会话 id：用于聚焦与防止 blur/pointerdown 重复提交。 */
    session: number;
  } | null>(null);
  const [committing, setCommitting] = useState(false);
  const [toolbarSize, setToolbarSize] = useState({ width: 0, height: 0 });
  const textInputRef = useRef<HTMLInputElement>(null);
  const textSelectAllRef = useRef(false);
  const composingRef = useRef(false);
  const textSeqRef = useRef(0);
  const lastSubmittedRef = useRef(0);
  const dragShapeRef = useRef<{ index: number; shape: TextShape } | null>(null);
  const measureCtxRef = useRef<CanvasRenderingContext2D | null>(null);

  const shapes = history[historyIndex] ?? EMPTY_SHAPES;
  const visibleShapes = useMemo(() => {
    if (!dragShape) return shapes;
    return shapes.map((s, i) => (i === dragShape.index ? dragShape.shape : s));
  }, [shapes, dragShape]);
  const canUndo = historyIndex > 0;
  const canRedo = historyIndex < history.length - 1;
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

  // 输入框关闭后把焦点还给浮层根节点：文字提交/取消后焦点会掉到 body，
  // 而点文字/拖文字时 pointerdown 已 preventDefault（浏览器不再自动聚焦根节点），
  // 不补这一下 Delete/方向键等快捷键会全部失效。
  const textOpen = textInput !== null;
  useEffect(() => {
    if (!textOpen) rootRef.current?.focus({ preventScroll: true });
  }, [textOpen]);

  const cssSel = sel ? toCssRect(sel, bounds, view) : null;

  // 输入框只在打开时聚焦：每次新开一个输入会话 session++，布局完成后显式 focus。
  // 不能依赖 autoFocus——浏览器对触发它的同一次 mousedown 仍会执行默认聚焦，
  // 把焦点从 input 抢到浮层根节点，随后 onBlur 直接提交空文本并卸载输入框。
  useLayoutEffect(() => {
    const el = textInputRef.current;
    if (!el) return;
    el.focus();
    if (textSelectAllRef.current) {
      el.select();
    } else {
      const end = el.value.length;
      el.setSelectionRange(end, end);
    }
  }, [textInput?.session]);

  // 文字宽度按真实字体测量（与 drawShape 共用 textFont），缺失 canvas 时按字符数估算。
  const measureTextSize = useCallback((text: string, fontSize: number) => {
    try {
      const ctx = measureCtxRef.current ?? (measureCtxRef.current = document.createElement('canvas').getContext('2d'));
      if (ctx) {
        ctx.font = textFont(fontSize);
        const width = Number(ctx.measureText(text)?.width);
        if (Number.isFinite(width) && width > 0) {
          return { w: Math.ceil(width) + 4, h: Math.round(fontSize * 1.25) };
        }
      }
    } catch {
      // 测试环境 / 无 canvas：走下面的估算。
    }
    return { w: Math.max(fontSize, Math.ceil(text.length * fontSize * 0.6)), h: Math.round(fontSize * 1.25) };
  }, []);

  // 从后往前命中文字（后画的在上层）；返回 visibleShapes 下标。
  const hitTextAt = useCallback(
    (x: number, y: number): number | null => {
      for (let i = visibleShapes.length - 1; i >= 0; i--) {
        const shape = visibleShapes[i];
        if (shape.kind === 'text' && hitTextShape(shape, x, y)) return i;
      }
      return null;
    },
    [visibleShapes],
  );

  const pushShapes = useCallback(
    (next: Shape[]) => {
      setHistory((prev) => [...prev.slice(0, historyIndex + 1), next]);
      setHistoryIndex((i) => i + 1);
      setSelectedShape(null);
    },
    [historyIndex],
  );

  const chooseTool = (kind: Tool) => {
    setTool(kind);
    setSelectedShape(null);
    dragShapeRef.current = null;
    setDragShape(null);
  };

  const openTextInput = (next: { x: number; y: number; value: string; editIndex: number | null }, selectAll: boolean) => {
    textSelectAllRef.current = selectAll;
    textSeqRef.current += 1;
    setTextInput({ ...next, session: textSeqRef.current });
  };

  const openTextEditor = (index: number) => {
    const shape = visibleShapes[index];
    if (!shape || shape.kind !== 'text') return;
    setSelectedShape(index);
    setColor(shape.color);
    openTextInput({ x: shape.x, y: shape.y, value: shape.text, editIndex: index }, true);
  };

  const toSnapshot = useCallback(
    (clientX: number, clientY: number) => {
      // 每次指针事件都现场测量渲染盒：窗口预热后被移入屏幕、DPI/视口变化后，
      // 挂载期测得的 view 可能已过期，用它换算会让选区错位。
      // 底图 canvas 与浮层根节点同尺寸（inset-0 + h-full/w-full），优先用 canvas。
      const box = (baseRef.current ?? rootRef.current)?.getBoundingClientRect();
      return cssToSnapshot(
        clientX,
        clientY,
        {
          left: box?.left ?? 0,
          top: box?.top ?? 0,
          width: box?.width || view.width || width,
          height: box?.height || view.height || height,
        },
        bounds,
      );
    },
    [bounds, width, height, view.width, view.height],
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
      pushShapes([...visibleShapes, shape]);
    },
    [pushShapes, visibleShapes],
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
    // 输入框自身的 pointerdown 已 stopPropagation，点输入框内部不会走到这里。
    if (textInput) submitText();

    // 1) 已有选区：先判控制点，再判文字/选区内部。
    if (sel) {
      const tol = HANDLE_TOL / Math.max(kx, 0.0001);
      const handle = hitHandle(sel, p.x, p.y, tol);
      if (handle) {
        setSelectedShape(null);
        e.currentTarget.setPointerCapture?.(e.pointerId);
        dragRef.current = { mode: 'resize', startX: p.x, startY: p.y, origin: sel, handle, base: sel };
        return;
      }
      if (tool === 'text') {
        const hit = hitTextAt(p.x, p.y);
        if (hit !== null) {
          // 文字工具点已有文字 = 编辑。
          e.preventDefault();
          openTextEditor(hit);
          return;
        }
        if (insideSel(sel, p.x, p.y)) {
          // 关键：阻止同一次点击的 mousedown 默认聚焦把焦点从刚挂载的 input
          // 抢到浮层根节点（tabIndex=-1），否则 input 立刻 blur → 空值提交并消失。
          e.preventDefault();
          openTextInput({ x: p.x, y: p.y, value: '', editIndex: null }, false);
          return;
        }
      }
      if (tool === 'select') {
        const hit = hitTextAt(p.x, p.y);
        const hitShape = hit !== null ? visibleShapes[hit] : null;
        if (hit !== null && hitShape?.kind === 'text') {
          // 选择工具拖动文字标注：先选中，拖动过程只更新预览，松手才入历史。
          e.preventDefault();
          e.currentTarget.setPointerCapture?.(e.pointerId);
          setSelectedShape(hit);
          dragRef.current = {
            mode: 'shape',
            startX: p.x,
            startY: p.y,
            origin: null,
            handle: null,
            base: sel,
            index: hit,
            shape: hitShape,
            moved: false,
          };
          return;
        }
        if (insideSel(sel, p.x, p.y)) {
          setSelectedShape(null);
          e.currentTarget.setPointerCapture?.(e.pointerId);
          dragRef.current = { mode: 'move', startX: p.x, startY: p.y, origin: sel, handle: null, base: sel };
          return;
        }
      }
      if (tool !== 'select' && tool !== 'text' && insideSel(sel, p.x, p.y)) {
        // 标注工具 + 落在选区内：开始绘制。
        setSelectedShape(null);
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
    setSelectedShape(null);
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
    if (drag.mode === 'shape' && drag.shape && drag.index !== undefined) {
      const b = textShapeBounds(drag.shape);
      const rawX = drag.shape.x + (p.x - drag.startX);
      const rawY = drag.shape.y + (p.y - drag.startY);
      // 文字要留在选区内：导出只裁剪选区，拖出去就看不见了。
      const minX = sel?.x ?? 0;
      const minY = sel?.y ?? 0;
      const maxX = sel ? Math.max(minX, sel.x + sel.w - b.w) : Math.max(0, width - b.w);
      const maxY = sel ? Math.max(minY, sel.y + sel.h - b.h) : Math.max(0, height - b.h);
      const x = Math.min(Math.max(minX, rawX), maxX);
      const y = Math.min(Math.max(minY, rawY), maxY);
      if (x !== drag.shape.x || y !== drag.shape.y) drag.moved = true;
      const next = { index: drag.index, shape: { ...drag.shape, x, y } };
      dragShapeRef.current = next;
      setDragShape(next);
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
    if (drag.mode === 'shape') {
      const preview = dragShapeRef.current;
      dragShapeRef.current = null;
      setDragShape(null);
      dragRef.current = null;
      // 只有真的移动过才入历史；单纯点一下文字只是选中。
      if (preview && drag.moved) {
        const base = history[historyIndex] ?? EMPTY_SHAPES;
        pushShapes(base.map((s, i) => (i === preview.index ? preview.shape : s)));
        setSelectedShape(preview.index);
      }
      return;
    }
    dragRef.current = null;
  };

  const submitText = () => {
    if (!textInput) return;
    // pointerdown 提交后 input 卸载时可能再触发一次 blur：同一会话只提交一次。
    if (lastSubmittedRef.current === textInput.session) return;
    lastSubmittedRef.current = textInput.session;
    const value = textInput.value.trim();
    const base = history[historyIndex] ?? EMPTY_SHAPES;
    if (textInput.editIndex !== null) {
      const original = base[textInput.editIndex];
      const next = base.filter((_, i) => i !== textInput.editIndex);
      if (value) {
        const size = measureTextSize(value, TEXT_FONT_SIZE);
        next.splice(Math.min(textInput.editIndex, next.length), 0, {
          kind: 'text',
          x: textInput.x,
          y: textInput.y,
          text: value,
          color: original?.kind === 'text' ? original.color : color,
          fontSize: TEXT_FONT_SIZE,
          ...size,
        });
      }
      pushShapes(next);
    } else if (value) {
      const size = measureTextSize(value, TEXT_FONT_SIZE);
      pushShapes([
        ...base,
        { kind: 'text', x: textInput.x, y: textInput.y, text: value, color, fontSize: TEXT_FONT_SIZE, ...size },
      ]);
    }
    setTextInput(null);
  };

  const undo = () => {
    setHistoryIndex((i) => Math.max(0, i - 1));
    setSelectedShape(null);
  };
  const redo = () => {
    setHistoryIndex((i) => Math.min(history.length - 1, i + 1));
    setSelectedShape(null);
  };

  const finish = async (deliver: CaptureDeliver) => {
    if (committing || !isUsable(sel)) return;
    setCommitting(true);
    try {
      // 离屏合成：裁剪选区 + 重放标注（含未提交/正在编辑的文字），与所见一致。
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(sel.w);
      canvas.height = Math.round(sel.h);
      const ctx = canvas.getContext('2d');
      if (!ctx) throw new Error('err.capture.edit_invalid_image');
      ctx.drawImage(image, sel.x, sel.y, sel.w, sel.h, 0, 0, canvas.width, canvas.height);
      ctx.translate(-sel.x, -sel.y);
      let exportShapes: Shape[] = visibleShapes;
      const pendingText = textInput?.value.trim();
      if (textInput && textInput.editIndex !== null) {
        // 编辑中的文字：替换原形状；清空则从导出图里删掉。
        const original = visibleShapes[textInput.editIndex];
        const next = visibleShapes.filter((_, i) => i !== textInput.editIndex);
        if (pendingText) {
          const size = measureTextSize(pendingText, TEXT_FONT_SIZE);
          next.splice(Math.min(textInput.editIndex, next.length), 0, {
            kind: 'text',
            x: textInput.x,
            y: textInput.y,
            text: pendingText,
            color: original?.kind === 'text' ? original.color : color,
            fontSize: TEXT_FONT_SIZE,
            ...size,
          });
        }
        exportShapes = next;
      } else if (textInput && pendingText) {
        const size = measureTextSize(pendingText, TEXT_FONT_SIZE);
        exportShapes = [
          ...visibleShapes,
          {
            kind: 'text',
            x: textInput.x,
            y: textInput.y,
            text: pendingText,
            color,
            fontSize: TEXT_FONT_SIZE,
            ...size,
          },
        ];
      }
      drawShapes(ctx, exportShapes);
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
      if (selectedShape !== null) {
        setSelectedShape(null);
        return;
      }
      onCancel();
      return;
    }
    if (textInput) return; // 输入框自己处理 Enter/Esc
    if ((e.key === 'Delete' || e.key === 'Backspace') && selectedShape !== null) {
      e.preventDefault();
      const base = history[historyIndex] ?? EMPTY_SHAPES;
      if (base[selectedShape]?.kind === 'text') {
        pushShapes(base.filter((_, i) => i !== selectedShape));
      }
      return;
    }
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
    if (sel && !textInput && selectedShape === null) {
      const next = nudgeSel(sel, e.key, e.shiftKey, bounds);
      if (next) {
        e.preventDefault();
        setSel(next);
      }
    }
  };

  const onDoubleClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (committing || textInput) return;
    const p = toSnapshot(e.clientX, e.clientY);
    const hit = hitTextAt(p.x, p.y);
    if (hit !== null) {
      e.preventDefault();
      openTextEditor(hit);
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
      onDoubleClick={onDoubleClick}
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

      {/* 选中文字的虚线框：拖动时跟着预览形状走。 */}
      {selectedShape !== null &&
        (() => {
          const shape = visibleShapes[selectedShape];
          if (!shape || shape.kind !== 'text') return null;
          const b = textShapeBounds(shape);
          return (
            <span
              data-testid="capture-overlay-text-frame"
              className="pointer-events-none absolute border border-dashed border-[#22d3ee]"
              style={{ left: b.x * kx, top: b.y * ky, width: b.w * kx, height: b.h * ky }}
            />
          );
        })()}

      {textInput && (
        <input
          ref={textInputRef}
          data-testid="capture-overlay-text-input"
          value={textInput.value}
          placeholder={t('ui.capture.overlay.text_placeholder')}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setTextInput((prev) => (prev ? { ...prev, value: e.target.value } : prev))}
          // 点输入框内部是移动光标/选词，不能冒泡到根节点（根节点会先提交文字）。
          onPointerDown={(e) => e.stopPropagation()}
          onDoubleClick={(e) => e.stopPropagation()}
          onContextMenu={(e) => e.stopPropagation()}
          onCompositionStart={() => {
            composingRef.current = true;
          }}
          onCompositionEnd={() => {
            composingRef.current = false;
          }}
          onKeyDown={(e) => {
            e.stopPropagation();
            // 中文输入法选词回车：isComposing / keyCode 229 期间交给 IME，不能提交文字。
            const composing = composingRef.current || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229;
            if (e.key === 'Enter') {
              if (composing) return;
              e.preventDefault();
              submitText();
            } else if (e.key === 'Escape') {
              if (composing) return;
              e.preventDefault();
              setTextInput(null);
            }
          }}
          onBlur={submitText}
          className="absolute cursor-text select-text rounded border border-white/40 bg-black/50 px-1 text-white outline-none"
          style={{
            left: textInput.x * kx,
            top: textInput.y * ky,
            minWidth: 96,
            fontSize: Math.max(12, TEXT_FONT_SIZE * kx),
            fontFamily: 'system-ui, -apple-system, "Segoe UI", sans-serif',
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
          // 阻止按钮抢走文字输入框的焦点：改颜色/线宽时不应触发 input 的 blur 提交。
          onMouseDown={(e) => e.preventDefault()}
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
                onClick={() => chooseTool(item.kind)}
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
            disabled={!canUndo}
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
            disabled={!canRedo}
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

