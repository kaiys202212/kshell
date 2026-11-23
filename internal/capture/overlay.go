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
	OnStop    func()        // 点击停止回调（在独立 goroutine 执行）
}
