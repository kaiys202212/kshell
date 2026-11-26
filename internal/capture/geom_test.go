package capture

import (
	"image"
	"testing"
)

func TestFitSize(t *testing.T) {
	cases := []struct{ w, h, maxW, wantW, wantH int }{
		{1920, 1080, 1280, 1280, 720},
		{1280, 720, 1280, 1280, 720}, // 不放大
		{800, 600, 1000, 800, 600},
		{3840, 2160, 1280, 1280, 720},
		{100, 10000, 50, 50, 5000},
		{1, 1000, 1280, 1, 1000},
		{0, 100, 1280, 0, 0},
	}
	for _, c := range cases {
		gotW, gotH := FitSize(c.w, c.h, c.maxW)
		if gotW != c.wantW || gotH != c.wantH {
			t.Fatalf("FitSize(%d,%d,%d) = %d,%d want %d,%d", c.w, c.h, c.maxW, gotW, gotH, c.wantW, c.wantH)
		}
	}
}

func TestNormalizeHandlesReverseDrag(t *testing.T) {
	got := Normalize(100, 200, 40, 50)
	want := Rect{X: 40, Y: 50, W: 60, H: 150}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestClipWithNegativeCoordinates(t *testing.T) {
	bounds := Rect{X: -1920, Y: 0, W: 3840, H: 1080} // 左副屏 + 主屏
	got := Clip(Rect{X: -2000, Y: -10, W: 100, H: 40}, bounds)
	want := Rect{X: -1920, Y: 0, W: 20, H: 30}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if !Clip(Rect{X: 5000, Y: 5000, W: 10, H: 10}, bounds).Empty() {
		t.Fatal("无交集应返回空矩形")
	}
}

func TestUnionMonitors(t *testing.T) {
	ms := []Monitor{
		{Bounds: Rect{X: 0, Y: 0, W: 1920, H: 1080}, Primary: true},
		{Bounds: Rect{X: -1280, Y: 0, W: 1280, H: 1024}},
	}
	got := UnionMonitors(ms)
	want := Rect{X: -1280, Y: 0, W: 3200, H: 1080}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if UnionMonitors(nil) != (Rect{}) {
		t.Fatal("空列表应返回零矩形")
	}
}

func TestMonitorAt(t *testing.T) {
	ms := []Monitor{
		{Bounds: Rect{X: 0, Y: 0, W: 1920, H: 1080}, Primary: true},
		{Bounds: Rect{X: -1280, Y: 0, W: 1280, H: 1024}},
	}
	if m, ok := MonitorAt(ms, image.Pt(-100, 100)); !ok || m.Bounds.X != -1280 {
		t.Fatalf("负坐标应命中副屏: %+v %v", m, ok)
	}
	if m, ok := MonitorAt(ms, image.Pt(1919, 1079)); !ok || !m.Primary {
		t.Fatalf("主屏右下角应命中主屏: %+v %v", m, ok)
	}
	if _, ok := MonitorAt(ms, image.Pt(1920, 0)); ok {
		t.Fatal("右开区间外不应命中")
	}
}

func TestSelectionRect(t *testing.T) {
	initial := Rect{X: 0, Y: 0, W: 100, H: 100}
	secondary := Rect{X: 200, Y: 0, W: 120, H: 90}
	ms := []Monitor{{Bounds: initial, Primary: true}, {Bounds: secondary}}
	tests := []struct {
		name       string
		start, cur image.Point
		want       Rect
	}{
		{name: "单击副屏", start: image.Pt(250, 40), cur: image.Pt(252, 43), want: secondary},
		{name: "空隙回落初始屏", start: image.Pt(150, 40), cur: image.Pt(150, 40), want: initial},
		{name: "反向拖拽", start: image.Pt(250, 80), cur: image.Pt(230, 60), want: Rect{X: 230, Y: 60, W: 20, H: 20}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := selectionRect(initial, ms, tt.start, tt.cur)
			if !ok || got != tt.want {
				t.Fatalf("selectionRect() = %+v, %v, want %+v, true", got, ok, tt.want)
			}
		})
	}
}

func TestSelectionRectClickUsesStartMonitor(t *testing.T) {
	left := Rect{X: 0, Y: 0, W: 6, H: 20}
	right := Rect{X: 6, Y: 0, W: 6, H: 20}
	ms := []Monitor{{Bounds: left, Primary: true}, {Bounds: right}}
	// start 命中左屏、cur 命中右屏，距离仅 1px；若误用 cur 就会选错屏。
	got, ok := selectionRect(left, ms, image.Pt(5, 10), image.Pt(6, 10))
	if !ok || got != left {
		t.Fatalf("单击跨屏边界必须使用 start 所在屏: got %+v, %v, want %+v, true", got, ok, left)
	}
}

func TestPlaceStopBarPrefersBelow(t *testing.T) {
	virtual := Rect{X: 0, Y: 0, W: 1920, H: 1080}
	region := Rect{X: 100, Y: 100, W: 400, H: 300}
	bar := PlaceStopBar(region, virtual, Rect{W: 200, H: 40})
	if bar.Y != 408 || bar.X != 100 {
		t.Fatalf("应贴选区下方: %+v", bar)
	}
}

func TestPlaceStopBarFlipsAboveNearBottom(t *testing.T) {
	virtual := Rect{X: 0, Y: 0, W: 1920, H: 1080}
	region := Rect{X: 100, Y: 800, W: 400, H: 250} // 底边 1050
	bar := PlaceStopBar(region, virtual, Rect{W: 200, H: 40})
	if bar.Bottom() != region.Y-8 {
		t.Fatalf("下方放不下时应翻到上方: %+v", bar)
	}
}

func TestPlaceStopBarInsideWhenFullHeight(t *testing.T) {
	virtual := Rect{X: 0, Y: 0, W: 1920, H: 1080}
	region := Rect{X: 0, Y: 0, W: 1920, H: 1080}
	bar := PlaceStopBar(region, virtual, Rect{W: 200, H: 40})
	if bar.X != region.Right()-208 || bar.Y != 8 {
		t.Fatalf("整屏选区应内嵌右上角: %+v", bar)
	}
}

func TestPlaceStopBarClampsNegativeVirtual(t *testing.T) {
	virtual := Rect{X: -1280, Y: 0, W: 3200, H: 1080}
	region := Rect{X: -1280, Y: 900, W: 400, H: 180}
	bar := PlaceStopBar(region, virtual, Rect{W: 200, H: 40})
	if bar.X < virtual.X || bar.Right() > virtual.Right() || bar.Bottom() > virtual.Bottom() {
		t.Fatalf("停止条越界: %+v", bar)
	}
}
