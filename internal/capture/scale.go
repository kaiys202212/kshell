package capture

import "image"

// Downscale 用面积平均（box filter）把 src 缩放到 dstW×dstH。
// 只做缩小；尺寸不变时直接返回 src。面积平均对文字/线框比最近邻更耐看，
// 且纯整数运算，无额外依赖。
func Downscale(src *image.RGBA, dstW, dstH int) *image.RGBA {
	if src == nil || dstW <= 0 || dstH <= 0 {
		return nil
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw == dstW && sh == dstH {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for dy := 0; dy < dstH; dy++ {
		// 目标像素覆盖的源区间（按比例映射，边界取整保证覆盖完整）。
		y0 := dy * sh / dstH
		y1 := (dy + 1) * sh / dstH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for dx := 0; dx < dstW; dx++ {
			x0 := dx * sw / dstW
			x1 := (dx + 1) * sw / dstW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, b uint32
			var n uint32
			for y := y0; y < y1; y++ {
				row := src.Pix[y*src.Stride:]
				for x := x0; x < x1; x++ {
					i := x * 4
					r += uint32(row[i])
					g += uint32(row[i+1])
					b += uint32(row[i+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			di := dy*dst.Stride + dx*4
			dst.Pix[di] = uint8(r / n)
			dst.Pix[di+1] = uint8(g / n)
			dst.Pix[di+2] = uint8(b / n)
			dst.Pix[di+3] = 255
		}
	}
	return dst
}
