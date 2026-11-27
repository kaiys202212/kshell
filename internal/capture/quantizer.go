package capture

import (
	"image"
	"image/color"
)

// rgb555Quantizer 把 RGBA 映射到固定调色板：
//   - 固定 4x4 Bayer 整数扰动，避免逐帧 Floyd–Steinberg 的串行误差扩散；
//   - RGB555 作为缓存 key，32768 项有界缓存存 index+1（0 表示 miss）；
//   - miss 时用整数平方距离找最近色，单像素不再走 color.Color/Palette.Convert。
//
// 每个 writer 独立持有，缓存跨帧复用但不会跨会话泄漏。
type rgb555Quantizer struct {
	palette color.Palette
	rgb     []paletteRGB
	cache   [1 << 15]uint16
}

type paletteRGB struct {
	r, g, b int32
}

// bayer4 是标准 4x4 有序抖动矩阵，减 7 后扰动范围 [-7, 8]。
var bayer4 = [4][4]int{
	{0, 8, 2, 10},
	{12, 4, 14, 6},
	{3, 11, 1, 9},
	{15, 7, 13, 5},
}

func newRGB555Quantizer(pal color.Palette) *rgb555Quantizer {
	q := &rgb555Quantizer{palette: pal, rgb: make([]paletteRGB, len(pal))}
	for i, c := range pal {
		r, g, b, _ := c.RGBA()
		q.rgb[i] = paletteRGB{int32(r >> 8), int32(g >> 8), int32(b >> 8)}
	}
	return q
}

// quantize 只在真正写 GIF frame 时调用；返回的索引一定 < len(palette)。
func (q *rgb555Quantizer) quantize(src *image.RGBA) *image.Paletted {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewPaletted(image.Rect(0, 0, w, h), q.palette)
	if w == 0 || h == 0 {
		return dst
	}
	for y := 0; y < h; y++ {
		srcOff := src.PixOffset(b.Min.X, b.Min.Y+y)
		row := src.Pix[srcOff : srcOff+w*4]
		dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+w]
		bayerRow := &bayer4[y&3]
		for x := 0; x < w; x++ {
			i := x * 4
			delta := bayerRow[x&3] - 7
			r := clamp8(int(row[i]) + delta)
			g := clamp8(int(row[i+1]) + delta)
			bl := clamp8(int(row[i+2]) + delta)
			key := (r>>3)<<10 | (g>>3)<<5 | (bl >> 3)
			cached := q.cache[key]
			if cached == 0 {
				idx := q.nearest(r, g, bl)
				cached = uint16(idx + 1)
				q.cache[key] = cached
			}
			dstRow[x] = byte(cached - 1)
		}
	}
	return dst
}

func (q *rgb555Quantizer) nearest(r, g, b int) int {
	best, bestDist := 0, int32(1<<30)
	pr, pg, pb := int32(r), int32(g), int32(b)
	for i, c := range q.rgb {
		dr := pr - c.r
		dg := pg - c.g
		db := pb - c.b
		dist := dr*dr + dg*dg + db*db
		if dist < bestDist {
			bestDist = dist
			best = i
			if dist == 0 {
				break
			}
		}
	}
	return best
}

func clamp8(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}
