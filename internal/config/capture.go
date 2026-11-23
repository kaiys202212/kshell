package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/yangk/kshell/internal/hotkey"
	"gopkg.in/yaml.v3"
)

// 抓取配置默认值：热键按用户拍板定为 Alt+A / Alt+V，显隐主窗沿用 Alt+Shift+K。
const (
	DefaultScreenshotHotkey   = "Alt+A"
	DefaultGIFHotkey          = "Alt+V"
	DefaultToggleWindowHotkey = "Alt+Shift+K"

	DefaultGIFPS         = 8
	DefaultGIFMaxSeconds = 15
	DefaultGIFMaxWidth   = 1280
	DefaultGIFColors     = 256
	DefaultHideDelayMs   = 150
)

// ErrCaptureHotkeyDuplicated 三个热键组合重复（保存路径拒绝，载入路径回落默认）。
var ErrCaptureHotkeyDuplicated = errors.New("err.capture.hotkey_duplicated")

// GifConfig 是 GIF 录制参数；数值项为 0 时按默认补齐，越界钳制。
type GifConfig struct {
	FPS        int  `yaml:"fps"`
	MaxSeconds int  `yaml:"max_seconds"`
	MaxWidth   int  `yaml:"max_width"`
	Colors     int  `yaml:"colors"`
	Loop       bool `yaml:"loop"`
	// loopSet 由 UnmarshalYAML 置位：yaml 无法区分「未写」与「写了 false」，
	// 默认开只能用显式键跟踪补齐（同 Config.autostartSet 的既有做法）。
	loopSet bool
}

func (g *GifConfig) UnmarshalYAML(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "loop" {
			g.loopSet = true
			break
		}
	}
	type plain GifConfig
	return node.Decode((*plain)(g))
}

// CaptureConfig 是屏幕抓取配置（仅 Windows 使用）。
//
// 非 Windows 平台不注入默认值：全零结构体配合 `capture,omitempty` 不会落盘，
// 从 Windows 配置带来的值原样保留但不消费（无入口、无热键）。
type CaptureConfig struct {
	Enabled            bool   `yaml:"enabled"`
	ScreenshotHotkey   string `yaml:"screenshot_hotkey"`
	GIFHotkey          string `yaml:"gif_hotkey"`
	ToggleWindowHotkey string `yaml:"toggle_window_hotkey"`
	IncludeCursor      bool   `yaml:"include_cursor"`
	HideWindow         bool   `yaml:"hide_window"`
	HideDelayMs        int    `yaml:"hide_delay_ms"`
	SaveScreenshots    bool   `yaml:"save_screenshots"`
	// OutputDir 为空表示用 ~/.kshell/captures（由 desktop 按 Layout 解析）。
	OutputDir string    `yaml:"output_dir"`
	GIF       GifConfig `yaml:"gif"`

	// ResetHotkeys 是瞬态标记：载入时热键非法/重复被回落默认，由上层记日志并提示。
	ResetHotkeys bool `yaml:"-"`

	// 以下为键存在性跟踪（不落盘），用于给未写的布尔项补默认值。
	keyEnabled         bool
	keyIncludeCursor   bool
	keyHideWindow      bool
	keyHideDelay       bool
	keySaveScreenshots bool
}

func (c *CaptureConfig) UnmarshalYAML(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "enabled":
			c.keyEnabled = true
		case "include_cursor":
			c.keyIncludeCursor = true
		case "hide_window":
			c.keyHideWindow = true
		case "hide_delay_ms":
			c.keyHideDelay = true
		case "save_screenshots":
			c.keySaveScreenshots = true
		}
	}
	type plain CaptureConfig
	return node.Decode((*plain)(c))
}

// MarkAllSet 标记所有布尔键为显式写入。
// 设置页提交的是完整表单，前端值就是用户意图，不能被「未写补默认」覆盖成 true。
func (c CaptureConfig) MarkAllSet() CaptureConfig {
	c.keyEnabled = true
	c.keyIncludeCursor = true
	c.keyHideWindow = true
	c.keyHideDelay = true
	c.keySaveScreenshots = true
	c.GIF.loopSet = true
	return c
}

// withDefaults 补齐未写项、钳制越界值、归一化热键（载入路径的容错版）。
func (c CaptureConfig) withDefaults() CaptureConfig {
	if !c.keyEnabled {
		c.Enabled = true
	}
	if !c.keyIncludeCursor {
		c.IncludeCursor = true
	}
	if !c.keyHideWindow {
		c.HideWindow = true
	}
	if !c.keySaveScreenshots {
		c.SaveScreenshots = true
	}
	// 0 视为未配置（隐藏后立即抓帧没有意义）；显式键存在时按值钳制。
	if !c.keyHideDelay && c.HideDelayMs == 0 {
		c.HideDelayMs = DefaultHideDelayMs
	}
	c.HideDelayMs = clampInt(c.HideDelayMs, 0, 1000)

	g := c.GIF
	g.FPS = clampInt(nonZero(g.FPS, DefaultGIFPS), 5, 15)
	g.MaxSeconds = clampInt(nonZero(g.MaxSeconds, DefaultGIFMaxSeconds), 3, 60)
	g.MaxWidth = clampInt(nonZero(g.MaxWidth, DefaultGIFMaxWidth), 320, 3840)
	g.Colors = snapColors(g.Colors)
	if !g.loopSet {
		g.Loop = true
	}
	c.GIF = g

	c.OutputDir = strings.TrimSpace(c.OutputDir)
	c.normalizeHotkeys()
	// 归一化完成后把所有存在性标记置位：结果即显式状态，再次归一化必须幂等
	//（也保证 Default() 与 Load() 出来的配置可 DeepEqual 比较）。
	c.keyEnabled, c.keyIncludeCursor, c.keyHideWindow = true, true, true
	c.keyHideDelay, c.keySaveScreenshots = true, true
	c.GIF.loopSet = true
	return c
}

// normalizeHotkeys 归一化三个热键并消解重复。
// 优先级 Toggle > GIF > Screenshot：低优先级键冲突时让位回落默认，
// 保证截图这个最常用入口不会抢占用户已有的显隐/录制键。
func (c *CaptureConfig) normalizeHotkeys() {
	type slot struct {
		field *string
		def   string
	}
	order := []slot{
		{&c.ToggleWindowHotkey, DefaultToggleWindowHotkey},
		{&c.GIFHotkey, DefaultGIFHotkey},
		{&c.ScreenshotHotkey, DefaultScreenshotHotkey},
	}
	used := make(map[string]bool, len(order))
	for _, s := range order {
		raw := strings.TrimSpace(*s.field)
		if raw == "" {
			*s.field = s.def
			used[s.def] = true
			continue
		}
		combo, err := hotkey.Parse(raw)
		if err != nil {
			c.ResetHotkeys = true
			*s.field = s.def
			combo, _ = hotkey.Parse(s.def)
		}
		norm := combo.String()
		if used[norm] {
			// 与已占用的组合冲突：回落默认；默认仍冲突时保留并标记，
			// 由注册阶段以「被占用」状态暴露，不做二次猜测。
			c.ResetHotkeys = true
			*s.field = s.def
			if defCombo, err := hotkey.Parse(s.def); err == nil {
				norm = defCombo.String()
			}
		}
		*s.field = norm
		used[norm] = true
	}
}

// Resolved 返回「所有字段视为显式提交」后的归一化结果：数值钳制、颜色取档、
// 热键规范化与去重。保存路径先 ValidateHotkeys 再调用它，保证落盘值即最终值。
func (c CaptureConfig) Resolved() CaptureConfig {
	return c.MarkAllSet().withDefaults()
}

// ValidateHotkeys 校验保存路径的热键：格式非法或三者重复即拒绝落盘。
func (c CaptureConfig) ValidateHotkeys() error {
	combos := map[string]string{}
	for _, kv := range []struct{ name, value string }{
		{"screenshot_hotkey", c.ScreenshotHotkey},
		{"gif_hotkey", c.GIFHotkey},
		{"toggle_window_hotkey", c.ToggleWindowHotkey},
	} {
		parsed, err := hotkey.Parse(kv.value)
		if err != nil {
			// wire 格式是 <key>|<arg>，组合只能作为参数，否则前端会原样显示裸串。
			return fmt.Errorf("%w|%s", err, kv.value)
		}
		norm := parsed.String()
		if prev, ok := combos[norm]; ok {
			return fmt.Errorf("%w|%s=%s,%s=%s", ErrCaptureHotkeyDuplicated, prev, norm, kv.name, norm)
		}
		combos[norm] = kv.name
	}
	return nil
}

func nonZero(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// snapColors 把颜色数收敛到 16/64/256 三档（就近上取，缺省 256）。
func snapColors(v int) int {
	switch {
	case v <= 0:
		return DefaultGIFColors
	case v <= 16:
		return 16
	case v <= 64:
		return 64
	default:
		return 256
	}
}
