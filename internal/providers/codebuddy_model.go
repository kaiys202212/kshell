package providers

import (
	"encoding/json"
	"strings"
)

// codeBuddyLastModelTailLimit 扫会话尾部找上次助手模型的字节上限。
// 与 claude 同口径：模型字段在近期记录，尾部足够且便宜。
const codeBuddyLastModelTailLimit = 256 * 1024

// CodeBuddyLastAssistantModel 从 CodeBuddy 会话 JSONL 尾部取最近一次真实助手模型。
// CodeBuddy 把模型记在助手侧记录的 providerData.model（裸名），首行 session-meta
// 不带模型；agent 区分 cli（主 agent）与 create（子代理），恢复应优先主 agent 的
// 模型，避免子代理模型劫持。跳过空串与 "<synthetic>"；读失败或找不到返回空串
// （调用方静默跳过）。
func CodeBuddyLastAssistantModel(path string) string {
	tail, err := ReadTail(path, codeBuddyLastModelTailLimit)
	if err != nil || len(tail) == 0 {
		return ""
	}
	lines := strings.Split(string(tail), "\n")
	// 倒序遍历：首个 cli 行即最近的主 agent 模型，直接采用；同时记下最近的
	// 非 cli（子代理）模型，仅当没有任何 cli 行时回退使用。
	fallback := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var rec struct {
			ProviderData struct {
				Agent string `json:"agent"`
				Model string `json:"model"`
			} `json:"providerData"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		m := strings.TrimSpace(rec.ProviderData.Model)
		if m == "" || m == "<synthetic>" {
			continue
		}
		if rec.ProviderData.Agent == "cli" {
			return m
		}
		if fallback == "" {
			fallback = m
		}
	}
	return fallback
}
