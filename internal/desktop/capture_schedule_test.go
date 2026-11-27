//go:build windows

package desktop

import (
	"image"
	"testing"
	"time"
)

// TestGifSchedulerAbsoluteSlots 覆盖 dueSlot：绝对槽位推进时跳过过期槽，
// 正常停止发生在未来槽时不应计为错过。
func TestGifSchedulerAbsoluteSlots(t *testing.T) {
	interval := 125 * time.Millisecond
	base := time.Now()

	// 首帧立即执行后，next 推进到 base+interval；到 base+500ms 时已越过 3 个整槽。
	next := base.Add(interval)
	now := base.Add(500 * time.Millisecond)
	if got := dueSlot(next, now, interval); got != 3 {
		t.Fatalf("dueSlot = %d, want 3", got)
	}

	// 尚未到期：不计错过。
	if got := dueSlot(base.Add(interval), base.Add(50*time.Millisecond), interval); got != 0 {
		t.Fatalf("未到期 dueSlot = %d, want 0", got)
	}

	// 非法 interval 与恰好到点。
	if got := dueSlot(base, base.Add(time.Second), 0); got != 0 {
		t.Fatalf("interval=0 dueSlot = %d, want 0", got)
	}
	if got := dueSlot(base, base.Add(interval), interval); got != 1 {
		t.Fatalf("恰好到点 dueSlot = %d, want 1", got)
	}
}

// TestGifLatestQueueReplacesOldFrame 覆盖 offerLatest 背压：队列已满时用最新帧
// 替换旧帧并返回 true，消费者最终只读到最新帧。
func TestGifLatestQueueReplacesOldFrame(t *testing.T) {
	ch := make(chan recordFrame, 1)

	img1 := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img2 := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img3 := image.NewRGBA(image.Rect(0, 0, 2, 2))

	if replaced := offerLatest(ch, recordFrame{img: img1, seq: 1}); replaced {
		t.Fatal("首次放入不应计背压")
	}
	if replaced := offerLatest(ch, recordFrame{img: img2, seq: 2}); !replaced {
		t.Fatal("队列已满应计一次背压替换")
	}
	if replaced := offerLatest(ch, recordFrame{img: img3, seq: 3}); !replaced {
		t.Fatal("队列已满应再次计背压替换")
	}
	got := <-ch
	if got.seq != 3 {
		t.Fatalf("队列应保留最新帧 seq=3, got %d", got.seq)
	}
	select {
	case extra := <-ch:
		t.Fatalf("队列应只有一帧，got seq=%d", extra.seq)
	default:
	}
}

// TestGifLatestQueueNoFalseBackpressure 覆盖消费者先取走旧帧的竞态：
// 队列此刻为空，offerLatest 只放入新帧，不应误计背压。
func TestGifLatestQueueNoFalseBackpressure(t *testing.T) {
	ch := make(chan recordFrame, 1)
	offerLatest(ch, recordFrame{seq: 1})
	<-ch // 消费者取走旧帧，队列空

	if replaced := offerLatest(ch, recordFrame{seq: 2}); replaced {
		t.Fatal("消费者已取走旧帧时不应计背压")
	}
	if got := <-ch; got.seq != 2 {
		t.Fatalf("应放入最新帧 seq=2, got %d", got.seq)
	}
}
