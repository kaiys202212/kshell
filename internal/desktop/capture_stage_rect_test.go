package desktop

import "testing"

// 预热窗口必须整块落在虚拟屏之外（含虚拟屏原点为负的多屏布局），尺寸与目标一致，
// 否则用户会看到预热期的空窗。
func TestOffscreenStageRect(t *testing.T) {
	cases := []struct {
		name   string
		target editorRect
		virt   editorRect
	}{
		{"单屏", editorRect{X: 0, Y: 0, W: 1920, H: 1080}, editorRect{X: 0, Y: 0, W: 1920, H: 1080}},
		{"主屏右侧的副屏", editorRect{X: 1920, Y: 0, W: 1280, H: 1024}, editorRect{X: 0, Y: 0, W: 3200, H: 1080}},
		{"副屏在左（负坐标）", editorRect{X: -1920, Y: 0, W: 1920, H: 1080}, editorRect{X: -1920, Y: 0, W: 3840, H: 1080}},
		{"副屏在上（负 Y）", editorRect{X: 0, Y: -1080, W: 1920, H: 1080}, editorRect{X: 0, Y: -1080, W: 1920, H: 2160}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := offscreenStageRect(tc.target, tc.virt)
			if got.W != tc.target.W || got.H != tc.target.H {
				t.Fatalf("尺寸应保持目标尺寸: got=%+v target=%+v", got, tc.target)
			}
			if got.X+got.W > tc.virt.X {
				t.Fatalf("窗口右边界应在虚拟屏左侧之外: got=%+v virt=%+v", got, tc.virt)
			}
			if got.Y != tc.virt.Y {
				t.Fatalf("垂直位置应贴虚拟屏顶部: got.Y=%d virt.Y=%d", got.Y, tc.virt.Y)
			}
		})
	}
}

// 虚拟屏/目标尺寸异常时不产生越界计算：目标原样返回，虚拟屏非法时仍落到远负坐标。
func TestOffscreenStageRectDegenerate(t *testing.T) {
	badTarget := editorRect{X: 10, Y: 10, W: 0, H: 100}
	if got := offscreenStageRect(badTarget, editorRect{W: 1920, H: 1080}); got != badTarget {
		t.Fatalf("非法目标尺寸应原样返回: %+v", got)
	}
	target := editorRect{X: 0, Y: 0, W: 800, H: 600}
	got := offscreenStageRect(target, editorRect{})
	if got.W != 800 || got.H != 600 {
		t.Fatalf("尺寸应保持: %+v", got)
	}
	if got.X+got.W > 0 {
		t.Fatalf("拿不到虚拟屏时应落到屏幕左侧远方: %+v", got)
	}
}
