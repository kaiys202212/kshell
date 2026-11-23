// Package hotkey 解析与规范化全局热键组合字符串（如 "Alt+A"）。
//
// 纯平台无关：Windows 侧再把 Combo 映射成 MOD_* / VK 注册，配置校验与前端
// 录入都复用这里的规则，避免「配置能存、注册才失败」的两套口径。
package hotkey

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 解析失败返回的错误 key：后端统一返回稳定 key，由前端 translateBackend 翻译。
var (
	ErrInvalid            = errors.New("err.capture.hotkey_invalid")
	ErrModifierRequired   = errors.New("err.capture.hotkey_modifier_required")
	ErrKeyMissing         = errors.New("err.capture.hotkey_key_missing")
	ErrModifierDuplicated = errors.New("err.capture.hotkey_modifier_duplicated")
)

// Combo 是规范化的热键组合：修饰键 + 且仅一个主键。
type Combo struct {
	Ctrl  bool
	Alt   bool
	Shift bool
	Win   bool
	// Key 为规范化主键：A-Z / 0-9 / F1-F24。
	Key string
}

// String 按固定顺序输出组合（Ctrl+Alt+Shift+Win+Key），用于查重与界面展示。
func (c Combo) String() string {
	parts := make([]string, 0, 5)
	if c.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if c.Alt {
		parts = append(parts, "Alt")
	}
	if c.Shift {
		parts = append(parts, "Shift")
	}
	if c.Win {
		parts = append(parts, "Win")
	}
	if c.Key != "" {
		parts = append(parts, c.Key)
	}
	return strings.Join(parts, "+")
}

// ModifierCount 返回声明的修饰键个数（至少 1 个才允许注册）。
func (c Combo) ModifierCount() int {
	n := 0
	for _, on := range []bool{c.Ctrl, c.Alt, c.Shift, c.Win} {
		if on {
			n++
		}
	}
	return n
}

// Parse 解析人类可写的组合字符串。
//
// 接受：修饰键别名大小写不敏感（Ctrl/Control、Alt、Shift、Win/Meta/Cmd/Super），
// 主键为单字母、数字或 F1-F24。拒绝：空串、无修饰键、多主键、修饰键重复。
func Parse(s string) (Combo, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return Combo{}, fmt.Errorf("%w|%s", ErrInvalid, s)
	}
	var c Combo
	for _, token := range strings.Split(raw, "+") {
		t := strings.TrimSpace(token)
		if t == "" {
			return Combo{}, fmt.Errorf("%w|%s", ErrInvalid, s)
		}
		switch strings.ToLower(t) {
		case "ctrl", "control":
			if c.Ctrl {
				return Combo{}, fmt.Errorf("%w|%s", ErrModifierDuplicated, s)
			}
			c.Ctrl = true
			continue
		case "alt":
			if c.Alt {
				return Combo{}, fmt.Errorf("%w|%s", ErrModifierDuplicated, s)
			}
			c.Alt = true
			continue
		case "shift":
			if c.Shift {
				return Combo{}, fmt.Errorf("%w|%s", ErrModifierDuplicated, s)
			}
			c.Shift = true
			continue
		case "win", "meta", "cmd", "super":
			if c.Win {
				return Combo{}, fmt.Errorf("%w|%s", ErrModifierDuplicated, s)
			}
			c.Win = true
			continue
		}
		key, ok := normalizeKey(t)
		if !ok {
			return Combo{}, fmt.Errorf("%w|%s", ErrInvalid, s)
		}
		if c.Key != "" {
			// 多个主键视为非法输入（如 Alt+Q+W）。
			return Combo{}, fmt.Errorf("%w|%s", ErrInvalid, s)
		}
		c.Key = key
	}
	if c.Key == "" {
		return Combo{}, fmt.Errorf("%w|%s", ErrKeyMissing, s)
	}
	if c.ModifierCount() == 0 {
		return Combo{}, fmt.Errorf("%w|%s", ErrModifierRequired, s)
	}
	return c, nil
}

// normalizeKey 校验并规范化主键：a-z → A-Z，0-9 原样，f1-f24 → F1…F24。
func normalizeKey(t string) (string, bool) {
	if len(t) == 1 {
		ch := t[0]
		switch {
		case ch >= 'a' && ch <= 'z':
			return strings.ToUpper(t), true
		case ch >= 'A' && ch <= 'Z':
			return t, true
		case ch >= '0' && ch <= '9':
			return t, true
		}
		return "", false
	}
	if len(t) >= 2 && (t[0] == 'f' || t[0] == 'F') {
		n, err := strconv.Atoi(t[1:])
		if err == nil && n >= 1 && n <= 24 {
			return "F" + strconv.Itoa(n), true
		}
	}
	return "", false
}

// Normalize 解析并回到规范字符串；失败返回空串。
func Normalize(s string) string {
	c, err := Parse(s)
	if err != nil {
		return ""
	}
	return c.String()
}
