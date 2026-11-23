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
	"image/draw"
	"io"
)

// 流式 GIF89a 写入器：逐帧编码，只在内存里保留一帧待写（延迟合并用），
// 不缓存全部帧——10s/8fps/1080p 若整段驻留需要约 1GB，流式后为常量。
// 调色板取标准库 Plan9（256 色），抖动交给 image/draw.FloydSteinberg。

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

	pending      *image.Paletted
	pendingDelay int // 单位 1/100s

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

// AddFrame 追加一帧（delayCS 单位 1/100 秒）。
// 与待写帧完全相同则只累加延迟——静态界面排查场景体积收益极大。
func (g *GifWriter) AddFrame(img *image.RGBA, delayCS int) error {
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
	if delayCS < 2 {
		delayCS = 2 // GIF 规范建议下限，0/1 会被部分播放器提速
	}
	pal := toPaletted(img, g.palette)
	if g.pending == nil {
		g.pending, g.pendingDelay = pal, delayCS
		return nil
	}
	if samePaletted(g.pending, pal) {
		g.pendingDelay += delayCS
		return nil
	}
	if err := g.writeFrame(g.pending, g.pendingDelay); err != nil {
		return err
	}
	g.pending, g.pendingDelay = pal, delayCS
	return nil
}

// Close 写出最后一帧与文件结束符。
func (g *GifWriter) Close() error {
	if g.closed {
		return nil
	}
	g.closed = true
	if g.pending != nil {
		if err := g.writeFrame(g.pending, g.pendingDelay); err != nil {
			return err
		}
		g.pending = nil
	}
	if _, err := g.w.Write([]byte{0x3B}); err != nil {
		return err
	}
	return g.w.Flush()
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

// toPaletted 用 Floyd-Steinberg 抖动把 RGBA 映射到固定调色板。
func toPaletted(src *image.RGBA, pal colorPalette) *image.Paletted {
	b := src.Bounds()
	dst := image.NewPaletted(b, pal)
	draw.FloydSteinberg.Draw(dst, b, src, b.Min)
	return dst
}

func samePaletted(a, b *image.Paletted) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return false
	}
	return bytes.Equal(a.Pix, b.Pix)
}
