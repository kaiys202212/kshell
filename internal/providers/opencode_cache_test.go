package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpencodeEnumCacheByDBFingerprint(t *testing.T) {
	home := t.TempDir()
	db := opencodeDBPath(home)
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("db"), 0o644); err != nil {
		t.Fatal(err)
	}
	wal := db + "-wal"
	if err := os.WriteFile(wal, []byte("wal"), 0o644); err != nil {
		t.Fatal(err)
	}

	resetOpencodeEnumCache()
	t.Cleanup(resetOpencodeEnumCache)
	orig := runOpencodeQuery
	t.Cleanup(func() { runOpencodeQuery = orig })

	calls := 0
	runOpencodeQuery = func(bin, query string) ([]byte, error) {
		calls++
		return []byte(`[{"id":"ses_a","cwd":"/w","title":"t","created":1,"updated":2}]`), nil
	}

	for i := 0; i < 2; i++ {
		sessions, err := (Opencode{}).EnumerateSessions(home, "opencode")
		if err != nil {
			t.Fatalf("enumerate: %v", err)
		}
		if len(sessions) != 1 || sessions[0].ID != "ses_a" {
			t.Fatalf("sessions = %+v", sessions)
		}
	}
	if calls != 1 {
		t.Fatalf("库未变时应命中缓存，calls = %d", calls)
	}

	// WAL 变化必须失效：opencode 活跃写入时新会话就在 WAL 里。
	if err := os.WriteFile(wal, []byte("wal2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (Opencode{}).EnumerateSessions(home, "opencode"); err != nil {
		t.Fatalf("enumerate after touch: %v", err)
	}
	if calls != 2 {
		t.Fatalf("指纹变化应重新查询，calls = %d", calls)
	}
}

func TestOpencodeEnumNoCacheWithoutDB(t *testing.T) {
	resetOpencodeEnumCache()
	t.Cleanup(resetOpencodeEnumCache)
	orig := runOpencodeQuery
	t.Cleanup(func() { runOpencodeQuery = orig })

	calls := 0
	runOpencodeQuery = func(bin, query string) ([]byte, error) {
		calls++
		return []byte(`[]`), nil
	}

	home := t.TempDir() // 无 opencode.db
	for i := 0; i < 2; i++ {
		if _, err := (Opencode{}).EnumerateSessions(home, "opencode"); err != nil {
			t.Fatalf("enumerate: %v", err)
		}
	}
	if calls != 2 {
		t.Fatalf("无 db 时不应缓存，calls = %d", calls)
	}
}
