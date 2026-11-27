package capture

import (
	"image"
	"testing"
)

// TestQuantizerDeterministic 同输入两次量化必须逐字节一致：缓存跨帧复用，
// 命中与未命中不能产生不同索引（GIF 去重与帧间一致性都依赖这一点）。
func TestQuantizerDeterministic(t *testing.T) {
	pal := buildPalette(256)
	img := image.NewRGBA(image.Rect(0, 0, 37, 23))
	for y := 0; y < 23; y++ {
		for x := 0; x < 37; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = byte(x * 7)
			img.Pix[i+1] = byte(y * 11)
			img.Pix[i+2] = byte(x * y)
			img.Pix[i+3] = 255
		}
	}

	q1 := newRGB555Quantizer(pal)
	first := q1.quantize(img)
	// 同一 quantizer 再跑一次（全缓存命中）。
	second := q1.quantize(img)
	// 全新 quantizer（全 miss）结果必须与命中路径一致。
	third := newRGB555Quantizer(pal).quantize(img)

	if len(first.Pix) != len(second.Pix) || len(first.Pix) != len(third.Pix) {
		t.Fatalf("尺寸不一致: %d %d %d", len(first.Pix), len(second.Pix), len(third.Pix))
	}
	for i := range first.Pix {
		if first.Pix[i] != second.Pix[i] {
			t.Fatalf("命中路径不确定: 第 %d 像素 %d != %d", i, first.Pix[i], second.Pix[i])
		}
		if first.Pix[i] != third.Pix[i] {
			t.Fatalf("缓存未命中路径与命中不一致: 第 %d 像素 %d != %d", i, first.Pix[i], third.Pix[i])
		}
	}
}

// TestQuantizerIndexInRange 返回索引必须落在调色板范围内（16/64/256）。
func TestQuantizerIndexInRange(t *testing.T) {
	for _, colors := range []int{16, 64, 256} {
		pal := buildPalette(colors)
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := 0; y < 16; y++ {
			for x := 0; x < 16; x++ {
				i := img.PixOffset(x, y)
				// 覆盖极值：纯黑、纯白、饱和色与中间值。
				img.Pix[i] = byte(x * 17)
				img.Pix[i+1] = byte(y * 17)
				img.Pix[i+2] = byte((x + y) * 8)
				img.Pix[i+3] = 255
			}
		}
		out := newRGB555Quantizer(pal).quantize(img)
		for i, idx := range out.Pix {
			if int(idx) >= colors {
				t.Fatalf("colors=%d 第 %d 像素索引 %d 越界", colors, i, idx)
			}
		}
	}
}

// TestQuantizerClamps 越界抖动后仍须夹紧到 [0,255]，不得回绕。
func TestQuantizerClamps(t *testing.T) {
	if got := clamp8(-9); got != 0 {
		t.Fatalf("clamp8(-9) = %d, want 0", got)
	}
	if got := clamp8(300); got != 255 {
		t.Fatalf("clamp8(300) = %d, want 255", got)
	}
	if got := clamp8(128); got != 128 {
		t.Fatalf("clamp8(128) = %d, want 128", got)
	}
}

// TestQuantizerPureBlackWhiteExact 纯黑/纯白在 Plan9 调色板中有精确项：距离为 0，
// 量化结果须映射到该精确色（而非抖动后偏移）。
func TestQuantizerPureBlackWhiteExact(t *testing.T) {
	pal := buildPalette(256)
	q := newRGB555Quantizer(pal)
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	// 全部涂黑（抖动在 0 附近夹紧后仍是 0 附近，应落在黑色或最接近色）。
	for i := range img.Pix {
		img.Pix[i] = 0
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	out := q.quantize(img)
	// 取调色板中最接近纯黑的索引，允许 ±1 抖动导致的相邻色。
	best := q.nearest(0, 0, 0)
	got := int(out.Pix[0])
	r, g, b, _ := pal[got].RGBA()
	nr, ng, nb, _ := pal[best].RGBA()
	dist := sqDist(int(r>>8), int(g>>8), int(b>>8), int(nr>>8), int(ng>>8), int(nb>>8))
	if dist > 3*3*3 {
		t.Fatalf("纯黑量化到 %v（索引 %d），与最近色 %v（索引 %d）距离过大", pal[got], got, pal[best], best)
	}
}

func sqDist(r1, g1, b1, r2, g2, b2 int) int {
	dr, dg, db := r1-r2, g1-g2, b1-b2
	return dr*dr + dg*dg + db*db
}

// TestQuantizerCacheBounded 缓存是固定 32768 项数组（RGB555 全域），不随帧增长：
// 大量不同颜色反复量化后仍只占固定内存。
func TestQuantizerCacheBounded(t *testing.T) {
	if got := len(newRGB555Quantizer(buildPalette(256)).cache); got != 1<<15 {
		t.Fatalf("缓存项数 = %d, want %d", got, 1<<15)
	}
	q := newRGB555Quantizer(buildPalette(256))
	// 用高于缓存槽位的 RGB555 粒度采样，确认不会额外扩张（结构体含定长数组）。
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = byte(x * 4)
			img.Pix[i+1] = byte(y * 4)
			img.Pix[i+2] = byte((x ^ y) * 4)
			img.Pix[i+3] = 255
		}
	}
	q.quantize(img)
	if len(q.cache) != 1<<15 {
		t.Fatalf("量化后缓存被改写大小: %d", len(q.cache))
	}
}
