package desktop

import (
	"errors"
	"testing"

	"github.com/yangk/kshell/internal/acp"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/providers"
)

// 工作区新建 codebuddy 会话：创建模型（裸名）在 agent 自报列表
// （custom-local: 前缀形态）命中 → 建后 SetModel 对齐。
func TestApplyCreateModelCodeBuddySwitches(t *testing.T) {
	app, conn, _, id := setModelAppTool(t, config.ModelConfig{}, "codebuddy", acp.SessionStart{
		Models: &acp.SessionModelState{
			AvailableModels: []acp.ModelInfo{
				{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
				{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
			},
			CurrentModelID: "glm-5.3-flash",
		},
	})
	app.applyCreateModel(id, "codebuddy", "deepseek-v4.1-flash-1017")
	// 命中 agent 上报条目 → 下发其完整 ID（canonical 形态，Current 回报才能精确对齐）。
	if len(conn.modelCalls) != 1 || conn.modelCalls[0] != "custom-local:deepseek-v4.1-flash-1017" {
		t.Fatalf("modelCalls = %v, want [custom-local:deepseek-v4.1-flash-1017]", conn.modelCalls)
	}
}

// 创建模型已不在可用列表（平台/模型配置已改）→ 降级：不调 SetModel、不报错。
func TestApplyCreateModelMissingDegrades(t *testing.T) {
	app, conn, _, id := setModelAppTool(t, config.ModelConfig{}, "codebuddy", acp.SessionStart{
		Models: &acp.SessionModelState{
			AvailableModels: []acp.ModelInfo{{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"}},
			CurrentModelID:  "glm-5.3-flash",
		},
	})
	app.applyCreateModel(id, "codebuddy", "deepseek-v4.1-flash-1017")
	if len(conn.modelCalls) != 0 {
		t.Fatalf("modelCalls = %v, want 空（降级跳过）", conn.modelCalls)
	}
}

// 与 agent 当前模型相同（宽松归一）→ 无需切换。
func TestApplyCreateModelSameAsCurrentSkips(t *testing.T) {
	app, conn, _, id := setModelAppTool(t, config.ModelConfig{}, "codebuddy", acp.SessionStart{
		Models: &acp.SessionModelState{
			AvailableModels: []acp.ModelInfo{{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"}},
			CurrentModelID:  "glm-5.3-flash",
		},
	})
	app.applyCreateModel(id, "codebuddy", "glm-5.3-flash")
	if len(conn.modelCalls) != 0 {
		t.Fatalf("modelCalls = %v, want 空（已是当前模型）", conn.modelCalls)
	}
}

// 工作区新建链路端到端：OpenWorkspaceACP 显式模型 → 建后已对齐（回归锁）。
func TestOpenWorkspaceACPCodeBuddyAppliesModel(t *testing.T) {
	conn := &fakeChatConn{start: acp.SessionStart{Models: &acp.SessionModelState{
		AvailableModels: []acp.ModelInfo{
			{ModelID: "glm-5.3-flash", Name: "GLM-5.3-Flash"},
			{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
		},
		CurrentModelID: "glm-5.3-flash",
	}}, waitCh: make(chan struct{})}
	env := newChatTestApp(t, &providers.ACPDetection{Available: true, Source: "path", BinPath: "codebuddy"}, &fakeChatCaptureBackend{conn: conn})
	env.app.mu.Lock()
	env.app.opts.Config.SessionMode = config.SessionModeACP
	env.app.opts.Providers = []providers.Provider{providers.Claude{}, providers.CodeBuddy{}}
	env.app.tools = append(env.app.tools, discovery.Tool{
		ID: "codebuddy", Name: "CodeBuddy", BinPath: "codebuddy", Installed: true,
		ACP: &providers.ACPDetection{Available: true, Source: "path", BinPath: "codebuddy"},
	})
	env.app.mu.Unlock()

	opened, err := env.app.OpenWorkspaceACP(`D:\w`, "codebuddy", "deepseek-v4.1-flash-1017")
	if err != nil {
		t.Fatalf("OpenWorkspaceACP: %v", err)
	}
	if opened.Chat == nil {
		t.Fatalf("应走聊天路径: %+v", opened)
	}
	if len(conn.modelCalls) != 1 || conn.modelCalls[0] != "custom-local:deepseek-v4.1-flash-1017" {
		t.Fatalf("modelCalls = %v, want [custom-local:deepseek-v4.1-flash-1017]", conn.modelCalls)
	}
}

// SetModel 失败 → 降级：吞错不外抛，不挡会话继续。
func TestApplyCreateModelSetModelFailureDegrades(t *testing.T) {
	app, conn, _, id := setModelAppTool(t, config.ModelConfig{}, "codebuddy", acp.SessionStart{
		Models: &acp.SessionModelState{
			AvailableModels: []acp.ModelInfo{
				{ModelID: "custom-local:deepseek-v4.1-flash-1017", Name: "minekuai: deepseek-v4.1-flash-1017"},
			},
			CurrentModelID: "glm-5.3-flash",
		},
	})
	conn.modelErr = errors.New("set_model boom")
	app.applyCreateModel(id, "codebuddy", "deepseek-v4.1-flash-1017")
	if len(conn.modelCalls) != 1 {
		t.Fatalf("modelCalls = %v, want 1（已尝试切换）", conn.modelCalls)
	}
	// 错误被吞掉（applyCreateModel 无返回值，跑到这里即未 panic）
}

// opencode 分支保持既有行为：applyCreateModel 仍走 applyOpenCodeCreateModel。
// 裸名在原生列表不命中时 resolveOpenCodeModelID 原样透传（SetModel 由 agent 报错，
// 这里只锁「仍会尝试切换」不回归为降级跳过）。
func TestApplyCreateModelOpenCodeStillAttempts(t *testing.T) {
	app, conn, _, id := setModelAppTool(t, config.ModelConfig{}, "opencode", acp.SessionStart{
		Models: &acp.SessionModelState{
			AvailableModels: []acp.ModelInfo{{ModelID: "kshell-p1/a1", Name: "Alpha: a1"}},
			CurrentModelID:  "kshell-p1/a1",
		},
	})
	app.applyCreateModel(id, "opencode", "a1")
	if len(conn.modelCalls) != 1 {
		t.Fatalf("modelCalls = %v, want 1（opencode 维持原样透传，不走降级）", conn.modelCalls)
	}
}
