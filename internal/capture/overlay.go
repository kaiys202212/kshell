package capture

import "time"

// StopBar 是录制期间跟随选区的悬浮停止条：点击即停止，Close 用于收尾。
type StopBar interface {
	// Rect 返回停止条在屏幕上的物理矩形（用于「不入镜」掩码兜底）。
	Rect() Rect
	// Close 销毁窗口并等待消息循环退出（幂等）。
	Close()
}

// SelectRegion 的平台契约：弹出覆盖整个虚拟桌面的框选层，阻塞至确认或取消。
// initial 是「单击不拖」时的回落选区（调用方传光标所在显示器）；
// hint 是覆盖层上的提示文案（由 desktop 按当前语言传入，capture 包不依赖 i18n）。
// 非 Windows 平台由 overlay_other.go 返回 ErrUnsupported。

// StopBarOptions 汇总停止条构造参数。
type StopBarOptions struct {
	Rect      Rect          // 停止条自身位置（由 PlaceStopBar 计算）
	StartedAt time.Time     // 录制开始时间（计时起点）
	Limit     time.Duration // 录制上限（显示 00:07 / 00:15）
	Scale     float64       // 显示器缩放（字号/内边距等比放大）；<=0 时按高度推导
	OnStop    func()        // 点击停止回调（在独立 goroutine 执行）
}

// stopBarLayout 是停止条内部元素的矩形布局（物理像素，相对窗口左上角）。
type stopBarLayout struct {
	Full    Rect // 整个窗口 0,0,w,h
	Dot     Rect // 红色停止圆点的外接矩形
	Label   Rect // 「停止」文本区
	Divider Rect // 竖分隔线
	Timer   Rect // 计时器文本区（当前时间 + 上限）
	Radius  int  // 圆角半径
}

// 停止条设计基准尺寸（逻辑像素）；实际尺寸按高度等比缩放。
const (
	stopBarDesignW = 200.0
	stopBarDesignH = 44.0
	stopBarMinW    = 150.0
	stopBarMinH    = 32.0
	stopBarPad     = 12.0
	stopBarDot     = 9.0
	stopBarDotGap  = 7.0
	stopBarDivider = 74.0
	stopBarTimerX  = 84.0
	stopBarDivY    = 12.0
	stopBarRadius  = 10.0
)

// layoutStopBar 按窗口物理尺寸计算停止条内部布局。设计基准 200×44，
// 所有间距/字号随高度等比缩放（高 DPI 下保持同一视觉比例）。
// 尺寸过小或宽度不足以容纳各分区时返回零值，调用方跳过绘制。
func layoutStopBar(w, h int) stopBarLayout {
	if w <= 0 || h <= 0 {
		return stopBarLayout{}
	}
	scale := float64(h) / stopBarDesignH
	if h < int(stopBarMinH) || w < int(stopBarMinW*scale+0.5) {
		return stopBarLayout{}
	}
	n := func(v float64) int { return int(v*scale + 0.5) }
	pad := n(stopBarPad)
	dotD := n(stopBarDot)
	if dotD < 2 {
		dotD = 2
	}
	dotX := pad
	dotY := (h - dotD) / 2
	labelX := dotX + dotD + n(stopBarDotGap)
	dividerX := n(stopBarDivider)
	labelW := dividerX - labelX
	dividerY := n(stopBarDivY)
	dividerH := h - 2*dividerY
	dividerW := n(1)
	if dividerW < 1 {
		dividerW = 1
	}
	timerX := n(stopBarTimerX)
	timerW := w - timerX - pad
	radius := n(stopBarRadius)
	if radius < 2 {
		radius = 2
	}
	if labelW <= 0 || dividerH <= 0 || timerW <= 0 {
		return stopBarLayout{}
	}
	return stopBarLayout{
		Full:    Rect{X: 0, Y: 0, W: w, H: h},
		Dot:     Rect{X: dotX, Y: dotY, W: dotD, H: dotD},
		Label:   Rect{X: labelX, Y: 0, W: labelW, H: h},
		Divider: Rect{X: dividerX, Y: dividerY, W: dividerW, H: dividerH},
		Timer:   Rect{X: timerX, Y: 0, W: timerW, H: h},
		Radius:  radius,
	}
}
