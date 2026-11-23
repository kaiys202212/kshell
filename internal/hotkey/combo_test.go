package hotkey

import (
	"errors"
	"testing"
)

func TestParseAcceptsCommonCombos(t *testing.T) {
	cases := []struct {
		in   string
		key  string
		ctrl bool
		alt  bool
		sh   bool
		win  bool
	}{
		{"Alt+A", "A", false, true, false, false},
		{"alt+a", "A", false, true, false, false},
		{"Ctrl+Alt+Shift+Win+F12", "F12", true, true, true, true},
		{"Control+Alt+0", "0", true, true, false, false},
		{"Meta+F1", "F1", false, false, false, true},
		{" super + a ", "A", false, false, false, true},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Fatalf("Parse(%q) error: %v", c.in, err)
		}
		if got.Key != c.key || got.Ctrl != c.ctrl || got.Alt != c.alt || got.Shift != c.sh || got.Win != c.win {
			t.Fatalf("Parse(%q) = %+v", c.in, got)
		}
	}
}

func TestParseNormalizesOrder(t *testing.T) {
	got, err := Parse("Shift+Alt+Ctrl+A")
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != "Ctrl+Alt+Shift+A" {
		t.Fatalf("String() = %q", got.String())
	}
}

func TestParseRejects(t *testing.T) {
	cases := []struct {
		in  string
		err error
	}{
		{"", ErrInvalid},
		{"A", ErrModifierRequired},
		{"F5", ErrModifierRequired},
		{"Ctrl+", ErrInvalid},
		{"+A", ErrInvalid},
		{"Ctrl+Alt", ErrKeyMissing},
		{"Alt+Q+W", ErrInvalid},
		{"Alt+Ctrl+A+B", ErrInvalid},
		{"Alt+F25", ErrInvalid},
		{"Alt+Ctrl", ErrKeyMissing},
		{"Alt+Ctrl+A", nil},
	}
	for _, c := range cases {
		_, err := Parse(c.in)
		if c.err == nil {
			if err != nil {
				t.Fatalf("Parse(%q) 不应失败: %v", c.in, err)
			}
			continue
		}
		if !errors.Is(err, c.err) {
			t.Fatalf("Parse(%q) err = %v, want %v", c.in, err, c.err)
		}
	}
	if _, err := Parse("Ctrl+Ctrl+A"); !errors.Is(err, ErrModifierDuplicated) {
		t.Fatalf("重复修饰键应报错，got %v", err)
	}
}

func TestNormalizeReturnsEmptyOnInvalid(t *testing.T) {
	if got := Normalize("A"); got != "" {
		t.Fatalf("非法组合应返回空串，got %q", got)
	}
	if got := Normalize("Shift+alt+a"); got != "Alt+Shift+A" {
		t.Fatalf("got %q", got)
	}
}
