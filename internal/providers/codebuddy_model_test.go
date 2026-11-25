package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 取最后一条带 providerData.model 的助手侧记录的模型；session-meta 首行与
// 坏行跳过。
func TestCodeBuddyLastAssistantModelTakesLatest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	body := strings.Join([]string{
		`{"type":"session-meta","sessionId":"x"}`,
		`{"type":"message","providerData":{"agent":"cli","model":"deepseek-v4.1-flash-1017"}}`,
		`not-json`,
		`{"type":"function_call","providerData":{"agent":"cli","model":"glm-5.3-flash"}}`,
		``,
	}, "\n")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(path); got != "glm-5.3-flash" {
		t.Fatalf("got %q want glm-5.3-flash", got)
	}
}

// 子代理（agent=create）行不得劫持恢复：存在 cli 行时取 cli 行的模型。
func TestCodeBuddyLastAssistantModelIgnoresSubagent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	body := strings.Join([]string{
		`{"type":"message","providerData":{"agent":"cli","model":"deepseek-v4.1-flash-1017"}}`,
		`{"type":"message","providerData":{"agent":"create","model":"sub-m"}}`,
		``,
	}, "\n")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(path); got != "deepseek-v4.1-flash-1017" {
		t.Fatalf("应取 cli 行模型而非子代理, got %q", got)
	}
}

// 只有子代理行（无 cli 行）时回退取最后一条子代理模型，好过没有。
func TestCodeBuddyLastAssistantModelFallsBackToSubagentOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	body := `{"type":"message","providerData":{"agent":"create","model":"sub-m"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(path); got != "sub-m" {
		t.Fatalf("仅子代理行应回退取其模型, got %q", got)
	}
}

// <synthetic> 占位模型跳过。
func TestCodeBuddyLastAssistantModelSkipsSynthetic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli","model":"<synthetic>"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(path); got != "" {
		t.Fatalf("仅 synthetic 应返回空, got %q", got)
	}
}

// 空文件 / 无模型字段 / 缺失文件 → 空串。
func TestCodeBuddyLastAssistantModelEmptyOrMissing(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(empty); got != "" {
		t.Fatalf("空文件应返回空, got %q", got)
	}
	noModel := filepath.Join(dir, "nomodel.jsonl")
	body := `{"type":"message","providerData":{"agent":"cli"}}` + "\n"
	if err := os.WriteFile(noModel, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodeBuddyLastAssistantModel(noModel); got != "" {
		t.Fatalf("无模型字段应返回空, got %q", got)
	}
	if got := CodeBuddyLastAssistantModel(filepath.Join(dir, "gone.jsonl")); got != "" {
		t.Fatalf("缺失文件应返回空, got %q", got)
	}
}
