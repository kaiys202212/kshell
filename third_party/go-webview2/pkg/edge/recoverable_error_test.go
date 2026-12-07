//go:build windows
// +build windows

package edge

import (
	"errors"
	"fmt"
	"testing"

	"golang.org/x/sys/windows"
)

// TestIsRecoverableCOMError 锁死「可恢复 COM 错误」的判定口径：
// ExecuteScript / PostWebMessageAsString 返回的是原始 HRESULT，
// 其中 HRESULT_FROM_WIN32(ERROR_IO_PENDING) = 0x800703E5 与裸 997
// 在 errors.Is 下并不相等，必须两种形态都认。
func TestIsRecoverableCOMError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"裸 ERROR_IO_PENDING(997)", windows.Errno(997), true},
		{"HRESULT_FROM_WIN32(997)", windows.Errno(0x800703E5), true},
		{"包装后的 HRESULT", fmt.Errorf("execute script: %w", windows.Errno(0x800703E5)), true},
		{"ERROR_INVALID_STATE HRESULT", windows.Errno(0x8007139F), false},
		{"E_ACCESSDENIED", windows.Errno(0x80070005), false},
		{"普通错误", errors.New("boom"), false},
	}
	for _, c := range cases {
		if got := isRecoverableCOMError(c.err); got != c.want {
			t.Errorf("%s: isRecoverableCOMError(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}

// TestErrorCallbackStartupIsFatal 初始化完成前的错误仍然致命：
// WebView2 运行时缺失、环境/控制器创建失败没有恢复余地。
func TestErrorCallbackStartupIsFatal(t *testing.T) {
	e := NewChromium()
	e.SetErrorCallback(func(error) {})

	old := exitProcess
	defer func() { exitProcess = old }()
	code := 0
	exitProcess = func(c int) { code = c }

	e.errorCallback(errors.New("startup boom"))
	if code != 1 {
		t.Fatalf("初始化期错误应以 1 退出，实际 exit=%d", code)
	}
}

// TestErrorCallbackAfterInitDoesNotExit 初始化完成后的运行期错误不得退出进程：
// 窗口隐藏、DPI/可见性切换、关窗等瞬时状态下 ExecuteScript 可能返回可恢复的
// COM 错误，旧实现一律 os.Exit(1)，把抖动放大成整进程静默消失。
func TestErrorCallbackAfterInitDoesNotExit(t *testing.T) {
	e := NewChromium()
	e.SetErrorCallback(func(error) {})

	old := exitProcess
	defer func() { exitProcess = old }()
	called := false
	exitProcess = func(int) { called = true }

	e.initialized.Store(true)
	e.errorCallback(errors.New("transient boom"))
	if called {
		t.Fatal("初始化完成后，运行期 COM 错误不应退出进程")
	}
}
