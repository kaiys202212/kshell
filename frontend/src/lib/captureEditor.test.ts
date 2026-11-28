import { describe, expect, it } from 'vitest';
import {
  appendPoint,
  arrowHeadPoints,
  clampUndoIndex,
  drawShapes,
  mosaicBlockKeys,
  normalizeRect,
  type Shape,
} from './captureEditor';

// stubCtx 记录调用序列，模拟 CanvasRenderingContext2D 的描边/填充接口。
function stubCtx() {
  const calls: { op: string; args: unknown[] }[] = [];
  const ctx = {
    lineWidth: 1,
    lineCap: 'butt' as CanvasLineCap,
    lineJoin: 'miter' as CanvasLineJoin,
    strokeStyle: '' as string,
    fillStyle: '' as string,
    font: '',
    textBaseline: 'alphabetic' as CanvasTextBaseline,
    beginPath() {
      calls.push({ op: 'beginPath', args: [] });
    },
    closePath() {
      calls.push({ op: 'closePath', args: [] });
    },
    moveTo(x: number, y: number) {
      calls.push({ op: 'moveTo', args: [x, y] });
    },
    lineTo(x: number, y: number) {
      calls.push({ op: 'lineTo', args: [x, y] });
    },
    stroke() {
      calls.push({ op: 'stroke', args: [] });
    },
    fill() {
      calls.push({ op: 'fill', args: [] });
    },
    strokeRect(x: number, y: number, w: number, h: number) {
      calls.push({ op: 'strokeRect', args: [x, y, w, h] });
    },
    fillRect(x: number, y: number, w: number, h: number) {
      calls.push({ op: 'fillRect', args: [x, y, w, h] });
    },
    fillText(text: string, x: number, y: number) {
      calls.push({ op: 'fillText', args: [text, x, y] });
    },
    save() {},
    restore() {},
    translate() {},
    rotate() {},
  };
  return { ctx, calls };
}

describe('normalizeRect', () => {
  it('把反向拖拽的矩形归一化为非负宽高', () => {
    expect(normalizeRect(30, 40, 10, 20)).toEqual({ x: 10, y: 20, w: 20, h: 20 });
    expect(normalizeRect(5, 5, 10, 10)).toEqual({ x: 5, y: 5, w: 5, h: 5 });
  });
});

describe('arrowHeadPoints', () => {
  it('头部以终点为中心张开，线宽越大头部越长', () => {
    const thin = arrowHeadPoints(0, 0, 100, 0, 2);
    const thick = arrowHeadPoints(0, 0, 100, 0, 6);
    expect(thin).toHaveLength(3);
    expect(thin[1]).toEqual([100, 0]);
    const thinLen = Math.hypot(thin[0][0] - 100, thin[0][1]);
    const thickLen = Math.hypot(thick[0][0] - 100, thick[0][1]);
    expect(thickLen).toBeGreaterThan(thinLen);
  });

  it('零长度箭头不产生头部', () => {
    expect(arrowHeadPoints(10, 10, 10, 10, 3)).toEqual([]);
  });
});

describe('appendPoint', () => {
  it('相邻点距离过小时丢弃', () => {
    const pts: [number, number][] = [];
    expect(appendPoint(pts, 0, 0)).toBe(true);
    expect(appendPoint(pts, 0.5, 0)).toBe(false);
    expect(appendPoint(pts, 5, 0)).toBe(true);
    expect(pts).toEqual([
      [0, 0],
      [5, 0],
    ]);
  });
});

describe('mosaicBlockKeys', () => {
  it('同一块内多点只保留一个键，并夹紧画布外坐标', () => {
    const keys = mosaicBlockKeys(
      [
        [1, 1],
        [3, 3],
        [20, 1],
        [-5, 10],
        [100, 100],
      ],
      8,
      50,
      50,
    );
    expect(keys).toEqual(['0,0', '16,0']);
  });
});

describe('drawShapes', () => {
  it('按顺序重放矩形、文字与马赛克', () => {
    const { ctx, calls } = stubCtx();
    const shapes: Shape[] = [
      { kind: 'rect', x0: 10, y0: 10, x1: 0, y1: 0, color: '#f00', width: 2 },
      { kind: 'text', x: 5, y: 6, text: '你好', color: '#ff0', fontSize: 28 },
    ];
    drawShapes(ctx, shapes);
    expect(calls.map((c) => c.op)).toEqual(['strokeRect', 'fillText']);
    expect(calls[0].args).toEqual([0, 0, 10, 10]);
    expect(calls[1].args).toEqual(['你好', 5, 6]);
  });

  it('马赛克按源像素中心色填充块', () => {
    const { ctx, calls } = stubCtx();
    // 4x4 源图，块大小 2：块 (0,0) 中心 (1,1) 为红色。
    const data = new Uint8ClampedArray(4 * 4 * 4);
    const idx = (1 * 4 + 1) * 4;
    data[idx] = 255;
    const source = { width: 4, height: 4, data } as unknown as ImageData;
    drawShapes(ctx, [{ kind: 'mosaic', points: [[1, 1]], block: 2 }], source);
    expect(calls).toHaveLength(1);
    expect(calls[0].op).toBe('fillRect');
    expect(calls[0].args).toEqual([0, 0, 2, 2]);
    expect(ctx.fillStyle).toBe('rgb(255,0,0)');
  });

  it('没有源像素时跳过马赛克而不是崩溃', () => {
    const { ctx, calls } = stubCtx();
    drawShapes(ctx, [{ kind: 'mosaic', points: [[1, 1]], block: 2 }], null);
    expect(calls).toHaveLength(0);
  });
});

describe('clampUndoIndex', () => {
  it('夹紧到 0..total', () => {
    expect(clampUndoIndex(-3, 5)).toBe(0);
    expect(clampUndoIndex(9, 5)).toBe(5);
    expect(clampUndoIndex(2.9, 5)).toBe(2);
    expect(clampUndoIndex(Number.NaN, 5)).toBe(5);
  });
});
