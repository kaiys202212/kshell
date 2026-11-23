package capture

import "testing"

// 录制边框几何：环带必须完全落在选区之外，抓取选区时才不会把边框录进 GIF。
func TestBorderGeometryStaysOutsideRegion(t *testing.T) {
	regions := []Rect{
		{X: 100, Y: 50, W: 300, H: 200},
		{X: -1920, Y: -200, W: 800, H: 600}, // 负坐标多屏
		{X: 0, Y: 0, W: 1, H: 1},            // 极小选区
	}
	thicknesses := []int{1, 2, 4}
	for _, region := range regions {
		for _, thickness := range thicknesses {
			outer := borderRect(region, thickness)
			want := Rect{
				X: region.X - thickness,
				Y: region.Y - thickness,
				W: region.W + 2*thickness,
				H: region.H + 2*thickness,
			}
			if outer != want {
				t.Fatalf("borderRect(%+v, %d) = %+v, want %+v", region, thickness, outer, want)
			}
			strips := borderStrips(outer, thickness)
			area := 0
			for i, s := range strips {
				if s.Empty() {
					t.Fatalf("region=%+v t=%d strip %d 为空", region, thickness, i)
				}
				if rectsIntersect(s, region) {
					t.Fatalf("region=%+v t=%d strip %d=%+v 侵入选区", region, thickness, i, s)
				}
				area += s.W * s.H
			}
			// 四带并集恰好是「外沿矩形减去选区」的环带面积（无重叠、无缺口）。
			if wantArea := outer.W*outer.H - region.W*region.H; area != wantArea {
				t.Fatalf("region=%+v t=%d 环带面积=%d, want %d", region, thickness, area, wantArea)
			}
		}
	}
}

func TestBorderThicknessClamped(t *testing.T) {
	region := Rect{X: 10, Y: 10, W: 100, H: 80}
	if got, want := borderRect(region, 0), borderRect(region, 1); got != want {
		t.Fatalf("厚度 0 应回落 1：got %+v want %+v", got, want)
	}
	if outer := borderRect(Rect{}, 2); !outer.Empty() {
		t.Fatalf("空选区应返回空矩形，got %+v", outer)
	}
	if got := borderStrips(Rect{X: 0, Y: 0, W: 4, H: 4}, 3); got != [4]Rect{} {
		t.Fatalf("过厚应返回空环带，got %+v", got)
	}
}

func rectsIntersect(a, b Rect) bool {
	if a.Empty() || b.Empty() {
		return false
	}
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}
