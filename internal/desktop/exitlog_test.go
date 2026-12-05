package desktop

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// logExit 是「正常退出」与「异常消失」唯一可区分的证据：必须带原因与调用栈。
func TestLogExitWritesReasonAndStack(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	logExit("unit-test-reason")

	out := buf.String()
	if !strings.Contains(out, "退出审计") || !strings.Contains(out, "unit-test-reason") {
		t.Fatalf("退出审计日志缺少原因: %q", out)
	}
	if !strings.Contains(out, "goroutine") {
		t.Fatalf("退出审计日志缺少调用栈: %q", out)
	}
}
