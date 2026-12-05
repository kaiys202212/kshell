package desktop

import (
	"bufio"
	"io"
	"log"
	"strings"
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
//
// 用管道等「panic 已被拦截」真正落日志，而不是只等后续 goroutine：
// 只等后者会在 t.Cleanup 恢复输出之后才打印栈，污染下一个用例的输出。
func TestGoSafeContainsPanic(t *testing.T) {
	pr, pw := io.Pipe()
	prev := log.Writer()
	log.SetOutput(pw)
	t.Cleanup(func() {
		log.SetOutput(prev)
		_ = pw.Close()
	})

	caught := make(chan struct{})
	go func() {
		defer close(caught)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "name=test-panic") {
				return
			}
		}
	}()
	goSafe("test-panic", func() { panic("boom") })
	select {
	case <-caught:
	case <-time.After(2 * time.Second):
		t.Fatal("goSafe 未拦截 panic 并落日志")
	}
}

func TestSafeCallContainsPanic(t *testing.T) {
	silenceLog(t)
	safeCall("test-panic", func() { panic("boom") })
	// 能走到这里即证明 panic 被就地拦截，没有向上传播。
}

// callSafe 供「必须回包」的 IPC 调用点使用：panic 要变成 error，而不是带走进程。
func TestCallSafeConvertsPanicToError(t *testing.T) {
	silenceLog(t)
	value, err := callSafe("test-rpc", func() (any, error) { panic("rpc boom") })
	if err == nil || !strings.Contains(err.Error(), "rpc boom") {
		t.Fatalf("panic 应转为 error, got value=%v err=%v", value, err)
	}
}

func TestCallSafePassesThroughResult(t *testing.T) {
	silenceLog(t)
	value, err := callSafe("test-rpc", func() (any, error) { return "ok", nil })
	if err != nil || value != "ok" {
		t.Fatalf("正常返回值应原样透传, got value=%v err=%v", value, err)
	}
}
