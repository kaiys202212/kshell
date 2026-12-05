package desktop

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/config"
)

// captureLog 把标准库 log 接到缓冲区，供断言退出审计日志用。
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

// 退出审计必须真的挂在退出路径上：只测 logExit 本身，删掉调用点也不会有红灯。
func TestQuitAppLogsExitAudit(t *testing.T) {
	buf := captureLog(t)

	origQuit := quitRuntime
	quitRuntime = func(context.Context) {}
	t.Cleanup(func() { quitRuntime = origQuit })
	origSchedule := scheduleForceExit
	scheduleForceExit = func(time.Duration) {}
	t.Cleanup(func() { scheduleForceExit = origSchedule })

	app := &App{}
	app.quitApp(context.Background())

	if !strings.Contains(buf.String(), "退出审计: quitApp 请求退出") {
		t.Fatalf("quitApp 未写退出审计日志: %q", buf.String())
	}
	app.mu.Lock()
	quitting := app.quitting
	app.mu.Unlock()
	if !quitting {
		t.Fatal("quitApp 应置 quitting 标记，否则 BeforeClose 会拦成隐藏窗口")
	}
}

func TestBeforeCloseLogsExitAudit(t *testing.T) {
	buf := captureLog(t)
	app := newCloseApp(t, config.CloseBehaviorExit, false)

	if app.BeforeClose(context.Background()) {
		t.Fatal("exit 模式应放行")
	}
	if !strings.Contains(buf.String(), "退出审计: BeforeClose 放行") {
		t.Fatalf("BeforeClose 放行未写退出审计日志: %q", buf.String())
	}
}
