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

func gradientRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*4
			img.Pix[i] = uint8(x * 255 / maxInt(w-1, 1))
			img.Pix[i+1] = uint8(y * 255 / maxInt(h-1, 1))
			img.Pix[i+2] = uint8((x*37 + y*73) & 0xFF)
			img.Pix[i+3] = 255
		}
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

func checkDelays(t *testing.T, got, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("延迟数 = %d want %d（%v）", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("延迟[%d] = %d want %d（全部 %v）", i, got[i], want[i], got)
		}
	}
}

func TestGifWriterRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewGifWriter(&buf, 8, 6, GifOptions{Loop: true, Colors: 256})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(0, 0)
	if err := w.AddFrame(frameRGBA(8, 6, 255, 0, 0), base); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFrame(frameRGBA(8, 6, 0, 0, 255), base.Add(80*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(base.Add(160 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 2 {
		t.Fatalf("帧数 = %d want 2", len(got.Image))
	}
	if got.Config.Width != 8 || got.Config.Height != 6 {
		t.Fatalf("尺寸 = %dx%d", got.Config.Width, got.Config.Height)
	}
	checkDelays(t, got.Delay, []int{8, 8})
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
	base := time.Unix(0, 0)
	for i := 0; i < 3; i++ {
		if err := w.AddFrame(frame, base.Add(time.Duration(i)*80*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(240 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 1 {
		t.Fatalf("相同帧应合并，实际 %d 帧", len(got.Image))
	}
	checkDelays(t, got.Delay, []int{24})
}

func TestGifWriterRejectsSizeMismatch(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{})
	err := w.AddFrame(frameRGBA(5, 4, 0, 0, 0), time.Unix(0, 0))
	if err == nil {
		t.Fatal("尺寸不一致应报错")
	}
}

func TestGifWriterColorsVariants(t *testing.T) {
	for _, colors := range []int{16, 64, 256} {
		var buf bytes.Buffer
		w, err := NewGifWriter(&buf, 32, 24, GifOptions{Loop: false, Colors: colors})
		if err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		base := time.Unix(0, 0)
		if err := w.AddFrame(gradientRGBA(32, 24), base); err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		if err := w.Close(base.Add(50 * time.Millisecond)); err != nil {
			t.Fatalf("colors=%d: %v", colors, err)
		}
		got := decodeGIF(t, buf.Bytes())
		if len(got.Image) != 1 {
			t.Fatalf("colors=%d 帧数 = %d", colors, len(got.Image))
		}
		palLen := len(got.Image[0].Palette)
		if palLen < colors {
			t.Fatalf("colors=%d 解码调色板仅 %d 色", colors, palLen)
		}
		for i, idx := range got.Image[0].Pix {
			if int(idx) >= colors || int(idx) >= palLen {
				t.Fatalf("colors=%d 像素 %d 索引 %d 越界（调色板 %d）", colors, i, idx, palLen)
			}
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
	base := time.Unix(0, 0)
	if err := w.AddFrame(frameRGBA(640, 480, 30, 60, 90), base); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFrame(frameRGBA(640, 480, 200, 10, 10), base.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := w.Close(base.Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 2 {
		t.Fatalf("帧数 = %d", len(got.Image))
	}
	checkDelays(t, got.Delay, []int{10, 10})
	t.Logf("编码 640x480x2 用时 %v 字节 %d", time.Since(start), buf.Len())
}

func TestGifWriterAbsoluteTimeline(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 256})
	base := time.Unix(0, 0)
	frames := []*image.RGBA{
		frameRGBA(4, 4, 255, 0, 0),
		frameRGBA(4, 4, 0, 255, 0),
		frameRGBA(4, 4, 0, 0, 255),
		frameRGBA(4, 4, 255, 255, 255),
	}
	for i, f := range frames {
		if err := w.AddFrame(f, base.Add(time.Duration(i)*125*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	checkDelays(t, got.Delay, []int{13, 12, 13, 12})
	total := 0
	for _, d := range got.Delay {
		total += d
	}
	if total != 50 {
		t.Fatalf("总延迟 = %d want 50", total)
	}
}

func TestGifWriterMergesRepeatedFramesOnTimeline(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 256})
	base := time.Unix(0, 0)
	a := frameRGBA(4, 4, 200, 10, 10)
	b := frameRGBA(4, 4, 10, 10, 200)
	steps := []struct {
		at    time.Duration
		frame *image.RGBA
	}{
		{0, a},
		{125 * time.Millisecond, a},
		{250 * time.Millisecond, b},
		{375 * time.Millisecond, b},
	}
	for _, s := range steps {
		if err := w.AddFrame(s.frame, base.Add(s.at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	if len(got.Image) != 2 {
		t.Fatalf("重复帧应合并为 2 张，实际 %d", len(got.Image))
	}
	checkDelays(t, got.Delay, []int{25, 25})
}

func TestGifWriterCumulativeRounding(t *testing.T) {
	// 15fps 的整数毫秒时间点：延迟必须按累计时间四舍五入，而不是全局取整加速。
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 256})
	base := time.Unix(0, 0)
	frames := []*image.RGBA{
		frameRGBA(4, 4, 255, 0, 0),
		frameRGBA(4, 4, 0, 255, 0),
		frameRGBA(4, 4, 0, 0, 255),
		frameRGBA(4, 4, 255, 255, 255),
	}
	stamps := []time.Duration{0, 66 * time.Millisecond, 133 * time.Millisecond, 200 * time.Millisecond}
	for i, f := range frames {
		if err := w.AddFrame(f, base.Add(stamps[i])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(267 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	checkDelays(t, got.Delay, []int{7, 6, 7, 7})
	total := 0
	for _, d := range got.Delay {
		total += d
	}
	if total != 27 {
		t.Fatalf("总延迟 = %d want 27", total)
	}
}

func TestGifWriterQuantizesIdenticalFramesOnlyOnce(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 16})
	calls := 0
	orig := w.quantizeFn
	w.quantizeFn = func(img *image.RGBA) *image.Paletted {
		calls++
		return orig(img)
	}
	frame := frameRGBA(4, 4, 10, 20, 30)
	base := time.Unix(0, 0)
	for i := 0; i < 4; i++ {
		if err := w.AddFrame(frame, base.Add(time.Duration(i)*125*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("相同帧应只量化一次，实际 %d 次", calls)
	}
}

func TestGifWriterQuantizesEachUniqueFrameOnce(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Loop: true, Colors: 16})
	calls := 0
	orig := w.quantizeFn
	w.quantizeFn = func(img *image.RGBA) *image.Paletted {
		calls++
		return orig(img)
	}
	base := time.Unix(0, 0)
	frames := []*image.RGBA{
		frameRGBA(4, 4, 255, 0, 0),
		frameRGBA(4, 4, 0, 255, 0),
		frameRGBA(4, 4, 0, 0, 255),
	}
	for i, f := range frames {
		if err := w.AddFrame(f, base.Add(time.Duration(i)*100*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(base.Add(300 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if calls != len(frames) {
		t.Fatalf("三个不同帧应各量化一次，实际 %d 次", calls)
	}
}

func TestRGBAEqualUsesStride(t *testing.T) {
	a := frameRGBA(3, 2, 12, 34, 56)
	parent := image.NewRGBA(image.Rect(0, 0, 8, 2))
	copy(parent.Pix[0:3*4], a.Pix[0:3*4])
	copy(parent.Pix[parent.Stride:parent.Stride+3*4], a.Pix[a.Stride:a.Stride+3*4])
	// 行尾 padding 故意与逻辑像素不同，比较时必须忽略。
	for y := 0; y < 2; y++ {
		for i := 3 * 4; i < parent.Stride; i++ {
			parent.Pix[y*parent.Stride+i] = 0xAA
		}
	}
	b := parent.SubImage(image.Rect(0, 0, 3, 2)).(*image.RGBA)
	if b.Stride == a.Stride {
		t.Fatal("测试前提失败：Stride 应不同")
	}
	if !sameRGBA(a, b) {
		t.Fatal("忽略 stride padding 后逻辑像素相同应判定相等")
	}
	parent.Pix[3*4] = 0x55
	if !sameRGBA(a, b) {
		t.Fatal("padding 不应参与比较")
	}
	b.Pix[1*4] ^= 0xFF
	if sameRGBA(a, b) {
		t.Fatal("逻辑像素不同应判定不等")
	}
}

func TestRGBAEqualHandlesNonZeroBounds(t *testing.T) {
	parent := image.NewRGBA(image.Rect(0, 0, 8, 4))
	left := parent.SubImage(image.Rect(1, 1, 4, 3)).(*image.RGBA)
	right := parent.SubImage(image.Rect(4, 1, 7, 3)).(*image.RGBA)
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			v := uint8(x*40 + y*10)
			i := (1+y)*parent.Stride + (1+x)*4
			parent.Pix[i], parent.Pix[i+1], parent.Pix[i+2], parent.Pix[i+3] = v, v, v, 255
			j := (1+y)*parent.Stride + (4+x)*4
			parent.Pix[j], parent.Pix[j+1], parent.Pix[j+2], parent.Pix[j+3] = v, v, v, 255
		}
	}
	if !sameRGBA(left, right) {
		t.Fatal("不同 Min/Stride 但逻辑像素相同应判定相等")
	}
}

func TestGifWriterSingleFrameMinDelay(t *testing.T) {
	var buf bytes.Buffer
	w, _ := NewGifWriter(&buf, 4, 4, GifOptions{Colors: 256})
	base := time.Unix(0, 0)
	if err := w.AddFrame(frameRGBA(4, 4, 1, 2, 3), base); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(base.Add(10 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	got := decodeGIF(t, buf.Bytes())
	checkDelays(t, got.Delay, []int{2})
}
