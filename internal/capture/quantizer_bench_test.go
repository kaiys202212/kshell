package capture

import (
	"bytes"
	"image"
	"testing"
	"time"
)

func benchFrameRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*4
			img.Pix[i] = uint8(x)
			img.Pix[i+1] = uint8(y)
			img.Pix[i+2] = uint8(x + y)
			img.Pix[i+3] = 255
		}
	}
	return img
}

func BenchmarkQuantizer1280x720(b *testing.B) {
	img := benchFrameRGBA(1280, 720)
	q := newRGB555Quantizer(buildPalette(256))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = q.quantize(img)
	}
}

func BenchmarkGifWriterStaticFrames(b *testing.B) {
	img := benchFrameRGBA(1280, 720)
	base := time.Unix(0, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		w, _ := NewGifWriter(&buf, 1280, 720, GifOptions{Colors: 256})
		_ = w.AddFrame(img, base)
		_ = w.AddFrame(img, base.Add(125*time.Millisecond))
		_ = w.Close(base.Add(250 * time.Millisecond))
	}
}
