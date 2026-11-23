//go:build windows

package desktop

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestBuildDIBHeaderAndSize(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	dib := buildDIB(img)
	wantLen := 40 + 3*2*4
	if len(dib) != wantLen {
		t.Fatalf("DIB 长度 = %d want %d（行宽必须 4 字节对齐且无额外缓冲）", len(dib), wantLen)
	}
	if got := binary.LittleEndian.Uint32(dib[0:]); got != 40 {
		t.Fatalf("biSize = %d", got)
	}
	if got := int32(binary.LittleEndian.Uint32(dib[4:])); got != 3 {
		t.Fatalf("biWidth = %d", got)
	}
	if got := int32(binary.LittleEndian.Uint32(dib[8:])); got != 2 {
		t.Fatalf("biHeight = %d（应为正数 bottom-up）", got)
	}
	if got := binary.LittleEndian.Uint16(dib[12:]); got != 1 {
		t.Fatalf("biPlanes = %d", got)
	}
	if got := binary.LittleEndian.Uint16(dib[14:]); got != 32 {
		t.Fatalf("biBitCount = %d", got)
	}
	if got := binary.LittleEndian.Uint32(dib[16:]); got != 0 {
		t.Fatalf("biCompression = %d want BI_RGB", got)
	}
}

func TestBuildDIBRoundTripsThroughDibToPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	// 顶行红、底行蓝，用于验证 bottom-up 行序。
	for x := 0; x < 4; x++ {
		img.Set(x, 0, color.RGBA{R: 255, A: 255})
		img.Set(x, 2, color.RGBA{B: 255, A: 255})
	}
	gotPNG, err := dibToPNG(buildDIB(img))
	if err != nil {
		t.Fatalf("dibToPNG: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(gotPNG))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	r, _, _, _ := decoded.At(0, 0).RGBA()
	if r>>8 != 255 {
		t.Fatalf("顶行应为红色，got R=%d", r>>8)
	}
	rr, gg, bb, _ := decoded.At(0, 2).RGBA()
	if rr>>8 != 0 || gg>>8 != 0 || bb>>8 != 255 {
		t.Fatalf("底行应为蓝色，got R=%d G=%d B=%d", rr>>8, gg>>8, bb>>8)
	}
}

func TestWriteClipboardBundleEmpty(t *testing.T) {
	if err := writeClipboardBundle(ClipboardBundle{}); err == nil {
		t.Fatal("空 bundle 应报错")
	}
}

// 真机用例：写入后读回校验多格式共存。会写系统剪贴板，故默认跳过——
// go test ./... 不应改动开发者正在用的剪贴板；显式设置 KSHELL_CLIPBOARD_TEST=1 才跑。
func TestWriteClipboardBundleRealMachine(t *testing.T) {
	if os.Getenv("KSHELL_CLIPBOARD_TEST") != "1" {
		t.Skip("设置 KSHELL_CLIPBOARD_TEST=1 才运行（测试会改动系统剪贴板）")
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	dib := buildDIB(img)
	pm, err := encodePNG(img)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeClipboardBundle(ClipboardBundle{DIB: dib, PNG: pm, Files: []string{`C:\Windows\notepad.exe`}}); err != nil {
		t.Skipf("当前环境无法写剪贴板: %v", err)
	}
	defer func() { _, _, _ = procEmptyClipboard.Call() }()

	if !formatAvailable(cfDIB) {
		t.Fatal("CF_DIB 未写入")
	}
	if !formatAvailable(uint32(pngFormatID())) {
		t.Fatal("PNG 注册格式未写入")
	}
	if !formatAvailable(cfHDROP) {
		t.Fatal("CF_HDROP 未写入")
	}
}
