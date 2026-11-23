package capture

import (
	"bytes"
	"image"
	"image/gif"
	"testing"
	"time"
)

func frameRGBA(w, h int, r, g, b uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, 255
	}
	return img
}

func decodeGIF(t *testing.T, data []byte) *gif.GIF {
	t.Helper()
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeAll: %v", err)
	}
	return g
}

func TestGifWriterRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewGifWriter(&buf, 8, 6, GifOptions{Loop: true, Colors: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddFrame(frameRGBA(8, 6, 255, 0, 0), 8); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFrame(frameRGBA(8, 6, 0, 0, 255), 8); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 2 {
		t.Fatalf("帧数 = %d want 2", len(got.Image))
	}
	if got.Config.Width != 8 || got.Config.Height != 6 {
		t.Fatalf("尺寸 = %dx%d", got.Config.Width, got.Config.Height)
	}
	if len(got.Delay) != 2 || got.Delay[0] != 8 {
		t.Fatalf("延迟 = %v", got.Delay)
	}
	if got.LoopCount != 0 {
		t.Fatalf("LoopCount = %d（0 表示无限循环）", got.LoopCount)
	}
	// 抽样颜色：第一帧红、第二帧蓝（抖动可能带来轻微偏差，允许一定误差）。
	r, _, _, _ := got.Image[0].At(4, 3).RGBA()
	if r>>8 < 200 {
		t.Fatalf("第一帧应接近红色: R=%d", r>>8)
	}
	_, _, b, _ := got.Image[1].At(4, 3).RGBA()
	if b>>8 < 200 {
		t.Fatalf("第二帧应接近蓝色: B=%d", b>>8)
	}
}

func TestGifWriterMergesIdenticalFrames(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 256})
	frame := frameRGBA(4, 4, 10, 20, 30)
	for i := 0; i < 3; i++ {
		if err := w.AddFrame(frame, 8); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 1 {
		t.Fatalf("相同帧应合并，实际 %d 帧", len(got.Image))
	}
	if got.Delay[0] != 24 {
		t.Fatalf("合并后延迟 = %d want 24", got.Delay[0])
	}
}

func TestGifWriterRejectsSizeMismatch(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{})
	err := w.AddFrame(frameRGBA(5, 4, 0, 0, 0), 8)
	if err == nil {
		t.Fatal("尺寸不一致应报错")
	}
}

func TestGifWriterColorsVariants(t *testing.T) {
	for _, colors := range []int{16, 64, 256} {
		var buf bytes.Buffer
		w, err := NewGifWriter(&buf, 6, 4, GifOptions{Loop: false, Colors: colors})
		if err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		if err := w.AddFrame(frameRGBA(6, 4, 128, 128, 128), 5); err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		got := decodeGIF(t, buf.Bytes())
		if len(got.Image) != 1 {
			t.Fatalf("colors=%d 帧数 = %d", colors, len(got.Image))
		}
		if got.LoopCount != -1 && got.LoopCount != 0 {
			// 不写循环扩展时 DecodeAll 的 LoopCount 语义由实现决定，这里只要求可解码。
			t.Logf("colors=%d LoopCount=%d", colors, got.LoopCount)
		}
	}
}

func TestGifWriterLargeFrameStreams(t *testing.T) {
	// 640x480 两帧：验证 LZW 子块分包在 >255 字节时正确解码。
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 640, 480, GifOptions{Loop: true, Colors: 256})
	if err := w.AddFrame(frameRGBA(640, 480, 30, 60, 90), 10); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFrame(frameRGBA(640, 480, 200, 10, 10), 10); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 2 {
		t.Fatalf("帧数 = %d", len(got.Image))
	}
	t.Logf("编码 640x480x2 用时 %v 字节 %d", time.Since(start), buf.Len())
}
