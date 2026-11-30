//go:build windows

package capture

import (
	"fmt"
	"image"
	"sort"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows GDI 抓帧：CreateDC("DISPLAY") + BitBlt + GetDIBits。
// 进程按 PerMonitorV2 声明（build/windows/wails.exe.manifest），因此这里拿到的
// 全部是物理像素坐标，虚拟屏可为负；不做任何 DPI 换算。

var (
	modUser32 = windows.NewLazySystemDLL("user32.dll")
	modGdi32  = windows.NewLazySystemDLL("gdi32.dll")
	modShcore = windows.NewLazySystemDLL("shcore.dll")

	procEnumDisplayMonitors = modUser32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = modUser32.NewProc("GetMonitorInfoW")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procGetCursorInfo       = modUser32.NewProc("GetCursorInfo")
	procDrawIconEx          = modUser32.NewProc("DrawIconEx")
	procGetSystemMetrics    = modUser32.NewProc("GetSystemMetrics")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")

	procCreateDCW              = modGdi32.NewProc("CreateDCW")
	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procGetDIBits              = modGdi32.NewProc("GetDIBits")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")

	procGetDpiForMonitor = modShcore.NewProc("GetDpiForMonitor")
)

const (
	srcCopy     = 0x00CC0020
	captureBlt  = 0x40000000
	dibRGBColor = 0
	biRGB       = 0

	monitorInfoFPrimary = 0x1
	cursorShowing       = 0x1
	diNormal            = 0x3
	smCXCursor          = 13
	smCYCursor          = 14

	// MDT_EFFECTIVE_DPI：返回该显示器的有效 DPI（受系统缩放置影响）。
	mdtEffectiveDPI = 0
)

type rect32 struct {
	Left, Top, Right, Bottom int32
}

func (r rect32) rect() Rect {
	return Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect32
	RcWork    rect32
	DwFlags   uint32
}

type point32 struct{ X, Y int32 }

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

// bitmapInfo 保留 3 个颜色掩码槽位：BI_RGB 32bpp 不用，但保持结构体尺寸正确。
type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [3]uint32
}

type cursorInfo struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos point32
}

type systemCapturer struct{}

// Monitors 枚举显示器，主屏在前；DPI 取 shcore（失败则 0 表示未知）。
func (systemCapturer) Monitors() ([]Monitor, error) {
	ms, err := enumMonitors()
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, fmt.Errorf("%w|EnumDisplayMonitors 未返回任何显示器", ErrNoMonitor)
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Primary && !ms[j].Primary })
	return ms, nil
}

// syscall 回调在进程内有数量上限（约 2000 个），必须包级单例只创建一次：
// 截图/录制都会反复枚举显示器，每次 NewCallback 会让长驻进程最终 panic。
var (
	enumMonitorsProc = windows.NewCallback(enumMonitorsImpl)
	enumMonitorsMu   sync.Mutex
	enumMonitorsCut  []Monitor
)

func enumMonitorsImpl(hMon uintptr, _ uintptr, _ unsafe.Pointer, _ uintptr) uintptr {
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	if r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return 1 // 跳过该显示器，继续枚举
	}
	b := mi.RcMonitor.rect()
	if b.Empty() {
		return 1
	}
	work := mi.RcWork.rect()
	if work.Empty() {
		work = b // 拿不到工作区就回落为整屏
	}
	enumMonitorsCut = append(enumMonitorsCut, Monitor{
		ID:       fmt.Sprintf("mon-%d", len(enumMonitorsCut)),
		Bounds:   b,
		WorkArea: work,
		Primary:  mi.DwFlags&monitorInfoFPrimary != 0,
		Scale:    monitorScale(hMon),
	})
	return 1
}

// enumMonitors 枚举显示器，主屏在前。枚举全程持锁（回调在 EnumDisplayMonitors
// 内同步执行，同一时刻只会有一轮枚举）。
func enumMonitors() ([]Monitor, error) {
	enumMonitorsMu.Lock()
	defer enumMonitorsMu.Unlock()
	enumMonitorsCut = enumMonitorsCut[:0]
	if r, _, err := procEnumDisplayMonitors.Call(0, 0, enumMonitorsProc, 0); r == 0 {
		return nil, fmt.Errorf("%w|EnumDisplayMonitors: %v", ErrNoMonitor, err)
	}
	out := append([]Monitor(nil), enumMonitorsCut...)
	return out, nil
}

// monitorScale 返回显示器有效缩放（如 1.5）；shcore 不可用或失败返回 0（未知）。
func monitorScale(hMon uintptr) float64 {
	var dx, dy uint32
	r, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffectiveDPI,
		uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)))
	if r != 0 || dx == 0 {
		return 0
	}
	return float64(dx) / 96.0
}

// CursorPosition 返回光标屏幕坐标（物理像素，可为负）。
func (systemCapturer) CursorPosition() (image.Point, error) {
	var pt point32
	if r, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return image.Point{}, fmt.Errorf("%w|GetCursorPos: %v", ErrCaptureFailed, err)
	}
	return image.Point{X: int(pt.X), Y: int(pt.Y)}, nil
}

// Capture 抓取指定物理像素矩形；includeCursor 时在帧内叠加绘制光标。
func (s systemCapturer) Capture(r Rect, includeCursor bool) (*Frame, error) {
	if r.Empty() {
		return nil, fmt.Errorf("%w|宽高必须为正: %+v", ErrInvalidRegion, r)
	}
	driver, err := windows.UTF16PtrFromString("DISPLAY")
	if err != nil {
		return nil, err
	}
	srcDC, _, err := procCreateDCW.Call(uintptr(unsafe.Pointer(driver)), 0, 0, 0)
	if srcDC == 0 {
		return nil, fmt.Errorf("%w|CreateDC(DISPLAY): %v", ErrCaptureFailed, err)
	}
	// CreateDC 建出的 DC 必须 DeleteDC（ReleaseDC 只适用于 GetDC），否则每帧泄漏。
	defer procDeleteDC.Call(srcDC)

	memDC, _, err := procCreateCompatibleDC.Call(srcDC)
	if memDC == 0 {
		return nil, fmt.Errorf("%w|CreateCompatibleDC: %v", ErrCaptureFailed, err)
	}
	defer procDeleteDC.Call(memDC)

	bmp, _, err := procCreateCompatibleBitmap.Call(srcDC, uintptr(r.W), uintptr(r.H))
	if bmp == 0 {
		return nil, fmt.Errorf("%w|CreateCompatibleBitmap %dx%d: %v", ErrCaptureFailed, r.W, r.H, err)
	}
	old, _, _ := procSelectObject.Call(memDC, bmp)
	defer func() {
		procSelectObject.Call(memDC, old)
		procDeleteObject.Call(bmp)
	}()

	// CAPTUREBLT 让分层窗口（部分工具/播放器）也被包含。
	r2, _, bltErr := procBitBlt.Call(memDC, 0, 0, uintptr(r.W), uintptr(r.H), srcDC,
		uintptr(r.X), uintptr(r.Y), srcCopy|captureBlt)
	if r2 == 0 {
		return nil, fmt.Errorf("%w|BitBlt %+v: %v", ErrCaptureFailed, r, bltErr)
	}
	if includeCursor {
		drawCursor(memDC, r)
	}
	// 真实采样时间在像素取回/转换前锁定，避免把编码耗时算进帧间隔。
	capturedAt := time.Now()

	bi := bitmapInfo{Header: bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(r.W),
		BiHeight:      -int32(r.H), // 负高 = top-down，省一次翻转
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}}
	buf := make([]byte, r.W*r.H*4)
	// GetDIBits 要求位图未被选入 DC：先恢复原对象，取完像素再交给 defer 释放。
	procSelectObject.Call(memDC, old)
	got, _, dibErr := procGetDIBits.Call(memDC, bmp, 0, uintptr(r.H),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColor)
	if got == 0 {
		return nil, fmt.Errorf("%w|GetDIBits %+v: %v", ErrCaptureFailed, r, dibErr)
	}

	img := image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	for y := 0; y < r.H; y++ {
		src := buf[y*r.W*4:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < r.W; x++ {
			i := x * 4
			dst[i] = src[i+2]
			dst[i+1] = src[i+1]
			dst[i+2] = src[i]
			dst[i+3] = 255
		}
	}
	return &Frame{Image: img, Bounds: r, CapturedAt: capturedAt}, nil
}

// drawCursor 在内存 DC 上按屏幕坐标叠加光标图标。
func drawCursor(memDC uintptr, r Rect) {
	var ci cursorInfo
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	if res, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); res == 0 {
		return
	}
	if ci.Flags&cursorShowing == 0 || ci.HCursor == 0 {
		return
	}
	cx, _, _ := procGetSystemMetrics.Call(smCXCursor)
	cy, _, _ := procGetSystemMetrics.Call(smCYCursor)
	x := int(ci.PtScreenPos.X) - r.X
	y := int(ci.PtScreenPos.Y) - r.Y
	if x <= -int(cx) || y <= -int(cy) || x >= r.W || y >= r.H {
		return // 光标不在抓取范围内
	}
	procDrawIconEx.Call(memDC, uintptr(x), uintptr(y), ci.HCursor, cx, cy, 0, 0, diNormal)
}
