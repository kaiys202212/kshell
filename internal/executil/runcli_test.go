package executil

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunCLINormalOutput(t *testing.T) {
	bin, args := shellEcho("hi")
	out, _, err := RunCLI(bin, args, 5*time.Second)
	if err != nil {
		t.Fatalf("RunCLI: %v", err)
	}
	if !strings.Contains(string(out), "hi") {
		t.Fatalf("stdout = %q, want hi", out)
	}
}

func TestRunCLITimeoutKillsAndReturns(t *testing.T) {
	bin, args := shellSleep(10)
	start := time.Now()
	_, _, err := RunCLI(bin, args, 200*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("RunCLI 超时后仍阻塞 %v", elapsed)
	}
}

func shellEcho(msg string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", "echo " + msg}
	}
	return "sh", []string{"-c", "echo " + msg}
}

func shellSleep(seconds int) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", "ping", "-n", strconv.Itoa(seconds), "127.0.0.1"}
	}
	return "sh", []string{"-c", "sleep " + strconv.Itoa(seconds)}
}
