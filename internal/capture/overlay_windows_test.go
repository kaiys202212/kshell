//go:build windows

package capture

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSelectRegionCanceledBeforeNativeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	region, ok, err := SelectRegion(ctx, Rect{W: 100, H: 100}, "")
	if !errors.Is(err, context.Canceled) || ok || !region.Empty() {
		t.Fatalf("SelectRegion() = %+v, %v, %v, want empty, false, context.Canceled", region, ok, err)
	}
}

func TestStopBarCloseLifecycle(t *testing.T) {
	origPost := postWindowClose
	posts := 0
	postWindowClose = func(hwnd uintptr) { posts++ }
	t.Cleanup(func() { postWindowClose = origPost })
	closed := make(chan struct{})
	close(closed)

	bar := &stopBar{hwnd: 101, closed: closed}
	bar.Close()
	bar.Close()
	if posts != 1 {
		t.Fatalf("重复 Close 应只发送一次 WM_CLOSE，got %d", posts)
	}

	destroyed := &stopBar{hwnd: 202, closed: closed}
	stopBarMu.Lock()
	stopBars[202] = destroyed
	stopBarMu.Unlock()
	destroyed.clearHWND(202)
	destroyed.Close()
	if posts != 1 {
		t.Fatalf("已销毁 hwnd 不应再发送 WM_CLOSE，got %d", posts)
	}
	stopBarMu.Lock()
	_, mapped := stopBars[202]
	stopBarMu.Unlock()
	if mapped || destroyed.hwnd != 0 {
		t.Fatalf("WM_DESTROY 收尾未清句柄/映射: hwnd=%d mapped=%v", destroyed.hwnd, mapped)
	}
}

func TestRegionBorderCloseLifecycle(t *testing.T) {
	origPost := postWindowClose
	posts := 0
	postWindowClose = func(hwnd uintptr) { posts++ }
	t.Cleanup(func() { postWindowClose = origPost })
	closed := make(chan struct{})
	close(closed)

	border := &regionBorder{hwnd: 303, closed: closed}
	border.Close()
	border.Close()
	if posts != 1 {
		t.Fatalf("重复 Close 应只发送一次 WM_CLOSE，got %d", posts)
	}

	destroyed := &regionBorder{hwnd: 404, closed: closed}
	borderMu.Lock()
	borders[404] = destroyed
	borderMu.Unlock()
	destroyed.clearHWND(404)
	destroyed.Close()
	if posts != 1 {
		t.Fatalf("已销毁 hwnd 不应再发送 WM_CLOSE，got %d", posts)
	}
	borderMu.Lock()
	_, mapped := borders[404]
	borderMu.Unlock()
	if mapped || destroyed.hwnd != 0 {
		t.Fatalf("WM_DESTROY 收尾未清句柄/映射: hwnd=%d mapped=%v", destroyed.hwnd, mapped)
	}
}

func TestClockTextFormatting(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{7 * time.Second, "00:07"},
		{15 * time.Second, "00:15"},
		{75 * time.Second, "01:15"},
		{-3 * time.Second, "00:00"},
	}
	for _, c := range cases {
		if got := clockText(c.d); got != c.want {
			t.Fatalf("clockText(%v) = %q want %q", c.d, got, c.want)
		}
	}
}
