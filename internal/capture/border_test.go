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

// 双层描边：外层深色衬底覆盖整个环带，内层强调色紧贴选区，视觉与截图选区一致。
func TestBorderLayers(t *testing.T) {
	cases := []struct {
		name      string
		region    Rect
		thickness int
		accent    int
	}{
		{"100%", Rect{X: 100, Y: 50, W: 300, H: 200}, 4, 1},
		{"150%", Rect{X: -1920, Y: -200, W: 800, H: 600}, 6, 1},
		{"200%", Rect{X: 0, Y: 0, W: 640, H: 480}, 8, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, accent := borderLayers(tc.region, tc.thickness)
			baseOuter := borderRect(tc.region, tc.thickness)
			baseArea := 0
			for i, s := range base {
				if s.Empty() {
					t.Fatalf("base strip %d 为空", i)
				}
				if rectsIntersect(s, tc.region) {
					t.Fatalf("base strip %d=%+v 侵入选区", i, s)
				}
				baseArea += s.W * s.H
			}
			if want := baseOuter.W*baseOuter.H - tc.region.W*tc.region.H; baseArea != want {
				t.Fatalf("base 环带面积=%d, want %d", baseArea, want)
			}

			accentOuter := borderRect(tc.region, tc.accent)
			accentArea := 0
			for i, s := range accent {
				if s.Empty() {
					t.Fatalf("accent strip %d 为空（期望厚度 %d）", i, tc.accent)
				}
				if rectsIntersect(s, tc.region) {
					t.Fatalf("accent strip %d=%+v 侵入选区", i, s)
				}
				// 强调色必须落在衬底环带内部（不越出外沿）。
				if s.X < baseOuter.X || s.Y < baseOuter.Y ||
					s.X+s.W > baseOuter.X+baseOuter.W || s.Y+s.H > baseOuter.Y+baseOuter.H {
					t.Fatalf("accent strip %d=%+v 越出 base 外沿 %+v", i, s, baseOuter)
				}
				accentArea += s.W * s.H
			}
			if want := accentOuter.W*accentOuter.H - tc.region.W*tc.region.H; accentArea != want {
				t.Fatalf("accent 环带面积=%d, want %d", accentArea, want)
			}
		})
	}
}

func TestBorderLayersDegenerate(t *testing.T) {
	base, accent := borderLayers(Rect{}, 4)
	if base != [4]Rect{} || accent != [4]Rect{} {
		t.Fatalf("空选区应为零值：base=%+v accent=%+v", base, accent)
	}
	base, accent = borderLayers(Rect{X: 0, Y: 0, W: 10, H: 10}, 0)
	if base != [4]Rect{} || accent != [4]Rect{} {
		t.Fatalf("厚度 0 应为零值：base=%+v accent=%+v", base, accent)
	}
}
