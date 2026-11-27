package desktop

import (
	"image"
	"time"
)

// recordFrame 是采集 goroutine 交给编码 goroutine 的一帧（含缩放后的 RGBA 与
// 真实采集时间）。seq 单调递增，便于测试与排查丢帧顺序。
type recordFrame struct {
	img        *image.RGBA
	capturedAt time.Time
	seq        uint64
}

// dueSlot 返回 next 槽位至今已越过的整槽数量（0 表示尚未到期或 interval 非法）。
// 采集循环每轮 next += interval 后调用，用它跳过因抓帧/编码落后而错过的过期槽，
// 从而保持绝对时间轴对齐（避免固定 ticker 累积漂移）。
func dueSlot(next, now time.Time, interval time.Duration) (missed int) {
	if interval <= 0 || now.Before(next) {
		return 0
	}
	return int(now.Sub(next) / interval)
}

// offerLatest 把最新帧放入容量 1 的队列：队列已满时用新帧替换旧待编码帧，
// 并在真正由本生产者取走旧帧时返回 true（计一次背压丢帧）。若消费者恰好先
// 取走旧帧导致队列为空，则只放入新帧、不计丢帧，避免误报。
func offerLatest(ch chan recordFrame, frame recordFrame) (replaced bool) {
	select {
	case ch <- frame:
		return false
	default:
	}
	// 只有本生产者真正取走旧待编码帧才计一次背压替换；
	// 消费者刚好先取走旧帧时，不能误计 dropped。
	select {
	case <-ch:
		replaced = true
	default:
	}
	ch <- frame
	return replaced
}
