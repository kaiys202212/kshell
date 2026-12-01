package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/yangk/kshell/internal/capture"
	"gopkg.in/yaml.v3"
)

func captureDefaultsConfig() Config {
	c := Default()
	return c.normalized()
}

func TestCaptureDefaultsOnSupportedPlatform(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 注入抓取默认值")
	}
	c := captureDefaultsConfig()
	g := c.Capture
	if !g.Enabled {
		t.Error("默认应启用")
	}
	if g.ScreenshotHotkey != "Alt+A" || g.GIFHotkey != "Alt+V" || g.ToggleWindowHotkey != "Alt+Shift+K" {
		t.Fatalf("默认热键 = %q/%q/%q", g.ScreenshotHotkey, g.GIFHotkey, g.ToggleWindowHotkey)
	}
	if !g.IncludeCursor || !g.SaveScreenshots {
		t.Errorf("布尔默认值错误: %+v", g)
	}
	// 「抓取前隐藏主窗」只有用户显式配置才生效，默认不隐藏。
	if g.HideWindow {
		t.Errorf("HideWindow 默认应为 false: %+v", g)
	}
	if g.HideDelayMs != 150 {
		t.Errorf("HideDelayMs = %d", g.HideDelayMs)
	}
	if g.GIF.FPS != 8 || g.GIF.MaxSeconds != 15 || g.GIF.MaxWidth != 1280 || g.GIF.Colors != 256 || !g.GIF.Loop {
		t.Errorf("GIF 默认值错误: %+v", g.GIF)
	}
	if g.OutputDir != "" {
		t.Errorf("OutputDir 默认应为空（由 desktop 解析为 ~/.kshell/captures）")
	}
	if g.ResetHotkeys {
		t.Error("默认配置不应标记热键被重置")
	}
}

func TestCaptureClampOnSupportedPlatform(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	c := Default()
	c.Capture = CaptureConfig{
		Enabled:     true,
		HideDelayMs: 99999,
		GIF: GifConfig{
			FPS:        1,
			MaxSeconds: 999,
			MaxWidth:   100,
			Colors:     32,
		},
	}
	got := c.normalized().Capture
	if got.HideDelayMs != 1000 {
		t.Errorf("HideDelayMs = %d, want 1000", got.HideDelayMs)
	}
	if got.GIF.FPS != 5 {
		t.Errorf("FPS = %d, want 5", got.GIF.FPS)
	}
	if got.GIF.MaxSeconds != 60 {
		t.Errorf("MaxSeconds = %d, want 60", got.GIF.MaxSeconds)
	}
	if got.GIF.MaxWidth != 320 {
		t.Errorf("MaxWidth = %d, want 320", got.GIF.MaxWidth)
	}
	if got.GIF.Colors != 64 {
		t.Errorf("Colors = %d, want 64（16/64/256 就近上取）", got.GIF.Colors)
	}
	// 上限钳制
	c2 := Default()
	c2.Capture = CaptureConfig{Enabled: true, HideDelayMs: -5, GIF: GifConfig{FPS: 99, MaxSeconds: 1, MaxWidth: 9999, Colors: 1000}}
	got2 := c2.normalized().Capture
	if got2.HideDelayMs != 0 || got2.GIF.FPS != 15 || got2.GIF.MaxSeconds != 3 || got2.GIF.MaxWidth != 3840 || got2.GIF.Colors != 256 {
		t.Errorf("上限钳制错误: %+v", got2)
	}
}

func TestCaptureInvalidHotkeyResetsToDefault(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	c := Default()
	c.Capture = CaptureConfig{Enabled: true, ScreenshotHotkey: "A", GIFHotkey: "Alt+Q+W"}
	got := c.normalized().Capture
	if got.ScreenshotHotkey != "Alt+A" || got.GIFHotkey != "Alt+V" {
		t.Fatalf("非法热键应回落默认，got %q/%q", got.ScreenshotHotkey, got.GIFHotkey)
	}
	if !got.ResetHotkeys {
		t.Error("应标记 ResetHotkeys 供上层提示")
	}
}

func TestCaptureDuplicateHotkeysResetOnLoad(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	c := Default()
	c.Capture = CaptureConfig{Enabled: true, ScreenshotHotkey: "alt+v", GIFHotkey: "Alt+V"}
	got := c.normalized().Capture
	if got.ScreenshotHotkey != "Alt+A" {
		t.Fatalf("重复组合应重置前者，got %q", got.ScreenshotHotkey)
	}
	if !got.ResetHotkeys {
		t.Error("应标记 ResetHotkeys")
	}
}

func TestCaptureValidateRejectsDuplicatesAndInvalid(t *testing.T) {
	c := CaptureConfig{ScreenshotHotkey: "Alt+A", GIFHotkey: "Alt+A", ToggleWindowHotkey: "Alt+Shift+K"}
	if err := c.ValidateHotkeys(); !errors.Is(err, ErrCaptureHotkeyDuplicated) {
		t.Fatalf("重复热键应拒绝，got %v", err)
	}
	c2 := CaptureConfig{ScreenshotHotkey: "Alt+A", GIFHotkey: "A", ToggleWindowHotkey: "Alt+Shift+K"}
	if err := c2.ValidateHotkeys(); err == nil {
		t.Fatal("非法热键应拒绝")
	}
	c3 := CaptureConfig{ScreenshotHotkey: "Alt+A", GIFHotkey: "Alt+V", ToggleWindowHotkey: "Alt+Shift+K"}
	if err := c3.ValidateHotkeys(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestCaptureNormalizesHotkeySpelling(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	c := Default()
	c.Capture = CaptureConfig{Enabled: true, ScreenshotHotkey: "shift+ALT+a", GIFHotkey: "meta+v", ToggleWindowHotkey: "control+alt+k"}
	got := c.normalized().Capture
	if got.ScreenshotHotkey != "Alt+Shift+A" || got.GIFHotkey != "Win+V" || got.ToggleWindowHotkey != "Ctrl+Alt+K" {
		t.Fatalf("归一化错误: %q/%q/%q", got.ScreenshotHotkey, got.GIFHotkey, got.ToggleWindowHotkey)
	}
}

func TestCaptureZeroSectionOmittedWhenUnsupported(t *testing.T) {
	// 全零结构体 + omitempty 必须不落盘（非 Windows 不注入默认，故恒为零）。
	data, err := yaml.Marshal(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "capture:") {
		t.Fatalf("零值 capture 不应落盘:\n%s", data)
	}
}

func TestCaptureSectionPersistedOnSupportedPlatform(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 写入抓取配置")
	}
	data, err := yaml.Marshal(captureDefaultsConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"capture:", "screenshot_hotkey: Alt+A", "gif_hotkey: Alt+V", "fps: 8", "max_seconds: 15"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("序列化缺少 %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "reset_hotkeys") {
		t.Fatal("ResetHotkeys 为瞬态标记，不得落盘")
	}
}

func TestCaptureExplicitDisabledSurvivesNormalize(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	var c Config
	if err := yaml.Unmarshal([]byte("capture:\n  enabled: false\n"), &c); err != nil {
		t.Fatal(err)
	}
	got := c.normalized().Capture
	if got.Enabled {
		t.Fatal("显式 enabled: false 必须保留")
	}
	if got.GIF.FPS != 8 {
		t.Fatalf("未写的数值项仍应补默认，got %d", got.GIF.FPS)
	}
}

// 「抓取前隐藏主窗」默认关闭，但用户显式写入 true 时必须保留。
func TestCaptureExplicitHideWindowSurvivesNormalize(t *testing.T) {
	if !capture.Supported {
		t.Skip("仅 Windows 归一化抓取配置")
	}
	var c Config
	if err := yaml.Unmarshal([]byte("capture:\n  hide_window: true\n"), &c); err != nil {
		t.Fatal(err)
	}
	if got := c.normalized().Capture; !got.HideWindow {
		t.Fatal("显式 hide_window: true 必须保留")
	}
}
