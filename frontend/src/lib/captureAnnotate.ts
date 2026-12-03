// 截图标注的纯逻辑层：形状模型、几何计算与重绘。
// 与 React 组件分离，便于在 jsdom 下用 stub context 单测（无真实 canvas）。
//
// 坐标系一律是「快照物理像素」：浮层铺满虚拟屏、快照按视口实测比例缩放，
// 标注按快照坐标存，导出时整体平移裁剪，因此这里不需要关心 DPI / 缩放比。

export type ToolKind = 'rect' | 'arrow' | 'pen' | 'text';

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

export interface TextShape {
  kind: 'text';
  x: number;
  y: number;
  text: string;
  color: string;
  fontSize: number;
  /** 文本包围盒宽高（快照像素）。创建时按实际字体测量，旧数据缺失时按估算回退。 */
  w?: number;
  h?: number;
}

/** 与 drawShape 的 font 完全一致，测量与绘制必须共用，否则命中框会偏移。 */
export const TEXT_FONT_STACK = 'system-ui, -apple-system, "Segoe UI", sans-serif';

export function textFont(fontSize: number): string {
  return `${fontSize}px ${TEXT_FONT_STACK}`;
}

/** 文字标注的包围盒：优先用创建时测量的尺寸，缺失时按字符数估算。 */
export function textShapeBounds(shape: TextShape): { x: number; y: number; w: number; h: number } {
  const w = shape.w && shape.w > 0 ? shape.w : Math.max(shape.fontSize, shape.text.length * shape.fontSize * 0.6);
  const h = shape.h && shape.h > 0 ? shape.h : Math.round(shape.fontSize * 1.25);
  return { x: shape.x, y: shape.y, w, h };
}

/** 命中文字标注（含 pad 容差）。 */
export function hitTextShape(shape: TextShape, x: number, y: number, pad = 2): boolean {
  const b = textShapeBounds(shape);
  return x >= b.x - pad && x <= b.x + b.w + pad && y >= b.y - pad && y <= b.y + b.h + pad;
}

export type Shape = RectShape | ArrowShape | PenShape | TextShape;

/** 描边类形状（用于渲染上下文）。 */
export interface StrokeCtx {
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
  fillText(text: string, x: number, y: number): void;
  save(): void;
  restore(): void;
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

/** 绘制单个形状。 */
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
      ctx.font = textFont(shape.fontSize);
      ctx.textBaseline = 'top';
      ctx.fillStyle = shape.color;
      ctx.fillText(shape.text, shape.x, shape.y);
      return;
    }
  }
}

/** 按顺序重放所有形状。 */
export function drawShapes(ctx: StrokeCtx, shapes: Shape[]): void {
  for (const shape of shapes) drawShape(ctx, shape);
}
