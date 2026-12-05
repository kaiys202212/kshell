package desktop

import (
	"io"
	"log"
	"testing"
	"time"
)

// silenceLog 把标准库 log 临时丢进黑洞：panic 兜底用例会主动触发 panic，
// 不静音会把预期中的栈刷进测试输出，掩盖真正的失败信号。
func silenceLog(t *testing.T) {
	t.Helper()
	prev := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(prev) })
}

// goSafe 必须在 goroutine 内吞掉 panic：否则任意后台循环一崩，整个桌面进程
// 就会无日志消失（windowsgui 下 stderr 不可见）。
func TestGoSafeContainsPanic(t *testing.T) {
	silenceLog(t)
	done := make(chan struct{})
	goSafe("test-panic", func() { panic("boom") })
	goSafe("test-after", func() { close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("panic 后 goSafe 未继续执行后续 goroutine")
	}
}

func TestSafeCallContainsPanic(t *testing.T) {
	silenceLog(t)
	safeCall("test-panic", func() { panic("boom") })
	// 能走到这里即证明 panic 被就地拦截，没有向上传播。
}