package capture

import "testing"

// 停止条布局：所有区域必须落在窗口内、垂直居中且互不重叠。
func TestLayoutStopBar(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"100%", 200, 44},
		{"150%", 300, 66},
		{"narrow", 160, 44},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lay := layoutStopBar(tc.w, tc.h)
			if lay.Full != (Rect{X: 0, Y: 0, W: tc.w, H: tc.h}) {
				t.Fatalf("Full=%+v", lay.Full)
			}
			inside := func(r Rect) bool {
				return r.X >= 0 && r.Y >= 0 && r.X+r.W <= tc.w && r.Y+r.H <= tc.h
			}
			for name, r := range map[string]Rect{
				"Dot": lay.Dot, "Label": lay.Label, "Divider": lay.Divider, "Timer": lay.Timer,
			} {
				if r.Empty() {
					t.Fatalf("%s 为空：%+v", name, r)
				}
				if !inside(r) {
					t.Fatalf("%s=%+v 越出窗口 %dx%d", name, r, tc.w, tc.h)
				}
			}
			if lay.Dot.W != lay.Dot.H {
				t.Fatalf("红点应为正方形：%+v", lay.Dot)
			}
			// 垂直居中：红点中心与窗口中心一致（允许 1px 取整误差）。
			cy := lay.Dot.Y + lay.Dot.H/2
			if diff := cy - tc.h/2; diff < -1 || diff > 1 {
				t.Fatalf("红点中心 %d 未居中（窗口高 %d）", cy, tc.h)
			}
			if lay.Label.X < lay.Dot.X+lay.Dot.W {
				t.Fatalf("文字与红点重叠：dot=%+v label=%+v", lay.Dot, lay.Label)
			}
			if lay.Divider.X < lay.Label.X+lay.Label.W {
				t.Fatalf("分隔线与文字重叠：label=%+v divider=%+v", lay.Label, lay.Divider)
			}
			if lay.Timer.X < lay.Divider.X+lay.Divider.W {
				t.Fatalf("计时器与分隔线重叠：divider=%+v timer=%+v", lay.Divider, lay.Timer)
			}
			if lay.Timer.W <= 0 {
				t.Fatalf("计时器宽度非法：%+v", lay.Timer)
			}
			if lay.Radius <= 0 {
				t.Fatalf("圆角半径非法：%d", lay.Radius)
			}
		})
	}
}

func TestLayoutStopBarDegenerate(t *testing.T) {
	for _, tc := range []struct{ w, h int }{
		{0, 0}, {10, 5}, {200, 20}, {120, 44},
	} {
		if lay := layoutStopBar(tc.w, tc.h); lay.Full != (Rect{}) {
			t.Fatalf("%dx%d 应返回零值，got %+v", tc.w, tc.h, lay)
		}
	}
}
