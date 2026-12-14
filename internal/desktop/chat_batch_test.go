package desktop

import (
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/chat"
)

func collectBatch(t *testing.T, interval time.Duration) (*chatUpdateBatcher, func() []chat.Update) {
	t.Helper()
	var (
		mu  sync.Mutex
		got []chat.Update
	)
	b := newChatUpdateBatcher(interval, func(id string, u chat.Update) {
		mu.Lock()
		got = append(got, u)
		mu.Unlock()
	})
	return b, func() []chat.Update {
		mu.Lock()
		defer mu.Unlock()
		out := make([]chat.Update, len(got))
		copy(out, got)
		return out
	}
}

func waitUpdates(t *testing.T, get func() []chat.Update, n int) []chat.Update {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := get(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待 %d 条更新超时，got %d", n, len(get()))
	return nil
}

func TestChatUpdateBatcherMergesText(t *testing.T) {
	b, get := collectBatch(t, 15*time.Millisecond)
	b.push("c1", chat.Update{Type: "assistant", MessageID: "m1", Text: "a", Seq: 1})
	b.push("c1", chat.Update{Type: "assistant", MessageID: "m1", Text: "b", Seq: 2})

	got := waitUpdates(t, get, 1)
	if len(got) != 1 {
		t.Fatalf("应合并成一条，got %d", len(got))
	}
	if got[0].Text != "ab" || got[0].Seq != 2 {
		t.Fatalf("合并结果 = %+v, want text=ab seq=2", got[0])
	}
}

func TestChatUpdateBatcherFlushesBeforeStructuredEvent(t *testing.T) {
	b, get := collectBatch(t, time.Hour) // 定时器不会触发，验证结构化事件强制 flush
	b.push("c1", chat.Update{Type: "assistant", MessageID: "m1", Text: "a", Seq: 1})
	b.push("c1", chat.Update{Type: "tool", ToolCallID: "t1", Seq: 2})

	got := get()
	if len(got) != 2 {
		t.Fatalf("应立刻收到 2 条，got %d", len(got))
	}
	if got[0].Type != "assistant" || got[1].Type != "tool" {
		t.Fatalf("顺序错误: %+v", got)
	}
}

func TestChatUpdateBatcherDropDiscards(t *testing.T) {
	b, get := collectBatch(t, 15*time.Millisecond)
	b.push("c1", chat.Update{Type: "assistant", MessageID: "m1", Text: "a", Seq: 1})
	b.drop("c1")
	time.Sleep(40 * time.Millisecond)
	if got := get(); len(got) != 0 {
		t.Fatalf("drop 后不应出站，got %+v", got)
	}
}

func TestChatUpdateBatcherZeroIntervalDirect(t *testing.T) {
	b, get := collectBatch(t, 0)
	b.push("c1", chat.Update{Type: "assistant", MessageID: "m1", Text: "a", Seq: 1})
	if got := get(); len(got) != 1 {
		t.Fatalf("interval=0 应直发，got %d", len(got))
	}
}
