package capture

import (
	"image"
	"testing"
)

func solidRGBA(w, h int, r, g, b uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*4
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, 255
		}
	}
	return img
}

func TestDownscaleAveragesQuadrants(t *testing.T) {
	// 2x2 四色 → 1x1，面积平均应为四色均值。
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	set := func(x, y int, r, g, b uint8) {
		i := y*src.Stride + x*4
		src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = r, g, b, 255
	}
	set(0, 0, 0, 0, 0)
	set(1, 0, 100, 100, 100)
	set(0, 1, 200, 200, 200)
	set(1, 1, 40, 40, 40)
	got := Downscale(src, 1, 1)
	if got == nil {
		t.Fatal("nil")
	}
	if v := got.Pix[0]; v != 85 { // (0+100+200+40)/4 = 85
		t.Fatalf("R = %d want 85", v)
	}
	if got.Pix[3] != 255 {
		t.Fatalf("alpha = %d", got.Pix[3])
	}
}

func TestDownscaleSameSizeReturnsSource(t *testing.T) {
	src := solidRGBA(4, 4, 1, 2, 3)
	if got := Downscale(src, 4, 4); got != src {
		t.Fatal("同尺寸应原样返回")
	}
}

func TestDownscaleKeepsOpaqueAndSize(t *testing.T) {
	src := solidRGBA(800, 600, 10, 20, 30)
	got := Downscale(src, 160, 120)
	if got.Bounds().Dx() != 160 || got.Bounds().Dy() != 120 {
		t.Fatalf("尺寸 = %v", got.Bounds())
	}
	i := 0
	if got.Pix[i] != 10 || got.Pix[i+1] != 20 || got.Pix[i+2] != 30 || got.Pix[i+3] != 255 {
		t.Fatalf("纯色缩放后应保持颜色: %v", got.Pix[:4])
	}
}

func TestDownscaleInvalid(t *testing.T) {
	if Downscale(nil, 1, 1) != nil {
		t.Fatal("nil 源应返回 nil")
	}
	src := solidRGBA(2, 2, 0, 0, 0)
	if Downscale(src, 0, 1) != nil {
		t.Fatal("零宽应返回 nil")
	}
}
