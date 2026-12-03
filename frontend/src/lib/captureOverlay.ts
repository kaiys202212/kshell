// 截图浮层的选区几何纯函数。
//
// 坐标一律是「快照物理像素」：浮层窗口铺满虚拟屏，快照按窗口等比铺满，
// 指针坐标由调用方按「视口 / 快照」实测比例换算后传入，因此这里不需要关心 DPI。
// 与 React 分离便于用普通单测覆盖拖拽、移动、缩放、夹紧等边界。

export interface Sel {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** 结果去向：截图浮层支持 attach/copy/save；GIF 预览只有 attach/copy。 */
export type CaptureDeliver = 'attach' | 'copy' | 'save';

export interface SelBounds {
  width: number;
  height: number;
}

export type HandleId = 'nw' | 'n' | 'ne' | 'e' | 'se' | 's' | 'sw' | 'w';

/** 8 个控制点，顺序用于渲染（左上→右上→右下→左下）。 */
export const HANDLE_IDS: HandleId[] = ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w'];

/** 选区至少要有的宽高（小于此值视为「还没选」）。 */
export const MIN_SEL = 2;

export function isUsable(sel: Sel | null | undefined): sel is Sel {
  return !!sel && sel.w >= MIN_SEL && sel.h >= MIN_SEL;
}

/** 把选区夹紧到边界内：先夹尺寸，再夹位置（不改变宽高，除非超出边界）。 */
export function clampSel(sel: Sel, b: SelBounds): Sel {
  const w = Math.min(Math.max(0, sel.w), b.width);
  const h = Math.min(Math.max(0, sel.h), b.height);
  return {
    x: Math.min(Math.max(0, sel.x), Math.max(0, b.width - w)),
    y: Math.min(Math.max(0, sel.y), Math.max(0, b.height - h)),
    w,
    h,
  };
}

/** 拖拽新建选区：起止点任意方向都归一化并夹紧。 */
export function selFromDrag(ax: number, ay: number, bx: number, by: number, b: SelBounds): Sel {
  const x = Math.max(0, Math.min(ax, bx));
  const y = Math.max(0, Math.min(ay, by));
  const right = Math.min(b.width, Math.max(ax, bx));
  const bottom = Math.min(b.height, Math.max(ay, by));
  return { x, y, w: Math.max(0, right - x), h: Math.max(0, bottom - y) };
}

/** 点是否落在选区内部（含边界）。 */
export function insideSel(sel: Sel, x: number, y: number): boolean {
  return x >= sel.x && x <= sel.x + sel.w && y >= sel.y && y <= sel.y + sel.h;
}

/** 控制点中心坐标（快照像素），供渲染与命中测试共用。 */
export function handleCenter(sel: Sel, id: HandleId): { x: number; y: number } {
  const cx = sel.x + sel.w / 2;
  const cy = sel.y + sel.h / 2;
  switch (id) {
    case 'nw':
      return { x: sel.x, y: sel.y };
    case 'n':
      return { x: cx, y: sel.y };
    case 'ne':
      return { x: sel.x + sel.w, y: sel.y };
    case 'e':
      return { x: sel.x + sel.w, y: cy };
    case 'se':
      return { x: sel.x + sel.w, y: sel.y + sel.h };
    case 's':
      return { x: cx, y: sel.y + sel.h };
    case 'sw':
      return { x: sel.x, y: sel.y + sel.h };
    case 'w':
      return { x: sel.x, y: cy };
  }
}

/** 命中控制点：tol 为容差半径（快照像素）。四角优先于四边，避免角点被判成边。 */
export function hitHandle(sel: Sel, x: number, y: number, tol: number): HandleId | null {
  const order: HandleId[] = ['nw', 'ne', 'se', 'sw', 'n', 'e', 's', 'w'];
  for (const id of order) {
    const c = handleCenter(sel, id);
    if (Math.abs(x - c.x) <= tol && Math.abs(y - c.y) <= tol) return id;
  }
  return null;
}

/** 整体平移，夹紧在边界内。 */
export function moveSel(sel: Sel, dx: number, dy: number, b: SelBounds): Sel {
  return clampSel({ ...sel, x: sel.x + dx, y: sel.y + dy }, b);
}

/** 按住某个控制点拖到 (x,y)：对边固定，夹紧边界并保证最小尺寸。 */
export function resizeSel(sel: Sel, handle: HandleId, x: number, y: number, b: SelBounds, min = MIN_SEL): Sel {
  let left = sel.x;
  let top = sel.y;
  let right = sel.x + sel.w;
  let bottom = sel.y + sel.h;

  if (handle.includes('w')) left = Math.min(Math.max(0, x), right - min);
  if (handle.includes('e')) right = Math.max(Math.min(b.width, x), left + min);
  if (handle.includes('n')) top = Math.min(Math.max(0, y), bottom - min);
  if (handle.includes('s')) bottom = Math.max(Math.min(b.height, y), top + min);

  return { x: left, y: top, w: Math.max(0, right - left), h: Math.max(0, bottom - top) };
}

/** 方向键微调：big=true 走 Shift 的 10px 步长。非方向键返回 null。 */
export function nudgeSel(sel: Sel, key: string, big: boolean, b: SelBounds): Sel | null {
  const step = big ? 10 : 1;
  switch (key) {
    case 'ArrowLeft':
      return moveSel(sel, -step, 0, b);
    case 'ArrowRight':
      return moveSel(sel, step, 0, b);
    case 'ArrowUp':
      return moveSel(sel, 0, -step, b);
    case 'ArrowDown':
      return moveSel(sel, 0, step, b);
    default:
      return null;
  }
}

export interface Size {
  width: number;
  height: number;
}

/**
 * 浮动工具条位置：优先放在选区下方，空间不够则放到上方；水平右对齐选区并夹紧视口。
 * 入参与返回都是 CSS 像素（视口坐标），由调用方测量工具条真实尺寸后传入。
 */
export function placeToolbar(
  selCss: Sel,
  view: Size,
  size: Size,
  gap = 8,
  margin = 4,
): { x: number; y: number } {
  const below = selCss.y + selCss.h + gap;
  const above = selCss.y - gap - size.height;
  const y = below + size.height <= view.height - margin ? below : Math.max(margin, above);
  const right = selCss.x + selCss.w;
  const x = Math.min(Math.max(margin, right - size.width), Math.max(margin, view.width - size.width - margin));
  return { x, y };
}

/** 快照坐标 → CSS 视口坐标（按视口/快照比例，x、y 分别换算）。 */
export function toCssRect(sel: Sel, snapshot: SelBounds, view: Size): Sel {
  const kx = snapshot.width > 0 ? view.width / snapshot.width : 1;
  const ky = snapshot.height > 0 ? view.height / snapshot.height : 1;
  return { x: sel.x * kx, y: sel.y * ky, w: sel.w * kx, h: sel.h * ky };
}

/** 渲染盒的视口矩形（CSS 像素）；只取换算需要的四个字段，便于单测与 DOMRect 直接传入。 */
export interface ViewRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * CSS 视口坐标 → 快照物理像素：toCssRect 的逆运算。
 *
 * 必须乘「快照/视口」而不是「视口/快照」：窗口铺满虚拟屏时 CSS 尺寸会被 DPI 缩成
 * 快照的 1/scale（150% 下 2560 物理像素只有 1707 CSS 像素），方向弄反会让选区被
 * 二次缩小、框选位置整体偏移，且再点选区内会落到选区外而重开选区。
 */
export function cssToSnapshot(clientX: number, clientY: number, rect: ViewRect, snapshot: SelBounds): {
  x: number;
  y: number;
} {
  const kx = rect.width > 0 ? snapshot.width / rect.width : 1;
  const ky = rect.height > 0 ? snapshot.height / rect.height : 1;
  return {
    x: Math.min(snapshot.width, Math.max(0, (clientX - rect.left) * kx)),
    y: Math.min(snapshot.height, Math.max(0, (clientY - rect.top) * ky)),
  };
}
