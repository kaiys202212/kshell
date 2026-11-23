//go:build windows

package capture

import (
	"testing"
	"time"
)

func TestClockTextFormatting(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{7 * time.Second, "00:07"},
		{15 * time.Second, "00:15"},
		{75 * time.Second, "01:15"},
		{-3 * time.Second, "00:00"},
	}
	for _, c := range cases {
		if got := clockText(c.d); got != c.want {
			t.Fatalf("clockText(%v) = %q want %q", c.d, got, c.want)
		}
	}
}
