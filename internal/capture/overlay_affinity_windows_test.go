//go:build windows

package capture

import (
	"testing"
	"time"
	"unsafe"
)

var procGetWindowDisplayAffinity = modUser32.NewProc("GetWindowDisplayAffinity")

// 录制期间的停止条与边框必须对「抓屏 / 串流端」可见：显示亲和性必须是
// WDA_NONE(0)。历史实现用 WDA_EXCLUDEFROMCAPTURE(0x11) 把这两个窗口从
// 抓屏中整体排除——它们在物理屏上照常显示，但远程桌面 / 投屏 / 游戏串流
// （如网易 UU 远程 GameViewer）等基于抓屏的观看端看不到，于是用户录制时
// 看不到边框、停止按钮和计时器。两者「不进 GIF」已由①环带在选区外、
// ②maskStopBar 掩码双重保证，无需 WDA。
func TestRecordingOverlaysKeepCaptureAffinityNone(t *testing.T) {
	bar, err := NewStopBar(StopBarOptions{
		Rect:      Rect{X: 100, Y: 100, W: 200, H: 44},
		StartedAt: time.Now(),
		Limit:     15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewStopBar 创建失败: %v", err)
	}
	defer bar.Close()
	sb := bar.(*stopBar)
	sb.mu.Lock()
	barHwnd := sb.hwnd
	sb.mu.Unlock()
	assertAffinityNone(t, "停止条", barHwnd)

	border, err := NewRegionBorder(RegionBorderOptions{
		Region:    Rect{X: 100, Y: 100, W: 300, H: 200},
		Thickness: 4,
	})
	if err != nil {
		t.Fatalf("NewRegionBorder 创建失败: %v", err)
	}
	defer border.Close()
	rb := border.(*regionBorder)
	rb.mu.Lock()
	borderHwnd := rb.hwnd
	rb.mu.Unlock()
	assertAffinityNone(t, "录制边框", borderHwnd)
}

func assertAffinityNone(t *testing.T, name string, hwnd uintptr) {
	t.Helper()
	if hwnd == 0 {
		t.Fatalf("%s hwnd 未创建", name)
	}
	var affinity uint32
	r, _, err := procGetWindowDisplayAffinity.Call(hwnd, uintptr(unsafe.Pointer(&affinity)))
	if r == 0 {
		t.Fatalf("%s GetWindowDisplayAffinity 调用失败: %v", name, err)
	}
	if affinity != 0 { // WDA_NONE
		t.Fatalf("%s 显示亲和性 = 0x%x，期望 WDA_NONE(0)；非 0 会被抓屏/串流端隐藏，"+
			"导致用户录制时看不到该窗口", name, affinity)
	}
}
