//go:build windows

package clisync

import (
	"os"
	"strings"
	"testing"
)

// appendPathEntry：空值起步 / 正常追加 / 超长拒绝（wire key 错误）。
// 与实现同在 windows 构建约束下：appendPathEntry 只被注册表写入使用。
func TestAppendPathEntry(t *testing.T) {
	bin := `C:\Users\x\.kshell\bin`
	sep := string(os.PathListSeparator)

	// 空原值：新值即 binDir。
	got, err := appendPathEntry("", bin)
	if err != nil || got != bin {
		t.Fatalf("空原值 appendPathEntry = %q, %v", got, err)
	}

	// 追加：保留原值，尾部接 binDir。
	got, err = appendPathEntry(`C:\a`+sep+`C:\b`, bin)
	want := `C:\a` + sep + `C:\b` + sep + bin
	if err != nil || got != want {
		t.Fatalf("追加 appendPathEntry = %q, %v, want %q", got, err, want)
	}

	// 超长：拒绝并给出 wire key（防把用户 PATH 撑过 Windows 环境块上限）。
	long := strings.Repeat(`C:\x`+sep, 2000)
	got, err = appendPathEntry(long, bin)
	if err == nil || !strings.Contains(err.Error(), "err.hostsync.path_too_long|") {
		t.Fatalf("超长应拒绝, got %q, %v", got, err)
	}
}
