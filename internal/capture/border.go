package capture

// RegionBorder 是录制期间选区外沿的常驻描边窗口：只作视觉边界，环带完全位于
// 选区之外（选区外扩 thickness），因此不会进入抓取帧，无需掩码兜底。
type RegionBorder interface {
	// Close 销毁窗口并等待消息循环退出（重复调用安全）。
	Close()
}

// RegionBorderOptions 汇总边框构造参数。
type RegionBorderOptions struct {
	Region    Rect // 录制选区（物理像素）
	Thickness int  // 环带厚度（像素）；<=0 时按 1 处理
}

// borderRect 返回包住选区、环带厚为 thickness 的外沿矩形（屏幕坐标）。
func borderRect(region Rect, thickness int) Rect {
	if region.Empty() {
		return Rect{}
	}
	if thickness < 1 {
		thickness = 1
	}
	return Rect{
		X: region.X - thickness,
		Y: region.Y - thickness,
		W: region.W + 2*thickness,
		H: region.H + 2*thickness,
	}
}

// borderStrips 把外沿矩形切成上/下/左/右四条环带（与 outer 同坐标系，
// 互不重叠）；四条并集恰好是 outer 减去内层选区后的边框区域。
func borderStrips(outer Rect, thickness int) [4]Rect {
	if outer.Empty() || thickness < 1 || thickness*2 > outer.W || thickness*2 > outer.H {
		return [4]Rect{}
	}
	x, y, w, h := outer.X, outer.Y, outer.W, outer.H
	return [4]Rect{
		{X: x, Y: y, W: w, H: thickness},
		{X: x, Y: y + h - thickness, W: w, H: thickness},
		{X: x, Y: y + thickness, W: thickness, H: h - 2*thickness},
		{X: x + w - thickness, Y: y + thickness, W: thickness, H: h - 2*thickness},
	}
}
