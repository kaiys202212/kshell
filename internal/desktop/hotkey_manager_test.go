//go:build windows

package desktop

import (
	"errors"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/hotkey"
)

func TestVirtualKeyMapping(t *testing.T) {
	cases := map[string]uintptr{
		"A":   0x41,
		"Z":   0x5A,
		"0":   0x30,
		"F1":  0x70,
		"F12": 0x7B,
		"F24": 0x87,
	}
	for key, want := range cases {
		got, ok := virtualKey(key)
		if !ok || got != want {
			t.Fatalf("virtualKey(%q) = %#x,%v want %#x", key, got, ok, want)
		}
	}
	if _, ok := virtualKey("F25"); ok {
		t.Fatal("F25 应不支持")
	}
	if _, ok := virtualKey("a"); ok {
		t.Fatal("小写主键不应直接接受（Parse 已规范化）")
	}
}

func TestModifiersMapping(t *testing.T) {
	c, err := hotkey.Parse("Ctrl+Alt+Shift+Win+F5")
	if err != nil {
		t.Fatal(err)
	}
	if got := modifiers(c); got != modCtrl|modAlt|modShift|modWin {
		t.Fatalf("modifiers = %#x", got)
	}
	c2, _ := hotkey.Parse("Alt+A")
	if got := modifiers(c2); got != modAlt {
		t.Fatalf("单修饰键 = %#x", got)
	}
}

// stubHotkeyRegister 替换注册/注销注入点，按组合决定成功与否，并记录调用。
func stubHotkeyRegister(t *testing.T, failFor map[string]error) *[]string {
	t.Helper()
	var registered []string
	origReg, origUnreg := hotkeyRegister, hotkeyUnregister
	hotkeyRegister = func(hwnd uintptr, id int, mods, vk uintptr) error {
		// 反查不到组合时说明实现没按规范传入主键；用 vk 粗略记录即可。
		name := map[uintptr]string{0x41: "A", 0x56: "V", 0x4B: "K"}[vk]
		registered = append(registered, name)
		if err := failFor[name]; err != nil {
			return err
		}
		return nil
	}
	hotkeyUnregister = func(hwnd uintptr, id int) {}
	t.Cleanup(func() { hotkeyRegister, hotkeyUnregister = origReg, origUnreg })
	return &registered
}

func TestApplyHotkeySpecsReportsConflictWithoutBlockingOthers(t *testing.T) {
	stubHotkeyRegister(t, map[string]error{"A": errors.New("ERROR_HOTKEY_ALREADY_REGISTERED")})
	specs := []HotkeySpec{
		{Action: HotkeyActionToggleWindow, Combo: "Alt+Shift+K"},
		{Action: HotkeyActionGIF, Combo: "Alt+V"},
		{Action: HotkeyActionScreenshot, Combo: "Alt+A"},
	}
	applyHotkeySpecs(0, specs)

	got := HotkeyStatuses()
	if len(got) != 3 {
		t.Fatalf("状态条数 = %d", len(got))
	}
	byAction := map[string]HotkeyStatus{}
	for _, st := range got {
		byAction[st.Action] = st
	}
	if st := byAction[string(HotkeyActionScreenshot)]; st.Registered || st.ErrorKey != "err.capture.hotkey_in_use" {
		t.Fatalf("截图键应报被占用: %+v", st)
	}
	if st := byAction[string(HotkeyActionGIF)]; !st.Registered {
		t.Fatalf("录制键应正常注册: %+v", st)
	}
	if st := byAction[string(HotkeyActionToggleWindow)]; !st.Registered {
		t.Fatalf("显隐键应正常注册: %+v", st)
	}
}

func TestApplyHotkeySpecsRejectsInvalidCombo(t *testing.T) {
	stubHotkeyRegister(t, nil)
	applyHotkeySpecs(0, []HotkeySpec{{Action: HotkeyActionScreenshot, Combo: "A"}})
	got := HotkeyStatuses()
	if len(got) != 1 || got[0].Registered || got[0].ErrorKey != "err.capture.hotkey_invalid" {
		t.Fatalf("非法组合应只报状态不注册: %+v", got)
	}
}

func TestApplyHotkeysStoresWhenThreadNotRunning(t *testing.T) {
	hotkeyState.mu.Lock()
	origSpecs := hotkeyState.specs
	hotkeyState.specs = nil
	hotkeyState.mu.Unlock()
	t.Cleanup(func() {
		hotkeyState.mu.Lock()
		hotkeyState.specs = origSpecs
		hotkeyState.mu.Unlock()
	})

	ApplyHotkeys([]HotkeySpec{{Action: HotkeyActionScreenshot, Combo: "Alt+A"}})
	hotkeyState.mu.Lock()
	got := hotkeyState.specs
	hotkeyState.mu.Unlock()
	if len(got) != 1 || got[0].Action != HotkeyActionScreenshot {
		t.Fatalf("线程未就绪时也应保存意图: %+v", got)
	}
}

func TestDispatchHotkeyInvokesCallback(t *testing.T) {
	hotkeyState.mu.Lock()
	origSpecs := hotkeyState.specs
	hotkeyState.mu.Unlock()
	t.Cleanup(func() {
		hotkeyState.mu.Lock()
		hotkeyState.specs = origSpecs
		hotkeyState.mu.Unlock()
	})

	done := make(chan struct{}, 1)
	ApplyHotkeys([]HotkeySpec{{
		Action: HotkeyActionScreenshot,
		Combo:  "Alt+A",
		Fn:     func() { done <- struct{}{} },
	}})
	dispatchHotkey(uintptr(hotkeyIDs[HotkeyActionScreenshot]))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("回调未在 1s 内触发")
	}
}

func TestDispatchHotkeyIgnoresUnknownID(t *testing.T) {
	dispatchHotkey(9999) // 不应 panic
}
