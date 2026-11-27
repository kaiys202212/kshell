package capture

import (
	"bufio"
	"bytes"
	"compress/lzw"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"io"
	"time"
)

// 流式 GIF89a 写入器：逐帧编码，只在内存里保留一帧待写（帧合并用），
// 不缓存全部帧——10s/8fps/1080p 若整段驻留需要约 1GB，流式后为常量。
// 调色板取标准库 Plan9（256 色），量化用固定 Bayer 抖动 + RGB555 有界缓存，
// 避免逐帧 Floyd–Steinberg 的高 CPU 与重复量化。

// GifOptions 是编码参数。
type GifOptions struct {
	Loop bool
	// Colors 只接受 16/64/256：16/64 取 Plan9 前 N 色（近似），256 为完整调色板。
	Colors int
}

// GifWriter 是流式写入器；Close 之前必须至少写入过一帧才有意义。
type GifWriter struct {
	w       *bufio.Writer
	width   int
	height  int
	palette colorPalette

	quantizer  *rgb555Quantizer
	quantizeFn func(*image.RGBA) *image.Paletted

	pending   *image.RGBA
	pendingAt time.Time
	firstAt   time.Time
	writtenCS int // 已写出的累计延迟（1/100s）

	closed bool
}

type colorPalette = color.Palette

// NewGifWriter 写头部、逻辑屏描述与循环扩展；frame 尺寸必须与构造尺寸一致。
func NewGifWriter(w io.Writer, width, height int, opts GifOptions) (*GifWriter, error) {
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 {
		return nil, fmt.Errorf("err.capture.gif_size_invalid|%dx%d", width, height)
	}
	pal := buildPalette(opts.Colors)
	g := &GifWriter{w: bufio.NewWriter(w), width: width, height: height, palette: pal}
	g.quantizer = newRGB555Quantizer(pal)
	g.quantizeFn = g.quantizer.quantize
	if err := g.writeHeader(opts.Loop); err != nil {
		return nil, err
	}
	return g, nil
}

func buildPalette(colors int) colorPalette {
	base := palette.Plan9
	switch colors {
	case 16:
		return append(colorPalette(nil), base[:16]...)
	case 64:
		return append(colorPalette(nil), base[:64]...)
	default:
		return append(colorPalette(nil), base...)
	}
}

func (g *GifWriter) writeHeader(loop bool) error {
	if _, err := g.w.WriteString("GIF89a"); err != nil {
		return err
	}
	var lsd [7]byte
	binary.LittleEndian.PutUint16(lsd[0:], uint16(g.width))
	binary.LittleEndian.PutUint16(lsd[2:], uint16(g.height))
	lsd[4] = 0x70 // 无全局色表；色彩分辨率 8 位
	if _, err := g.w.Write(lsd[:]); err != nil {
		return err
	}
	if loop {
		// NETSCAPE2.0 循环扩展：loop count 0 = 无限。
		if _, err := g.w.Write([]byte{0x21, 0xFF, 0x0B}); err != nil {
			return err
		}
		if _, err := g.w.WriteString("NETSCAPE2.0"); err != nil {
			return err
		}
		if _, err := g.w.Write([]byte{0x03, 0x01, 0x00, 0x00, 0x00}); err != nil {
			return err
		}
	}
	return nil
}

// AddFrame 按真实采集时间追加一帧。与待写帧逻辑像素相同则只延长显示，
// 不量化、不分配 Paletted、不压缩——静态界面排查场景体积与 CPU 收益极大。
func (g *GifWriter) AddFrame(img *image.RGBA, at time.Time) error {
	if g.closed {
		return fmt.Errorf("err.capture.gif_writer_closed")
	}
	if img == nil {
		return fmt.Errorf("err.capture.gif_frame_nil")
	}
	if img.Bounds().Dx() != g.width || img.Bounds().Dy() != g.height {
		return fmt.Errorf("err.capture.gif_size_mismatch|帧 %dx%d != %dx%d",
			img.Bounds().Dx(), img.Bounds().Dy(), g.width, g.height)
	}
	if g.pending == nil {
		g.firstAt = at
		g.pending = img
		g.pendingAt = at
		return nil
	}
	if sameRGBA(g.pending, img) {
		// 只更新显示结束时间；不量化、不分配 Paletted、不跑 LZW。
		g.pendingAt = at
		return nil
	}
	// 新帧到达：待写帧的显示结束时间就是新帧的时间戳。
	if err := g.writePending(at); err != nil {
		return err
	}
	g.pending = img
	g.pendingAt = at
	return nil
}

// Close 以 endAt（不早于最后一帧时间戳）结束最后一帧并写文件结束符。
func (g *GifWriter) Close(endAt time.Time) error {
	if g.closed {
		return nil
	}
	g.closed = true
	if g.pending != nil {
		writeAt := endAt
		if g.pendingAt.After(writeAt) {
			writeAt = g.pendingAt
		}
		if err := g.writePending(writeAt); err != nil {
			return err
		}
	}
	if _, err := g.w.Write([]byte{0x3B}); err != nil {
		return err
	}
	return g.w.Flush()
}

// writePending 按目标时间写出待写帧并清空。目标优先用累计时间轴换算，
// 避免固定 fps 的整数延迟造成长录漂移；GIF 下限 2cs。
func (g *GifWriter) writePending(at time.Time) error {
	if g.pending == nil {
		return nil
	}
	targetCS := centisecondsSince(g.firstAt, at)
	delay := targetCS - g.writtenCS
	if delay < 2 {
		delay = 2
	}
	pal := g.quantizeFn(g.pending)
	if err := g.writeFrame(pal, delay); err != nil {
		return err
	}
	g.writtenCS += delay
	g.pending = nil
	return nil
}

// centisecondsSince 返回 at 相对 first 的 1/100s 数（四舍五入，负值按 0）。
func centisecondsSince(first, at time.Time) int {
	d := at.Sub(first)
	if d <= 0 {
		return 0
	}
	return int((d + 5*time.Millisecond) / (10 * time.Millisecond))
}

func (g *GifWriter) writeFrame(f *image.Paletted, delayCS int) error {
	// Graphic Control Extension：disposal=1（保留），无透明色。
	if _, err := g.w.Write([]byte{0x21, 0xF9, 0x04, 0x04}); err != nil {
		return err
	}
	var delay [2]byte
	binary.LittleEndian.PutUint16(delay[:], uint16(minInt(delayCS, 65535)))
	if _, err := g.w.Write(delay[:]); err != nil {
		return err
	}
	if _, err := g.w.Write([]byte{0x00, 0x00}); err != nil { // 透明色索引 + 块结束
		return err
	}

	// Image Descriptor：全帧 + 局部色表(256/64/16 按实际长度向上取 2 的幂)。
	if _, err := g.w.Write([]byte{0x2C}); err != nil {
		return err
	}
	var desc [9]byte
	binary.LittleEndian.PutUint16(desc[0:], 0) // left
	binary.LittleEndian.PutUint16(desc[2:], 0) // top
	binary.LittleEndian.PutUint16(desc[4:], uint16(g.width))
	binary.LittleEndian.PutUint16(desc[6:], uint16(g.height))
	desc[8] = lctPacked(len(g.palette))
	if _, err := g.w.Write(desc[:]); err != nil {
		return err
	}

	// 局部色表：长度必须是 2 的幂，不足补零。
	tableLen := 1 << (desc[8]&0x07 + 1)
	table := make([]byte, tableLen*3)
	for i, c := range g.palette {
		if i*3+2 >= len(table) {
			break
		}
		rgba := color.RGBAModel.Convert(c).(color.RGBA)
		table[i*3], table[i*3+1], table[i*3+2] = rgba.R, rgba.G, rgba.B
	}
	if _, err := g.w.Write(table); err != nil {
		return err
	}

	if _, err := g.w.Write([]byte{0x08}); err != nil { // LZW 最小码长
		return err
	}
	bw := &subBlockWriter{w: g.w}
	lz := lzw.NewWriter(bw, lzw.LSB, 8)
	if _, err := lz.Write(f.Pix); err != nil {
		return err
	}
	if err := lz.Close(); err != nil {
		return err
	}
	return bw.Close()
}

// lctPacked 计算 Image Descriptor 的局部色表字段：标志位 + 尺寸指数。
func lctPacked(n int) byte {
	exp := byte(0)
	for (1<<(exp+1)) < n && exp < 7 {
		exp++
	}
	return 0x80 | exp
}

// subBlockWriter 把 LZW 输出按 ≤255 字节分包（GIF 数据子块格式）。
type subBlockWriter struct {
	w   *bufio.Writer
	buf [255]byte
	n   int
}

func (s *subBlockWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := copy(s.buf[s.n:], p)
		s.n += n
		p = p[n:]
		written += n
		if s.n == 255 {
			if err := s.flush(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (s *subBlockWriter) flush() error {
	if s.n == 0 {
		return nil
	}
	if _, err := s.w.Write([]byte{byte(s.n)}); err != nil {
		return err
	}
	if _, err := s.w.Write(s.buf[:s.n]); err != nil {
		return err
	}
	s.n = 0
	return nil
}

// Close 写出剩余数据与块终止符 0x00。
func (s *subBlockWriter) Close() error {
	if err := s.flush(); err != nil {
		return err
	}
	_, err := s.w.Write([]byte{0x00})
	return err
}

// sameRGBA 逐行比较逻辑像素（width*4），忽略 Stride 差异与行尾 padding。
func sameRGBA(a, b *image.RGBA) bool {
	if a == nil || b == nil {
		return false
	}
	ab, bb := a.Bounds(), b.Bounds()
	w, h := ab.Dx(), ab.Dy()
	if bb.Dx() != w || bb.Dy() != h {
		return false
	}
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		ao := a.PixOffset(ab.Min.X, ab.Min.Y+y)
		bo := b.PixOffset(bb.Min.X, bb.Min.Y+y)
		if !bytes.Equal(a.Pix[ao:ao+rowBytes], b.Pix[bo:bo+rowBytes]) {
			return false
		}
	}
	return true
}
