package desktop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yangk/kshell/internal/config"
)

func TestCleanupAllTerminalMCPConfigs(t *testing.T) {
	a := NewAppWith(Options{Layout: config.Layout{Root: t.TempDir()}})
	dir := a.mcpConfigDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	terminalFile := filepath.Join(dir, "terminal-t1.json")
	keepFile := filepath.Join(dir, "chat-c1.json")
	for _, p := range []string{terminalFile, keepFile} {
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a.cleanupAllTerminalMCPConfigs()

	if _, err := os.Stat(terminalFile); !os.IsNotExist(err) {
		t.Fatalf("terminal 配置应被删除, err=%v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("非 terminal 配置不应被删除: %v", err)
	}
}

func TestCleanupSingleTerminalMCPConfig(t *testing.T) {
	a := NewAppWith(Options{Layout: config.Layout{Root: t.TempDir()}})
	dir := a.mcpConfigDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := a.terminalMCPConfigPath("t1")
	other := a.terminalMCPConfigPath("t2")
	for _, p := range []string{target, other} {
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a.cleanupTerminalMCPConfig("t1")
	a.cleanupTerminalMCPConfig("") // 空 ID 安全忽略

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("目标配置应被删除, err=%v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("其它终端配置不应被删除: %v", err)
	}
}
