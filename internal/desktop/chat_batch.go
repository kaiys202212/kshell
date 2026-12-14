package desktop

import (
	"sync"
	"time"

	"github.com/yangk/kshell/internal/chat"
)

// chatUpdateBatchInterval 是流式文本分片的出站合批周期。ACP 以 token 级
// partial-message 推送，50-60 事件/秒 × 多会话会灌满 Wails IPC；合批后
// 前端每秒最多收到 ~16 条同文更新，Markdown 重渲染次数同步下降。
// 测试可置 0 退化为直发。
var chatUpdateBatchInterval = 60 * time.Millisecond

type chatBatchBuffer struct {
	u     chat.Update
	timer *time.Timer
}

// chatUpdateBatcher 按会话合并 assistant/thought 文本分片；结构化事件
// （tool/plan/turn_done/error/user）先 flush 再立即下发，保证 Seq 顺序。
type chatUpdateBatcher struct {
	mu       sync.Mutex
	interval time.Duration
	emit     func(id string, u chat.Update)
	buffers  map[string]*chatBatchBuffer
	disposed bool
}

func newChatUpdateBatcher(interval time.Duration, emit func(string, chat.Update)) *chatUpdateBatcher {
	return &chatUpdateBatcher{
		interval: interval,
		emit:     emit,
		buffers:  make(map[string]*chatBatchBuffer),
	}
}

func mergeableChatUpdate(u chat.Update) bool {
	return (u.Type == "assistant" || u.Type == "thought") &&
		u.MessageID != "" && len(u.Attachments) == 0
}

func (b *chatUpdateBatcher) push(id string, u chat.Update) {
	if b.interval <= 0 {
		b.emit(id, u)
		return
	}
	var immediate []chat.Update
	b.mu.Lock()
	if b.disposed {
		b.mu.Unlock()
		return
	}
	if !mergeableChatUpdate(u) {
		if buf := b.takeLocked(id); buf != nil {
			immediate = append(immediate, buf.u)
		}
		immediate = append(immediate, u)
		b.mu.Unlock()
		for _, it := range immediate {
			b.emit(id, it)
		}
		return
	}
	buf := b.buffers[id]
	if buf == nil || buf.u.Type != u.Type || buf.u.MessageID != u.MessageID {
		if buf != nil {
			immediate = append(immediate, buf.u)
		}
		nb := &chatBatchBuffer{u: u}
		nb.timer = time.AfterFunc(b.interval, func() { b.flush(id) })
		b.buffers[id] = nb
		b.mu.Unlock()
		for _, it := range immediate {
			b.emit(id, it)
		}
		return
	}
	buf.u.Text += u.Text
	if u.Seq > buf.u.Seq {
		buf.u.Seq = u.Seq
	}
	b.mu.Unlock()
}

func (b *chatUpdateBatcher) flush(id string) {
	b.mu.Lock()
	buf := b.takeLocked(id)
	b.mu.Unlock()
	if buf != nil {
		b.emit(id, buf.u)
	}
}

// drop 丢弃某会话的缓冲（关闭/退出：迟到分片不再出站）。
func (b *chatUpdateBatcher) drop(id string) {
	b.mu.Lock()
	b.takeLocked(id)
	b.mu.Unlock()
}

func (b *chatUpdateBatcher) dispose() {
	b.mu.Lock()
	b.disposed = true
	for id, buf := range b.buffers {
		if buf.timer != nil {
			buf.timer.Stop()
		}
		delete(b.buffers, id)
	}
	b.mu.Unlock()
}

func (b *chatUpdateBatcher) takeLocked(id string) *chatBatchBuffer {
	buf := b.buffers[id]
	if buf == nil {
		return nil
	}
	delete(b.buffers, id)
	if buf.timer != nil {
		buf.timer.Stop()
	}
	return buf
}
