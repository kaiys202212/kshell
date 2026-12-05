package desktop

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

// disableCrashOutput 释放测试进程对 crash.log 的崩溃重定向：
// SetCrashOutput 内部 dup 了 fd，测试结束前必须交还，否则 Windows 上
// t.TempDir 清理会因文件仍被占用而失败。
func disableCrashOutput(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
}

func TestEnableCrashOutputCreatesFile(t *testing.T) {
	dir := t.TempDir()
	path, err := enableCrashOutput(dir)
	if err != nil {
		t.Fatalf("enableCrashOutput: %v", err)
	}
	disableCrashOutput(t)
	if want := filepath.Join(dir, "crash.log"); path != want {
		t.Fatalf("path=%q want %q", path, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("crash.log 未创建: %v", err)
	}
}

func TestEnableCrashOutputRotatesOversizeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.log")
	if err := os.WriteFile(path, make([]byte, crashLogMaxSize+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := enableCrashOutput(dir); err != nil {
		t.Fatalf("enableCrashOutput: %v", err)
	}
	disableCrashOutput(t)
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Fatalf("超大 crash.log 应轮转为 .old: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("轮转后应重建 crash.log: %v", err)
	}
	if fi.Size() != 0 {
		t.Fatalf("轮转后新文件应为空, size=%d", fi.Size())
	}
}
