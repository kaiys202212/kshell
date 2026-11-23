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
