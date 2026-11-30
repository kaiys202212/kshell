package capture

import "image"

// 几何纯函数：与平台无关，负坐标与跨屏场景可直接单测。

// FitSize 等比缩小到宽不超过 maxWidth；已足够小则原样返回（不放大）。
func FitSize(w, h, maxWidth int) (int, int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	if maxWidth <= 0 || w <= maxWidth {
		return w, h
	}
	nh := h * maxWidth / w
	if nh < 1 {
		nh = 1
	}
	return maxWidth, nh
}

// Clip 把 r 裁到 bounds 内；无交集时返回零矩形。
func Clip(r, bounds Rect) Rect {
	x0 := maxInt(r.X, bounds.X)
	y0 := maxInt(r.Y, bounds.Y)
	x1 := minInt(r.Right(), bounds.Right())
	y1 := minInt(r.Bottom(), bounds.Bottom())
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Union 返回包含 a、b 的最小矩形（空矩形不影响结果）。
func Union(a, b Rect) Rect {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	x0 := minInt(a.X, b.X)
	y0 := minInt(a.Y, b.Y)
	x1 := maxInt(a.Right(), b.Right())
	y1 := maxInt(a.Bottom(), b.Bottom())
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Normalize 把任意两个拖拽端点整理成左上角 + 正向宽高（反向拖选时 W/H 为正）。
func Normalize(ax, ay, bx, by int) Rect {
	x0 := minInt(ax, bx)
	y0 := minInt(ay, by)
	return Rect{X: x0, Y: y0, W: absInt(bx - ax), H: absInt(by - ay)}
}

// selectionRect 结算本轮框选：有效拖拽保留选区，单击则选实际点击的显示器；
// 点击落在显示器之间的空隙时才回落到进入框选时的 initial。
func selectionRect(initial Rect, ms []Monitor, start, cur image.Point) (Rect, bool) {
	if absInt(cur.X-start.X) >= 8 || absInt(cur.Y-start.Y) >= 8 {
		return Normalize(start.X, start.Y, cur.X, cur.Y), true
	}
	if mon, ok := MonitorAt(ms, start); ok {
		return mon.Bounds, true
	}
	return initial, true
}

// UnionMonitors 返回所有显示器的外接矩形（虚拟桌面）；空列表返回零矩形。
func UnionMonitors(ms []Monitor) Rect {
	var out Rect
	for _, m := range ms {
		out = Union(out, m.Bounds)
	}
	return out
}

// MonitorAt 返回包含 p 的显示器；没有命中返回 ok=false。
func MonitorAt(ms []Monitor, p image.Point) (Monitor, bool) {
	for _, m := range ms {
		if m.Bounds.Inside(p) {
			return m, true
		}
	}
	return Monitor{}, false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// PlaceStopBar 计算悬浮停止条的位置：优先选区下方外沿，其次上方，
// 都放不下时内嵌到选区右上角；结果始终夹在 virtual 范围内。
// region 为选区（物理像素），virtual 为所有显示器外接矩形，size 为停止条尺寸。
//
// 生产路径应改用 PlaceStopBarIn 并传「选区所在显示器的工作区」——虚拟桌面并集
// 含任务栏与屏间空隙，夹进去会把停止条压到任务栏后面。
func PlaceStopBar(region, virtual, size Rect) Rect {
	return PlaceStopBarIn(region, virtual, size)
}

// PlaceStopBarIn 与 PlaceStopBar 逻辑相同，但夹紧边界由调用方指定（通常是选区
// 所在显示器的工作区 WorkArea）。工作区为空时回落为「沿所有方向都不夹紧」，
// 避免零矩形把停止条钉到原点。
func PlaceStopBarIn(region, work, size Rect) Rect {
	if size.Empty() {
		return Rect{}
	}
	if work.Empty() {
		work = Rect{
			X: region.X - size.W - 64,
			Y: region.Y - size.H - 64,
			W: region.W + 2*(size.W+64),
			H: region.H + 2*(size.H+64),
		}
	}
	gap := 8
	clamp := func(r Rect) Rect {
		if r.X+size.W > work.Right() {
			r.X = work.Right() - size.W
		}
		if r.X < work.X {
			r.X = work.X
		}
		if r.Y+size.H > work.Bottom() {
			r.Y = work.Bottom() - size.H
		}
		if r.Y < work.Y {
			r.Y = work.Y
		}
		return r
	}
	bar := Rect{X: region.X, Y: region.Bottom() + gap, W: size.W, H: size.H}
	if bar.Bottom() <= work.Bottom() {
		return clamp(bar)
	}
	bar.Y = region.Y - size.H - gap
	if bar.Y >= work.Y {
		return clamp(bar)
	}
	// 上下都不可用：内嵌选区右上角（配合 WDA 排除或掩码，避免入镜）。
	bar = Rect{X: region.Right() - size.W - gap, Y: region.Y + gap, W: size.W, H: size.H}
	return clamp(bar)
}
