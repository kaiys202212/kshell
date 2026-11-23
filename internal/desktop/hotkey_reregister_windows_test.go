//go:build windows

package desktop

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/config"
)

// 回归：真实消息循环下 ApplyHotkeys 必须投递并重注册（用户报过「改了热键不生效」）。
func TestApplyHotkeysReRegistersOnLiveThread(t *testing.T) {
	origReg, origUnreg := hotkeyRegister, hotkeyUnregister
	hotkeyRegister = func(hwnd uintptr, id int, mods, vk uintptr) error { return nil }
	hotkeyUnregister = func(uintptr, int) {}
	// 注册回调可能被同包其它用例设成真实 Emit；这里收口，避免跨用例依赖顺序。
	origHook := hotkeyStatusChanged
	hotkeyStatusChanged = nil
	t.Cleanup(func() {
		hotkeyRegister, hotkeyUnregister = origReg, origUnreg
		hotkeyStatusChanged = origHook
		hotkeyState.mu.Lock()
		hotkeyState.specs = nil
		hotkeyState.status = nil
		hotkeyState.mu.Unlock()
	})
	// LIFO：先停线程再还原注入点，避免失败路径遗留线程去调真实 RegisterHotKey。
	t.Cleanup(func() { stopHotkeyAndWait(t) })

	hotkeyState.mu.Lock()
	hotkeyState.specs = nil
	hotkeyState.status = nil
	hotkeyState.threadID = 0
	hotkeyState.mu.Unlock()

	a := fakeHotkeyApp()
	go startHotkey(a)

	waitFor(t, 2*time.Second, func() bool {
		hotkeyState.mu.Lock()
		defer hotkeyState.mu.Unlock()
		return hotkeyState.threadID != 0 && len(hotkeyState.status) > 0
	}, "热键线程未就绪")

	ApplyHotkeys([]HotkeySpec{{
		Action: HotkeyActionScreenshot,
		Combo:  "Ctrl+Alt+A",
		Fn:     func() {},
	}})

	waitFor(t, 2*time.Second, func() bool {
		hotkeyState.mu.Lock()
		defer hotkeyState.mu.Unlock()
		for _, st := range hotkeyState.status {
			if st.Action == string(HotkeyActionScreenshot) && st.Combo == "Ctrl+Alt+A" {
				return true
			}
		}
		return false
	}, "重注册未生效")
}

// stopHotkeyAndWait 等到热键 goroutine 真正退出（threadID 清零）再返回：
// stopHotkey 只投递 WM_QUIT，下一个用例若立刻起新线程，旧线程的收尾会把
// 新线程写入的 threadID 覆盖成 0，导致等待就绪超时。
func stopHotkeyAndWait(t *testing.T) {
	t.Helper()
	stopHotkey()
	waitFor(t, 2*time.Second, func() bool {
		hotkeyState.mu.Lock()
		defer hotkeyState.mu.Unlock()
		return hotkeyState.threadID == 0
	}, "热键线程未退出")
}

// 回归：走完整 SetCaptureSettings → 落盘 → 热键线程重注册。
func TestSetCaptureSettingsReregistersLiveHotkey(t *testing.T) {
	dir := t.TempDir()
	origReg, origUnreg := hotkeyRegister, hotkeyUnregister
	hotkeyRegister = func(hwnd uintptr, id int, mods, vk uintptr) error { return nil }
	hotkeyUnregister = func(uintptr, int) {}
	// 注册回调可能被同包其它用例设成真实 Emit；这里收口，避免跨用例依赖顺序。
	origHook := hotkeyStatusChanged
	hotkeyStatusChanged = nil
	t.Cleanup(func() {
		hotkeyRegister, hotkeyUnregister = origReg, origUnreg
		hotkeyStatusChanged = origHook
		hotkeyState.mu.Lock()
		hotkeyState.specs = nil
		hotkeyState.status = nil
		hotkeyState.mu.Unlock()
	})
	// LIFO：先停线程再还原注入点，避免失败路径遗留线程去调真实 RegisterHotKey。
	t.Cleanup(func() { stopHotkeyAndWait(t) })

	hotkeyState.mu.Lock()
	hotkeyState.specs = nil
	hotkeyState.status = nil
	hotkeyState.threadID = 0
	hotkeyState.mu.Unlock()

	a, _, _ := captureTestApp(t, dir)
	a.opts.Layout = config.Layout{
		Config:   filepath.Join(dir, "config.yaml"),
		Root:     dir,
		Cache:    filepath.Join(dir, "cache"),
		Captures: filepath.Join(dir, "captures"),
	}
	go startHotkey(a)
	waitFor(t, 2*time.Second, func() bool {
		hotkeyState.mu.Lock()
		defer hotkeyState.mu.Unlock()
		return hotkeyState.threadID != 0 && len(hotkeyState.status) > 0
	}, "热键线程未就绪")

	in := CaptureSettingsInput{
		Enabled:            true,
		ScreenshotHotkey:   "Ctrl+Alt+A",
		GIFHotkey:          "Alt+V",
		ToggleWindowHotkey: "Alt+Shift+K",
		IncludeCursor:      true,
		HideWindow:         true,
		SaveScreenshots:    true,
		GIF:                GifSettingsView{FPS: 8, MaxSeconds: 15, MaxWidth: 1280, Colors: 256, Loop: true},
	}
	if err := a.SetCaptureSettings(in); err != nil {
		t.Fatalf("SetCaptureSettings: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		hotkeyState.mu.Lock()
		defer hotkeyState.mu.Unlock()
		for _, st := range hotkeyState.status {
			if st.Action == string(HotkeyActionScreenshot) && st.Combo == "Ctrl+Alt+A" && st.Registered {
				return true
			}
		}
		return false
	}, "SetCaptureSettings 后热键线程未重注册截图键")
}

func waitFor(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s（超时 %s）", msg, d)
}
