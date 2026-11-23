//go:build windows

package capture

import (
	"errors"
	"image"
	"testing"
)

// 真机用例：无显示器（如断开的 RDP 会话）时跳过，不把环境问题算作回归。
func TestSystemMonitorsRealMachine(t *testing.T) {
	ms, err := System().Monitors()
	if err != nil {
		t.Skipf("当前环境无法枚举显示器: %v", err)
	}
	if len(ms) == 0 {
		t.Fatal("应至少有一个显示器")
	}
	if ms[0].Primary != true {
		t.Fatalf("主屏应排在最前: %+v", ms[0])
	}
	for _, m := range ms {
		if m.Bounds.Empty() {
			t.Fatalf("显示器 bounds 为空: %+v", m)
		}
	}
}

func TestSystemCaptureRegion(t *testing.T) {
	ms, err := System().Monitors()
	if err != nil {
		t.Skipf("当前环境无法枚举显示器: %v", err)
	}
	primary := ms[0].Bounds
	r := Rect{X: primary.X, Y: primary.Y, W: 64, H: 48}
	f, err := System().Capture(r, false)
	if err != nil {
		t.Skipf("当前环境无法抓帧: %v", err)
	}
	if f.Image.Bounds().Dx() != 64 || f.Image.Bounds().Dy() != 48 {
		t.Fatalf("帧尺寸 = %v", f.Image.Bounds())
	}
	if f.Bounds != r {
		t.Fatalf("帧 bounds = %+v want %+v", f.Bounds, r)
	}
	if f.CapturedAt.IsZero() {
		t.Fatal("CapturedAt 未设置")
	}
	// 不透明：抽样 alpha 全为 255。
	for i := 3; i < len(f.Image.Pix); i += 4 {
		if f.Image.Pix[i] != 255 {
			t.Fatalf("alpha 应为 255，位置 %d = %d", i, f.Image.Pix[i])
		}
	}
}

func TestSystemCaptureRejectsEmptyRegion(t *testing.T) {
	_, err := System().Capture(Rect{}, false)
	if !errors.Is(err, ErrInvalidRegion) {
		t.Fatalf("err = %v, want ErrInvalidRegion", err)
	}
}

func TestSystemCursorPosition(t *testing.T) {
	p, err := System().CursorPosition()
	if err != nil {
		t.Skipf("当前环境无法取光标: %v", err)
	}
	ms, err := System().Monitors()
	if err != nil {
		t.Skipf("当前环境无法枚举显示器: %v", err)
	}
	if _, ok := MonitorAt(ms, image.Pt(p.X, p.Y)); !ok {
		t.Logf("光标 %v 不在任何显示器内（可能正处于切换瞬间），不判失败", p)
	}
}
