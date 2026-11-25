package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/providers"
)

// newRestoreEnv 装配历史会话激活环境：会话 ToolID=toolID、Path 指向给定 JSONL；
// 工具与 provider 就位；可用模型、⚙ 默认由调用方给定。codebuddy 额外追加工具体。
func newRestoreEnv(t *testing.T, toolID, sessionPath string, model config.ModelConfig, agentHub config.AgentHubConfig, available []acp.ModelInfo, current string) (*chatTestEnv, *fakeChatConn) {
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
		Available: true, Source: "path", BinPath: toolID,
	}, &fakeChatCaptureBackend{conn: conn})
	env.app.mu.Lock()
	env.app.opts.Config.SessionMode = config.SessionModeACP
	env.app.opts.Config.Model = model
	env.app.opts.Config.AgentHub = agentHub
	env.app.result.Sessions[0].ToolID = toolID
	env.app.result.Sessions[0].Path = sessionPath
	if toolID == "codebuddy" {
		env.app.opts.Providers = append(env.app.opts.Providers, providers.CodeBuddy{})
		env.app.tools = append(env.app.tools, discovery.Tool{
			ID: "codebuddy", Name: "CodeBuddy", BinPath: "codebuddy", Installed: true,
			ACP: &providers.ACPDetection{Available: true, Source: "path", BinPath: "codebuddy"},
		})
	}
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

// assertSwitchedTo 断言恰好一次 SetModel 且下发 ID 的尾段裸名 == wantBare。
// 尾段匹配使断言对两种合法形态都成立：配置候选场景下发裸名、无配置候选场景
// 下发 agent 上报的 "custom-local:<m>"——codebuddy 实测两者均被 set_model 接受。
func assertSwitchedTo(t *testing.T, calls []string, wantBare string) {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("应恰好 SetModel 一次, got %v", calls)
	}
	got := calls[0]
	if i := strings.LastIndexAny(got, ":/"); i >= 0 {
		got = got[i+1:]
	}
	if got != wantBare {
		t.Fatalf("下发模型尾段 = %q, want %q（完整调用 %v）", got, wantBare, calls)
	}
}

// codebuddy 真实配置：Model 启用且平台列出该模型（用户实际形态）。
func codebuddyRealisticModel() config.ModelConfig {
	return config.ModelConfig{
		Enabled: true,
		Platforms: []config.ModelPlatform{{
			ID: "p1", Name: "minekuai", Models: []string{"deepseek-v4.1-flash-1017"},
		}},
	}
}

func codebuddyAvailable() []acp.ModelInfo {
	return []acp.ModelInfo{
		{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
		{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
	}
}

// 历史 codebuddy 会话：JSONL 上次模型在可用列表命中 → 恢复后切换到该模型，
// 退出 agent 内置默认（glm-5.3-flash）。真实配置（Model 启用）。
func TestOpenSessionACPRestoresCodeBuddyModelFromJSONL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"deepseek-v4.1-flash-1017"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "codebuddy", path, codebuddyRealisticModel(), config.AgentHubConfig{},
		codebuddyAvailable(), "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	assertSwitchedTo(t, waitModelCalls(conn), "deepseek-v4.1-flash-1017")
}

// 会话 JSONL 无模型记录（外部创建）→ 回落 ⚙ 默认模型并下发。
func TestOpenSessionACPRestoresCodeBuddyFallsBackToDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "codebuddy", path, codebuddyRealisticModel(),
		config.AgentHubConfig{DefaultTool: "codebuddy", DefaultModel: "deepseek-v4.1-flash-1017"},
		codebuddyAvailable(), "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	assertSwitchedTo(t, waitModelCalls(conn), "deepseek-v4.1-flash-1017")
}

// JSONL 上次模型已不在可用列表 → 静默跳过，不挡激活。
func TestOpenSessionACPSkipsCodeBuddyRestoreWhenNotInList(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"gone-m"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "codebuddy", path, config.ModelConfig{}, config.AgentHubConfig{},
		[]acp.ModelInfo{{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"}}, "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(conn.modelCalls) != 0 {
		t.Fatalf("不在列表应不 SetModel: %v", conn.modelCalls)
	}
}

// JSONL 上次模型与 agent 当前模型相同 → 无需切换。
func TestOpenSessionACPSkipsCodeBuddyRestoreWhenSameAsCurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"glm-5.3-flash"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "codebuddy", path, codebuddyRealisticModel(), config.AgentHubConfig{},
		codebuddyAvailable(), "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(conn.modelCalls) != 0 {
		t.Fatalf("已是当前模型应不 SetModel: %v", conn.modelCalls)
	}
}

// SetModel 失败 → 降级静默，不挡激活。
func TestOpenSessionACPRestoreCodeBuddySetModelFailureDegrades(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"deepseek-v4.1-flash-1017"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "codebuddy", path, codebuddyRealisticModel(), config.AgentHubConfig{},
		codebuddyAvailable(), "glm-5.3-flash")
	// fakeChatConn.SetModel 记录调用后返回 modelErr；restoreSessionModel 应吞错。
	conn.modelErr = os.ErrPermission

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("激活本身不应失败: %v", err)
	}
	calls := waitModelCalls(conn)
	if len(calls) != 1 {
		t.Fatalf("应尝试切换一次: %v", calls)
	}
}

// I1 回归锁：B 回落仅限 codebuddy。claude 会话无模型记录 + ⚙ 默认=claude 时，
// 不得回落默认模型（保持 claude 既有「无记录即不切换」语义）。
func TestOpenSessionACPRestoreClaudeNoDefaultFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env, conn := newRestoreEnv(t, "claude", path, codebuddyRealisticModel(),
		config.AgentHubConfig{DefaultTool: "claude", DefaultModel: "glm-5.3-flash"},
		codebuddyAvailable(), "glm-5.3-flash")

	if _, err := env.app.OpenSessionACP("s1"); err != nil {
		t.Fatalf("OpenSessionACP: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(conn.modelCalls) != 0 {
		t.Fatalf("claude 无记录不应回落默认模型: %v", conn.modelCalls)
	}
}
