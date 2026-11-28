// 截图编辑器的纯逻辑层：形状模型、几何计算与重绘。
// 与 React 组件分离，便于在 jsdom 下用 stub context 单测（无真实 canvas）。
//
// 坐标系一律是「原图像素」：画布内部分辨率等于截图尺寸，显示层只做 CSS 缩放，
// 因此这里不需要关心 DPI / 缩放比。

export type ToolKind = 'rect' | 'arrow' | 'pen' | 'text' | 'mosaic';

export interface RectShape {
  kind: 'rect';
  x0: number;
  y0: number;
  x1: number;
  y1: number;
  color: string;
  width: number;
}

export interface ArrowShape {
  kind: 'arrow';
  x0: number;
  y0: number;
  x1: number;
  y1: number;
  color: string;
  width: number;
}

export interface PenShape {
  kind: 'pen';
  points: [number, number][];
  color: string;
  width: number;
}

export interface MosaicShape {
  kind: 'mosaic';
  points: [number, number][];
  block: number;
}

export interface TextShape {
  kind: 'text';
  x: number;
  y: number;
  text: string;
  color: string;
  fontSize: number;
}

export type Shape = RectShape | ArrowShape | PenShape | MosaicShape | TextShape;

/** 描边类形状（用于渲染上下文）。 */
interface StrokeCtx {
  lineWidth: number;
  lineCap: CanvasLineCap;
  lineJoin: CanvasLineJoin;
  strokeStyle: string | CanvasGradient | CanvasPattern;
  fillStyle: string | CanvasGradient | CanvasPattern;
  font: string;
  textBaseline: CanvasTextBaseline;
  beginPath(): void;
  moveTo(x: number, y: number): void;
  lineTo(x: number, y: number): void;
  stroke(): void;
  fill(): void;
  strokeRect(x: number, y: number, w: number, h: number): void;
  fillRect(x: number, y: number, w: number, h: number): void;
  fillText(text: string, x: number, y: number): void;
  save(): void;
  restore(): void;
  translate(x: number, y: number): void;
  rotate(angle: number): void;
  closePath(): void;
}

/** 把起止点归一化为非负宽高的矩形（拖拽方向任意）。 */
export function normalizeRect(x0: number, y0: number, x1: number, y1: number) {
  const x = Math.min(x0, x1);
  const y = Math.min(y0, y1);
  return { x, y, w: Math.abs(x1 - x0), h: Math.abs(y1 - y0) };
}

/** 箭头头部三点：端点向两侧张开，长度随笔宽增长，避免细箭头看不见。 */
export function arrowHeadPoints(x0: number, y0: number, x1: number, y1: number, width: number): [number, number][] {
  const dx = x1 - x0;
  const dy = y1 - y0;
  const len = Math.hypot(dx, dy);
  if (len < 0.001) return [];
  const size = Math.max(10, width * 4.5);
  const angle = Math.atan2(dy, dx);
  const spread = Math.PI / 7;
  return [
    [x1 - size * Math.cos(angle - spread), y1 - size * Math.sin(angle - spread)],
    [x1, y1],
    [x1 - size * Math.cos(angle + spread), y1 - size * Math.sin(angle + spread)],
  ];
}

/**
 * 追加一个笔刷点：与上一个点距离小于 minDist 时丢弃（避免点数组爆炸），
 * 返回是否真的追加。
 */
export function appendPoint(points: [number, number][], x: number, y: number, minDist = 2): boolean {
  const last = points[points.length - 1];
  if (last && Math.hypot(x - last[0], y - last[1]) < minDist) return false;
  points.push([x, y]);
  return true;
}

/** 落点覆盖的马赛克块左上角坐标（去重、夹紧画布内），键为 "x,y"。 */
export function mosaicBlockKeys(points: [number, number][], block: number, width: number, height: number): string[] {
  if (block <= 0) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const [px, py] of points) {
    const bx = Math.floor(px / block) * block;
    const by = Math.floor(py / block) * block;
    if (bx < 0 || by < 0 || bx >= width || by >= height) continue;
    const key = `${bx},${by}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(key);
  }
  return out;
}

/** 绘制单个非马赛克形状。 */
export function drawShape(ctx: StrokeCtx, shape: Shape): void {
  switch (shape.kind) {
    case 'rect': {
      const r = normalizeRect(shape.x0, shape.y0, shape.x1, shape.y1);
      if (r.w < 1 || r.h < 1) return;
      ctx.lineWidth = shape.width;
      ctx.strokeStyle = shape.color;
      ctx.strokeRect(r.x, r.y, r.w, r.h);
      return;
    }
    case 'arrow': {
      if (shape.x0 === shape.x1 && shape.y0 === shape.y1) return;
      ctx.lineWidth = shape.width;
      ctx.lineCap = 'round';
      ctx.strokeStyle = shape.color;
      ctx.fillStyle = shape.color;
      ctx.beginPath();
      ctx.moveTo(shape.x0, shape.y0);
      ctx.lineTo(shape.x1, shape.y1);
      ctx.stroke();
      const head = arrowHeadPoints(shape.x0, shape.y0, shape.x1, shape.y1, shape.width);
      if (head.length === 3) {
        ctx.beginPath();
        ctx.moveTo(head[0][0], head[0][1]);
        ctx.lineTo(head[1][0], head[1][1]);
        ctx.lineTo(head[2][0], head[2][1]);
        ctx.closePath();
        ctx.fill();
      }
      return;
    }
    case 'pen': {
      if (shape.points.length === 0) return;
      ctx.lineWidth = shape.width;
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
      ctx.strokeStyle = shape.color;
      ctx.beginPath();
      const [first, ...rest] = shape.points;
      ctx.moveTo(first[0], first[1]);
      for (const [x, y] of rest) ctx.lineTo(x, y);
      // 单点也要留下圆点，否则点一下什么都没有。
      if (rest.length === 0) ctx.lineTo(first[0] + 0.01, first[1] + 0.01);
      ctx.stroke();
      return;
    }
    case 'text': {
      if (!shape.text) return;
      ctx.font = `${shape.fontSize}px system-ui, -apple-system, "Segoe UI", sans-serif`;
      ctx.textBaseline = 'top';
      ctx.fillStyle = shape.color;
      ctx.fillText(shape.text, shape.x, shape.y);
      return;
    }
    case 'mosaic':
      // 马赛克需要源像素，单独由 drawMosaic 处理（见 drawShapes）。
      return;
  }
}

/** 从源像素缓存取块中心颜色并填满整块。 */
export function drawMosaic(
  ctx: StrokeCtx,
  shape: MosaicShape,
  source: ImageData,
): void {
  const { width, height, data } = source;
  for (const key of mosaicBlockKeys(shape.points, shape.block, width, height)) {
    const [sx, sy] = key.split(',');
    const bx = Number(sx);
    const by = Number(sy);
    const cx = Math.min(width - 1, bx + Math.floor(shape.block / 2));
    const cy = Math.min(height - 1, by + Math.floor(shape.block / 2));
    const idx = (cy * width + cx) * 4;
    ctx.fillStyle = `rgb(${data[idx]},${data[idx + 1]},${data[idx + 2]})`;
    ctx.fillRect(bx, by, shape.block, shape.block);
  }
}

/** 按顺序重放所有形状。source 为空时马赛克跳过（正常流程一定有源像素）。 */
export function drawShapes(ctx: StrokeCtx, shapes: Shape[], source?: ImageData | null): void {
  for (const shape of shapes) {
    if (shape.kind === 'mosaic') {
      if (source) drawMosaic(ctx, shape, source);
      continue;
    }
    drawShape(ctx, shape);
  }
}

/** 撤销指针语义：index 表示「当前生效的形状数量」，范围 0..shapes.length。 */
export function clampUndoIndex(index: number, total: number): number {
  if (!Number.isFinite(index)) return total;
  return Math.max(0, Math.min(total, Math.trunc(index)));
}
