//go:build windows

package desktop

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	cfHDROP       = 15
	cfDIB         = 8
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procOpenClipboard              = modUser32.NewProc("OpenClipboard")
	procCloseClipboard             = modUser32.NewProc("CloseClipboard")
	procIsClipboardFormatAvailable = modUser32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardData           = modUser32.NewProc("GetClipboardData")
	procRegisterClipboardFormatW   = modUser32.NewProc("RegisterClipboardFormatW")
	procGlobalLock                 = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock               = modKernel32.NewProc("GlobalUnlock")
	procGlobalSize                 = modKernel32.NewProc("GlobalSize")
	procGlobalAlloc                = modKernel32.NewProc("GlobalAlloc")
	procGlobalFree                 = modKernel32.NewProc("GlobalFree")
	procEmptyClipboard             = modUser32.NewProc("EmptyClipboard")
	procSetClipboardData           = modUser32.NewProc("SetClipboardData")
	procDragQueryFileW             = modShell32.NewProc("DragQueryFileW")
)

func readClipboardSnapshot() (clipboardSnapshot, error) {
	if err := openClipboardRetry(); err != nil {
		return clipboardSnapshot{}, err
	}
	defer procCloseClipboard.Call()

	var snap clipboardSnapshot
	if files, err := clipboardFiles(); err == nil {
		snap.Files = files
	}
	if text, err := clipboardUnicodeText(); err == nil {
		snap.Text = text
	}
	if png, err := clipboardPNG(); err == nil {
		snap.PNG = png
	}
	return snap, nil
}

func init() {
	// 文件树粘贴用的注入点：同一打开周期读 HDROP + Preferred DropEffect，
	// 保证「剪切」语义（资源管理器剪切后 DropEffect=DROPEFFECT_MOVE）不丢。
	readClipboardFilesFn = func() ([]string, bool, error) {
		if err := openClipboardRetry(); err != nil {
			return nil, false, err
		}
		defer procCloseClipboard.Call()
		files, err := clipboardFiles()
		if err != nil {
			return nil, false, err
		}
		return files, clipboardCutMarked(), nil
	}
}

// clipboardCutMarked 读 Preferred DropEffect（注册剪贴板格式），判定是否剪切。
// 格式缺失或解析失败一律视为复制——宁可多复制也不误删源。
func clipboardCutMarked() bool {
	name, err := windows.UTF16PtrFromString("Preferred DropEffect")
	if err != nil {
		return false
	}
	fmtID, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	if fmtID == 0 || !formatAvailable(uint32(fmtID)) {
		return false
	}
	b, err := clipboardBytes(uint32(fmtID))
	if err != nil {
		return false
	}
	return parseDropEffect(b)
}

// parseDropEffect 解析 DropEffect DWORD：DROPEFFECT_MOVE(2) 置位即为剪切。
func parseDropEffect(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	effect := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
	return effect&2 != 0
}

func openClipboardRetry() error {
	var last error
	for i := 0; i < 8; i++ {
		r, _, err := procOpenClipboard.Call(0)
		if r != 0 {
			return nil
		}
		last = err
		time.Sleep(8 * time.Millisecond)
	}
	if last == nil {
		// 普通英文诊断串而非 key：本值只会作为 %w 参数塞进外层 key 的 {{0}}，
		// 前端不翻译参数，若用 key 会在界面上露出裸 key。
		last = errors.New("OpenClipboard failed")
	}
	return fmt.Errorf("err.clipboard.open_failed|%w", last)
}

func formatAvailable(format uint32) bool {
	r, _, _ := procIsClipboardFormatAvailable.Call(uintptr(format))
	return r != 0
}

func clipboardUnicodeText() (string, error) {
	if !formatAvailable(cfUnicodeText) {
		return "", fmt.Errorf("err.clipboard.no_text")
	}
	data, err := clipboardBytes(cfUnicodeText)
	if err != nil {
		return "", err
	}
	u16 := bytesToUint16(data)
	return syscall.UTF16ToString(u16), nil
}

func clipboardFiles() ([]string, error) {
	if !formatAvailable(cfHDROP) {
		return nil, fmt.Errorf("err.clipboard.no_files")
	}
	h, _, err := procGetClipboardData.Call(cfHDROP)
	if h == 0 {
		return nil, fmt.Errorf("err.clipboard.read_file_list_failed|%w", callErr(err))
	}
	n, _, _ := procDragQueryFileW.Call(h, uintptr(^uint32(0)), 0, 0)
	if n == 0 {
		return nil, errClipboardFileListEmpty
	}
	files := make([]string, 0, n)
	for i := uintptr(0); i < n; i++ {
		chars, _, _ := procDragQueryFileW.Call(h, i, 0, 0)
		buf := make([]uint16, chars+1)
		procDragQueryFileW.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), chars+1)
		if p := syscall.UTF16ToString(buf); p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

func clipboardPNG() ([]byte, error) {
	pngFmtName, err := windows.UTF16PtrFromString("PNG")
	if err != nil {
		return nil, err
	}
	pngFmt, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(pngFmtName)))
	if pngFmt != 0 && formatAvailable(uint32(pngFmt)) {
		if b, err := clipboardBytes(uint32(pngFmt)); err == nil && isPNG(b) {
			return b, nil
		}
	}
	if !formatAvailable(cfDIB) {
		return nil, fmt.Errorf("err.clipboard.no_image")
	}
	dib, err := clipboardBytes(cfDIB)
	if err != nil {
		return nil, err
	}
	return dibToPNG(dib)
}

const gmemMoveable = 0x0002

// writeClipboardFiles 把绝对路径列表以 CF_HDROP 写入系统剪贴板：
// GlobalAlloc 分配 DROPFILES 缓冲 → 打开剪贴板 → EmptyClipboard → SetClipboardData（成功后所有权归系统）。
func writeClipboardFiles(paths []string) error {
	data := dropfilesBuffer(paths)
	h, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(len(data)))
	if h == 0 {
		return fmt.Errorf("err.clipboard.global_alloc_failed|%w", callErr(err))
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return fmt.Errorf("err.clipboard.global_lock_failed|%w", callErr(err))
	}
	writeLocked(ptr, data)
	procGlobalUnlock.Call(h)

	if err := openClipboardRetry(); err != nil {
		_, _, _ = procGlobalFree.Call(h)
		return err
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()
	r, _, err := procSetClipboardData.Call(cfHDROP, h)
	if r == 0 {
		// 数据未被系统接管，释放避免泄漏
		_, _, _ = procGlobalFree.Call(h)
		return fmt.Errorf("err.clipboard.write_failed|%w", callErr(err))
	}
	return nil
}

// allocGlobal 把 data 拷进 GMEM_MOVEABLE 全局内存，返回句柄（所有权交给调用方）。
func allocGlobal(data []byte) (uintptr, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("err.clipboard.data_empty")
	}
	h, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(len(data)))
	if h == 0 {
		return 0, fmt.Errorf("err.clipboard.global_alloc_failed|%w", callErr(err))
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return 0, fmt.Errorf("err.clipboard.global_lock_failed|%w", callErr(err))
	}
	writeLocked(ptr, data)
	procGlobalUnlock.Call(h)
	return h, nil
}

// buildDIB 把图像编码成自包含 CF_DIB：BITMAPINFOHEADER + 32bpp 像素。
// 采用正高度（bottom-up），兼容性优先——部分老程序不认负高度 top-down DIB。
func buildDIB(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rowBytes := w * 4
	out := make([]byte, 40+rowBytes*h)
	le := binary.LittleEndian
	le.PutUint32(out[0:], 40) // biSize
	le.PutUint32(out[4:], uint32(w))
	le.PutUint32(out[8:], uint32(h)) // 正高度 = bottom-up
	le.PutUint16(out[12:], 1)        // biPlanes
	le.PutUint16(out[14:], 32)       // biBitCount
	// biCompression=BI_RGB(0)、biSizeImage=0 及其余字段保持零值。
	for y := 0; y < h; y++ {
		srcY := h - 1 - y // DIB 行序自下而上
		dst := out[40+y*rowBytes:]
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+srcY).RGBA()
			i := x * 4
			dst[i] = uint8(bl >> 8)
			dst[i+1] = uint8(g >> 8)
			dst[i+2] = uint8(r >> 8)
			dst[i+3] = uint8(a >> 8)
		}
	}
	return out
}

// writeClipboardBundle 在一次打开中写入位图、PNG 与文件列表。
// 单格式失败不影响其它格式（返回首个错误供日志）；成功句柄交由系统接管。
func writeClipboardBundle(b ClipboardBundle) error {
	type entry struct {
		format uint32
		handle uintptr
		label  string
	}
	var entries []entry

	if len(b.DIB) > 0 {
		if h, err := allocGlobal(b.DIB); err == nil {
			entries = append(entries, entry{format: cfDIB, handle: h, label: "DIB"})
		}
	}
	if len(b.PNG) > 0 {
		if h, err := allocGlobal(b.PNG); err == nil {
			if f := pngFormatID(); f != 0 {
				entries = append(entries, entry{format: f, handle: h, label: "PNG"})
			} else {
				_, _, _ = procGlobalFree.Call(h)
			}
		}
	}
	if len(b.Files) > 0 {
		if h, err := allocGlobal(dropfilesBuffer(b.Files)); err == nil {
			entries = append(entries, entry{format: cfHDROP, handle: h, label: "HDROP"})
		}
	}
	if len(entries) == 0 {
		return fmt.Errorf("err.clipboard.bundle_empty")
	}

	if err := openClipboardRetry(); err != nil {
		for _, e := range entries {
			_, _, _ = procGlobalFree.Call(e.handle)
		}
		return err
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()

	var firstErr error
	for _, e := range entries {
		if ok, _, setErr := procSetClipboardData.Call(uintptr(e.format), e.handle); ok == 0 {
			// 未被系统接管：释放避免泄漏，记录首个错误后继续其它格式。
			_, _, _ = procGlobalFree.Call(e.handle)
			if firstErr == nil {
				firstErr = fmt.Errorf("err.clipboard.write_failed|%s: %w", e.label, callErr(setErr))
			}
		}
	}
	return firstErr
}

// pngFormatID 返回注册格式 "PNG" 的 ID（0 表示注册失败）。
func pngFormatID() uint32 {
	name, err := windows.UTF16PtrFromString("PNG")
	if err != nil {
		return 0
	}
	id, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	return uint32(id)
}

func clipboardBytes(format uint32) ([]byte, error) {
	h, _, err := procGetClipboardData.Call(uintptr(format))
	if h == 0 {
		return nil, fmt.Errorf("err.clipboard.get_data_failed|%w", callErr(err))
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		return nil, fmt.Errorf("err.clipboard.global_lock_failed|%w", callErr(err))
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 {
		return nil, fmt.Errorf("err.clipboard.data_empty")
	}
	return copyLocked(ptr, int(size)), nil
}

// callErr 规整 LazyProc.Call 的错误：失败但 last error 为 0（errnoErr→nil）时用固定
// 英文串兜底，保证 %w 总能带上非 nil 参数；该值只作诊断参数，不直接面向界面。
func callErr(err error) error {
	if err == nil {
		return errors.New("Win32 call failed")
	}
	return err
}

// lockedView 把 GlobalLock 得到的 uintptr 视作 size 长的字节切片（只作类型视图，不拷贝）。
func lockedView(ptr uintptr, size int) []byte {
	var sl struct {
		data uintptr
		len  int
		cap  int
	}
	sl.data = ptr
	sl.len = size
	sl.cap = size
	return *(*[]byte)(unsafe.Pointer(&sl))
}

// copyLocked 从 GlobalLock 得到的 uintptr 拷出一份，避免 uintptr→unsafe.Pointer 触发 vet。
func copyLocked(ptr uintptr, size int) []byte {
	out := make([]byte, size)
	copy(out, lockedView(ptr, size))
	return out
}

// writeLocked 把 data 写进 GlobalLock 得到的缓冲区（写剪贴板用）。
func writeLocked(ptr uintptr, data []byte) {
	copy(lockedView(ptr, len(data)), data)
}

func bytesToUint16(b []byte) []uint16 {
	if len(b) < 2 {
		return nil
	}
	n := len(b) / 2
	out := make([]uint16, n)
	for i := 0; i < n; i++ {
		out[i] = uint16(b[i*2]) | uint16(b[i*2+1])<<8
	}
	return out
}

func isPNG(b []byte) bool {
	return bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G'})
}
