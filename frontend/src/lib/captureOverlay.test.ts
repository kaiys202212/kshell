import { describe, expect, it } from 'vitest';
import {
  HANDLE_IDS,
  clampSel,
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
} from './captureOverlay';

const B = { width: 1000, height: 800 };

describe('isUsable', () => {
  it('小于最小尺寸视为还没选', () => {
    expect(isUsable(null)).toBe(false);
    expect(isUsable({ x: 0, y: 0, w: 1, h: 50 })).toBe(false);
    expect(isUsable({ x: 0, y: 0, w: 2, h: 2 })).toBe(true);
  });
});

describe('selFromDrag', () => {
  it('任意方向拖拽都归一化', () => {
    expect(selFromDrag(500, 400, 100, 100, B)).toEqual({ x: 100, y: 100, w: 400, h: 300 });
    expect(selFromDrag(100, 100, 500, 400, B)).toEqual({ x: 100, y: 100, w: 400, h: 300 });
  });

  it('拖出边界被夹到画布内', () => {
    expect(selFromDrag(-50, -50, 2000, 900, B)).toEqual({ x: 0, y: 0, w: 1000, h: 800 });
  });
});

describe('clampSel', () => {
  it('尺寸不超边界、位置不越界', () => {
    expect(clampSel({ x: 900, y: 700, w: 200, h: 200 }, B)).toEqual({ x: 800, y: 600, w: 200, h: 200 });
    expect(clampSel({ x: -10, y: -10, w: 200, h: 200 }, B)).toEqual({ x: 0, y: 0, w: 200, h: 200 });
    expect(clampSel({ x: 0, y: 0, w: 5000, h: 5000 }, B)).toEqual({ x: 0, y: 0, w: 1000, h: 800 });
  });

  it('负尺寸归零', () => {
    expect(clampSel({ x: 10, y: 10, w: -5, h: -5 }, B)).toEqual({ x: 10, y: 10, w: 0, h: 0 });
  });
});

describe('insideSel', () => {
  const sel = { x: 100, y: 100, w: 200, h: 100 };
  it('边界算在内', () => {
    expect(insideSel(sel, 100, 100)).toBe(true);
    expect(insideSel(sel, 300, 200)).toBe(true);
    expect(insideSel(sel, 99, 150)).toBe(false);
    expect(insideSel(sel, 150, 201)).toBe(false);
  });
});

describe('handleCenter', () => {
  const sel = { x: 10, y: 20, w: 100, h: 60 };
  it('8 个控制点落在边与角上', () => {
    expect(handleCenter(sel, 'nw')).toEqual({ x: 10, y: 20 });
    expect(handleCenter(sel, 'n')).toEqual({ x: 60, y: 20 });
    expect(handleCenter(sel, 'ne')).toEqual({ x: 110, y: 20 });
    expect(handleCenter(sel, 'e')).toEqual({ x: 110, y: 50 });
    expect(handleCenter(sel, 'se')).toEqual({ x: 110, y: 80 });
    expect(handleCenter(sel, 's')).toEqual({ x: 60, y: 80 });
    expect(handleCenter(sel, 'sw')).toEqual({ x: 10, y: 80 });
    expect(handleCenter(sel, 'w')).toEqual({ x: 10, y: 50 });
    expect(HANDLE_IDS).toHaveLength(8);
  });
});

describe('hitHandle', () => {
  const sel = { x: 10, y: 20, w: 100, h: 60 };
  it('角点优先于边中点', () => {
    expect(hitHandle(sel, 11, 21, 6)).toBe('nw');
    expect(hitHandle(sel, 110, 80, 6)).toBe('se');
  });

  it('边中点只在容差内命中', () => {
    expect(hitHandle(sel, 60, 21, 6)).toBe('n');
    expect(hitHandle(sel, 60, 40, 6)).toBeNull();
  });

  it('容差之外不命中', () => {
    expect(hitHandle(sel, 30, 30, 4)).toBeNull();
  });
});

describe('moveSel', () => {
  it('平移后夹紧不越界', () => {
    expect(moveSel({ x: 100, y: 100, w: 200, h: 100 }, 50, -20, B)).toEqual({ x: 150, y: 80, w: 200, h: 100 });
    expect(moveSel({ x: 900, y: 100, w: 200, h: 100 }, 500, 0, B)).toEqual({ x: 800, y: 100, w: 200, h: 100 });
  });
});

describe('resizeSel', () => {
  const sel = { x: 100, y: 100, w: 200, h: 100 };
  it('右下角拖拽只改右下边', () => {
    expect(resizeSel(sel, 'se', 400, 300, B)).toEqual({ x: 100, y: 100, w: 300, h: 200 });
  });

  it('左上角拖拽固定右下边', () => {
    expect(resizeSel(sel, 'nw', 50, 40, B)).toEqual({ x: 50, y: 40, w: 250, h: 160 });
  });

  it('单边拖拽只改一个方向', () => {
    expect(resizeSel(sel, 'e', 500, 999, B)).toEqual({ x: 100, y: 100, w: 400, h: 100 });
    expect(resizeSel(sel, 'n', 999, 20, B)).toEqual({ x: 100, y: 20, w: 200, h: 180 });
  });

  it('越过对边时保持最小尺寸', () => {
    expect(resizeSel(sel, 'e', 0, 0, B)).toEqual({ x: 100, y: 100, w: 2, h: 100 });
    expect(resizeSel(sel, 'nw', 999, 999, B)).toEqual({ x: 298, y: 198, w: 2, h: 2 });
  });

  it('拖出边界被夹紧', () => {
    expect(resizeSel(sel, 'se', 2000, 2000, B)).toEqual({ x: 100, y: 100, w: 900, h: 700 });
    expect(resizeSel(sel, 'nw', -50, -50, B)).toEqual({ x: 0, y: 0, w: 300, h: 200 });
  });
});

describe('nudgeSel', () => {
  const sel = { x: 100, y: 100, w: 100, h: 100 };
  it('方向键 1px，Shift 10px', () => {
    expect(nudgeSel(sel, 'ArrowLeft', false, B)).toEqual({ x: 99, y: 100, w: 100, h: 100 });
    expect(nudgeSel(sel, 'ArrowDown', true, B)).toEqual({ x: 100, y: 110, w: 100, h: 100 });
  });

  it('非方向键返回 null，且夹紧边界', () => {
    expect(nudgeSel(sel, 'a', false, B)).toBeNull();
    expect(nudgeSel({ ...sel, x: 0 }, 'ArrowLeft', true, B)).toEqual({ x: 0, y: 100, w: 100, h: 100 });
  });
});

describe('placeToolbar', () => {
  const view = { width: 1000, height: 800 };
  const size = { width: 300, height: 40 };
  it('下方空间足够时放选区下方', () => {
    const pos = placeToolbar({ x: 100, y: 100, w: 200, h: 100 }, view, size);
    expect(pos.y).toBe(208);
    // 右对齐选区（300）但左侧留最小边距 4。
    expect(pos.x).toBe(4);
  });

  it('下方空间不足时移到上方', () => {
    const pos = placeToolbar({ x: 500, y: 700, w: 400, h: 90 }, view, size);
    expect(pos.y).toBe(700 - 8 - 40);
  });

  it('水平右对齐选区并夹紧视口', () => {
    const pos = placeToolbar({ x: 900, y: 100, w: 100, h: 100 }, view, size);
    expect(pos.x).toBe(1000 - 300 - 4);
  });
});

describe('toCssRect', () => {
  it('按视口/快照比例分别换算', () => {
    const css = toCssRect({ x: 10, y: 20, w: 100, h: 50 }, { width: 200, height: 200 }, { width: 400, height: 100 });
    expect(css).toEqual({ x: 20, y: 10, w: 200, h: 25 });
  });

  it('快照尺寸为 0 时不除零', () => {
    expect(toCssRect({ x: 1, y: 2, w: 3, h: 4 }, { width: 0, height: 0 }, { width: 10, height: 10 })).toEqual({
      x: 1,
      y: 2,
      w: 3,
      h: 4,
    });
  });
});

describe('cssToSnapshot', () => {
  const snapshot = { width: 1920, height: 1080 };

  it('按快照/视口比例换算（与 toCssRect 互逆）', () => {
    // 视口 1280x720（相当于 150% 缩放下渲染），CSS 1px = 快照 1.5px。
    const rect = { left: 0, top: 0, width: 1280, height: 720 };
    expect(cssToSnapshot(100, 200, rect, snapshot)).toEqual({ x: 150, y: 300 });
    expect(cssToSnapshot(1280, 720, rect, snapshot)).toEqual({ x: 1920, y: 1080 });
    // 与渲染换算互逆：选区转 CSS 再转回快照应还原。
    const sel = { x: 120, y: 240, w: 600, h: 300 };
    const css = toCssRect(sel, snapshot, { width: 1280, height: 720 });
    const back = cssToSnapshot(css.x, css.y, rect, snapshot);
    expect(back).toEqual({ x: sel.x, y: sel.y });
  });

  it('扣除视口原点并夹紧到快照边界', () => {
    const rect = { left: 40, top: 30, width: 640, height: 360 };
    expect(cssToSnapshot(40, 30, rect, snapshot)).toEqual({ x: 0, y: 0 });
    expect(cssToSnapshot(-100, -100, rect, snapshot)).toEqual({ x: 0, y: 0 });
    expect(cssToSnapshot(10000, 10000, rect, snapshot)).toEqual({ x: 1920, y: 1080 });
  });

  it('视口尺寸为 0 时不除零（回退 1:1）', () => {
    expect(cssToSnapshot(10, 20, { left: 0, top: 0, width: 0, height: 0 }, snapshot)).toEqual({ x: 10, y: 20 });
  });
});
