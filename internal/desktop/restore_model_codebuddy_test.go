package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/providers"
)

// newCodeBuddyRestoreEnv 装配 codebuddy 历史会话激活环境：会话 ToolID=codebuddy、
// Path 指向给定 JSONL；工具与 provider 均就位；可用模型由调用方给定。
func newCodeBuddyRestoreEnv(t *testing.T, sessionPath string, model config.ModelConfig, agentHub config.AgentHubConfig, available []acp.ModelInfo, current string) (*chatTestEnv, *fakeChatConn) {
	t.Helper()
	conn := &fakeChatConn{
		start: acp.SessionStart{
			SessionID: "s1",
			Models: &acp.SessionModelState{
				AvailableModels: available,
				CurrentModelID:  current,
			},
		},
		waitCh: make(chan struct{}),
	}
	env := newChatTestApp(t, &providers.ACPDetection{
		Available: true, Source: "path", BinPath: "codebuddy",
	}, &fakeChatCaptureBackend{conn: conn})
	env.app.mu.Lock()
	env.app.opts.Config.SessionMode = config.SessionModeACP
	env.app.opts.Config.Model = model
	env.app.opts.Config.AgentHub = agentHub
	env.app.opts.Providers = append(env.app.opts.Providers, providers.CodeBuddy{})
	env.app.result.Sessions[0].ToolID = "codebuddy"
	env.app.result.Sessions[0].Path = sessionPath
	env.app.tools = append(env.app.tools, discovery.Tool{
		ID: "codebuddy", Name: "CodeBuddy", BinPath: "codebuddy", Installed: true,
		ACP: &providers.ACPDetection{Available: true, Source: "path", BinPath: "codebuddy"},
	})
	env.app.mu.Unlock()
	return env, conn
}

func waitModelCalls(conn *fakeChatConn) []string {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.modelCalls) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return conn.modelCalls
}

// 历史 codebuddy 会话：JSONL 上次模型（裸名）在可用列表（custom-local: 前缀形态）
// 命中 → 恢复后下发该条目完整 ID，退出 agent 内置默认。
func TestOpenSessionACPRestoresCodeBuddyModelFromJSONL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"deepseek-v4.1-flash-1017"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newCodeBuddyRestoreEnv(t, path, config.ModelConfig{}, config.AgentHubConfig{},
		[]acp.ModelInfo{
			{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
			{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
		}, "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	calls := waitModelCalls(conn)
	if len(calls) != 1 || calls[0] != "custom-local:deepseek-v4.1-flash-1017" {
		t.Fatalf("应 SetModel(custom-local:deepseek-v4.1-flash-1017): %v", calls)
	}
}

// 会话 JSONL 无模型记录（外部创建）→ 回落 ⚙ 默认模型并下发。
func TestOpenSessionACPRestoresCodeBuddyFallsBackToDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newCodeBuddyRestoreEnv(t, path, config.ModelConfig{},
		config.AgentHubConfig{DefaultTool: "codebuddy", DefaultModel: "deepseek-v4.1-flash-1017"},
		[]acp.ModelInfo{
			{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
			{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
		}, "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	calls := waitModelCalls(conn)
	if len(calls) != 1 || calls[0] != "custom-local:deepseek-v4.1-flash-1017" {
		t.Fatalf("无模型记录应回落默认并 SetModel(custom-local:deepseek-v4.1-flash-1017): %v", calls)
	}
}

// JSONL 上次模型已不在可用列表 → 静默跳过，不挡激活。
func TestOpenSessionACPSkipsCodeBuddyRestoreWhenNotInList(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"gone-m"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newCodeBuddyRestoreEnv(t, path, config.ModelConfig{}, config.AgentHubConfig{},
		[]acp.ModelInfo{{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"}}, "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(conn.modelCalls) != 0 {
		t.Fatalf("不在列表应不 SetModel: %v", conn.modelCalls)
	}
}
