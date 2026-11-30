//go:build windows

package desktop

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 真实窗口用例：隐藏状态下取消最大化必须既清掉 IsZoomed，又保持不可见。
// 这是「不闪」的关键——SW_RESTORE / SC_RESTORE 会顺带把窗口显示出来。
func TestClearMaximisedKeepsWindowHidden(t *testing.T) {
	// 窗口属于创建它的线程：goroutine 若迁移到别的 OS 线程，ShowWindow/SetWindowPos
	// 的同步消息没有消息循环消费会永久阻塞。锁线程后全程同一线程。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if captureWindowClearMaximised == nil {
		t.Skip("平台未注入 captureWindowClearMaximised")
	}
	procShowWindow := modUser32.NewProc("ShowWindow")
	procIsWindowVisible := modUser32.NewProc("IsWindowVisible")

	cls, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("kshell-clear-max-test")
	const wsOverlappedWindow = 0x00CF0000
	hwnd, _, createErr := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, 100, 100, 320, 220, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Skipf("CreateWindowExW 失败，跳过真实窗口用例: %v", createErr)
	}
	defer procDestroyWindow.Call(hwnd)

	const swHide, swShowMaximized = 0, 3
	procShowWindow.Call(hwnd, swShowMaximized)
	if r, _, _ := procIsZoomed.Call(hwnd); r == 0 {
		t.Skip("当前会话不支持最大化窗口（无交互桌面？）")
	}
	procShowWindow.Call(hwnd, swHide)

	if !captureWindowClearMaximised(hwnd) {
		t.Fatal("captureWindowClearMaximised 返回 false")
	}
	if r, _, _ := procIsZoomed.Call(hwnd); r != 0 {
		t.Fatal("取消最大化后 IsZoomed 仍为真")
	}
	if r, _, _ := procIsWindowVisible.Call(hwnd); r != 0 {
		t.Fatal("取消最大化不得让窗口变可见")
	}
}