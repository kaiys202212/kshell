//go:build windows

package capture

// 回归护栏：所有 LazyProc 必须能从其自身声明的 DLL 解析出来。
// 取错 DLL（如把 user32 的 FillRect 挂到 gdi32）会在首次调用时 panic，
// proc.Find() 会返回失败，单测可提前暴露。dll 字段仅作可读标注，
// 真实查找由 proc 自身绑定的 DLL 决定。新增 Win32 调用请把 proc 加入本表。

import "testing"

func TestWin32ProcsResolve(t *testing.T) {
	cases := []struct {
		dll  string
		proc interface{ Find() error }
	}{
		{"user32.dll", procFillRect2},
		{"user32.dll", procFrameRect2},
		{"user32.dll", procCreateWindowExW2},
		{"user32.dll", procDrawTextW2},
		{"user32.dll", procBeginPaint2},
		{"user32.dll", procEndPaint2},
		{"user32.dll", procSetWindowDisplayAffinity},
		{"user32.dll", procEnumDisplayMonitors},
		{"user32.dll", procGetMonitorInfoW},
		{"user32.dll", procGetCursorPos},
		{"user32.dll", procGetCursorInfo},
		{"user32.dll", procDrawIconEx},
		{"user32.dll", procGetSystemMetrics},
		{"user32.dll", procReleaseDC},
		{"gdi32.dll", procCreateDCW},
		{"gdi32.dll", procDeleteDC},
		{"gdi32.dll", procCreateCompatibleDC},
		{"gdi32.dll", procCreateCompatibleBitmap},
		{"gdi32.dll", procSelectObject},
		{"gdi32.dll", procBitBlt},
		{"gdi32.dll", procGetDIBits},
		{"gdi32.dll", procDeleteObject},
		{"gdi32.dll", procGetStockObject2},
		{"gdi32.dll", procCreateSolidBrush2},
		{"gdi32.dll", procSetBkMode2},
		{"gdi32.dll", procSetTextColor2},
		{"user32.dll", procDefWindowProcW2},
		{"user32.dll", procRegisterClassExW2},
		{"user32.dll", procDestroyWindow2},
		{"user32.dll", procShowWindow2},
		{"user32.dll", procSetForegroundWindow2},
		{"user32.dll", procSetFocus2},
		{"user32.dll", procTranslateMessage2},
		{"user32.dll", procDispatchMessageW2},
		{"user32.dll", procPostQuitMessage2},
		{"user32.dll", procPostMessageW2},
		{"user32.dll", procLoadCursorW2},
		{"user32.dll", procSetCapture2},
		{"user32.dll", procReleaseCapture2},
		{"user32.dll", procInvalidateRect2},
		{"user32.dll", procSetTimer2},
		{"user32.dll", procKillTimer2},
		{"user32.dll", procSetLayeredWindowAttrs},
		{"user32.dll", procUpdateWindow},
		{"user32.dll", procGetMessageW2},
		{"gdi32.dll", procDeleteObject2},
		{"shcore.dll", procGetDpiForMonitor},
	}
	for _, c := range cases {
		if err := c.proc.Find(); err != nil {
			t.Errorf("%s 中找不到该导出: %v（DLL 归属错误会在首次调用时 panic）", c.dll, err)
		}
	}
}
