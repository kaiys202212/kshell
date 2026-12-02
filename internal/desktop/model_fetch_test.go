package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFetchAvailableModelsUsesFormValues 验证拉取用的是前端传入的表单值
// （而非已保存配置），编辑未保存也能拉。
func TestFetchAvailableModelsUsesFormValues(t *testing.T) {
	var oaiPath, antPath string
	oai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oaiPath = r.URL.Path
		if got := r.Header.Get("Authorization"); got != "Bearer form-key" {
			t.Errorf("OpenAI 鉴权头 = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "m-b"}, {"id": "m-a"}}})
	}))
	defer oai.Close()
	ant := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		antPath = r.URL.Path
		if got := r.Header.Get("x-api-key"); got != "form-key" {
			t.Errorf("Anthropic 鉴权头 = %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got == "" {
			t.Error("缺 anthropic-version 头")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "m-a"}, {"id": "m-c"}}})
	}))
	defer ant.Close()

	app, _ := newModelApp(t)
	v, err := app.FetchAvailableModels("p1", oai.URL, ant.URL, "form-key")
	if err != nil {
		t.Fatalf("FetchAvailableModels: %v", err)
	}
	if oaiPath != "/models" {
		t.Fatalf("OpenAI 路径 = %q", oaiPath)
	}
	if antPath != "/v1/models" {
		t.Fatalf("Anthropic 路径 = %q", antPath)
	}
	if len(v.Errors) != 0 {
		t.Fatalf("不应有错误: %v", v.Errors)
	}
	// Errors 无失败时也必须是非 nil 空数组：nil slice 会被 JSON 序列化成 null，
	// 前端直接读 modelFetchErrors.length 会整页崩溃。
	if v.Errors == nil {
		t.Fatal("Errors 应为空数组而非 nil（JSON 序列化为 [] 而非 null）")
	}
	if b, _ := json.Marshal(v); strings.Contains(string(b), `"Errors":null`) {
		t.Fatalf("Errors 不应序列化为 null: %s", b)
	}
	if strings.Join(v.Models, ",") != "m-a,m-b,m-c" {
		t.Fatalf("合并去重排序失败: %#v", v.Models)
	}
}

func TestFetchAvailableModelsPartialFailure(t *testing.T) {
	oai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer oai.Close()
	ant := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "m-c"}}})
	}))
	defer ant.Close()

	app, _ := newModelApp(t)
	v, err := app.FetchAvailableModels("p1", oai.URL, ant.URL, "k")
	if err != nil {
		t.Fatalf("单端失败不应整体报错: %v", err)
	}
	if strings.Join(v.Models, ",") != "m-c" {
		t.Fatalf("应仅保留成功端结果: %#v", v.Models)
	}
	if len(v.Errors) != 1 || !strings.Contains(v.Errors[0], "openai") {
		t.Fatalf("应记录 openai 失败 key: %v", v.Errors)
	}
}

func TestFetchAvailableModelsNoEndpoint(t *testing.T) {
	app, _ := newModelApp(t)
	// 双端点均为空应报 no_endpoint，与已保存配置无关。
	if _, err := app.FetchAvailableModels("p1", "", "", ""); err == nil {
		t.Fatal("两端都未配置应报错")
	}
	if _, err := app.FetchAvailableModels("p1", "   ", "", ""); err == nil {
		t.Fatal("空白端点也应报错")
	}
}

// TestParseModelsShapes 覆盖三种返回体：OpenAI/Anthropic 的 data[].id、
// Gemini 的 models[].name（需剥离 models/ 前缀）、以及顶层字符串数组兜底。
func TestParseModelsShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"openai", `{"data":[{"id":"gpt-4.1"},{"id":"gpt-4o"}]}`, "gpt-4.1,gpt-4o"},
		{"anthropic", `{"data":[{"id":"claude-sonnet-4-5"}],"has_more":false}`, "claude-sonnet-4-5"},
		{"gemini", `{"models":[{"name":"models/gemini-2.5-flash"},{"name":"models/gemini-2.5-pro"}]}`, "gemini-2.5-flash,gemini-2.5-pro"},
		{"gemini-id", `{"models":[{"id":"gemini-3-flash"}]}`, "gemini-3-flash"},
		{"top-array", `["a","models/b"," a "]`, "a,b"},
		{"empty-data", `{"data":[]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseModels([]byte(c.body))
			if err != nil {
				t.Fatalf("parseModels: %v", err)
			}
			if strings.Join(got, ",") != c.want {
				t.Fatalf("parseModels = %#v, want %q", got, c.want)
			}
		})
	}
}

// TestFetchGeminiModels 验证 Gemini 原生接口：/v1beta/models、x-goog-api-key 鉴权、
// models[].name 剥前缀、nextPageToken 翻页合并。
func TestFetchGeminiModels(t *testing.T) {
	var gotPaths []string
	var gotKeys []string
	var gotPageTokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		gotKeys = append(gotKeys, r.Header.Get("x-goog-api-key"))
		gotPageTokens = append(gotPageTokens, r.URL.Query().Get("pageToken"))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("pageToken") == "p2" {
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "models/gemini-2.5-flash-001"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models":        []map[string]string{{"name": "models/gemini-2.5-flash"}, {"name": "models/gemini-2.5-pro"}},
			"nextPageToken": "p2",
		})
	}))
	defer srv.Close()

	got, err := fetchGeminiModels(context.Background(), srv.URL, "gk")
	if err != nil {
		t.Fatalf("fetchGeminiModels: %v", err)
	}
	if strings.Join(got, ",") != "gemini-2.5-flash,gemini-2.5-pro,gemini-2.5-flash-001" {
		t.Fatalf("gemini 解析/翻页结果 = %#v", got)
	}
	if len(gotPaths) != 2 || gotPaths[0] != "/v1beta/models" {
		t.Fatalf("请求路径 = %#v", gotPaths)
	}
	for _, k := range gotKeys {
		if k != "gk" {
			t.Fatalf("x-goog-api-key = %q", k)
		}
	}
	if gotPageTokens[1] != "p2" {
		t.Fatalf("第二页 pageToken = %q", gotPageTokens[1])
	}
}

// TestFetchAnthropicPagination 验证 Anthropic 分页：has_more+last_id 作为 after_id 续翻。
func TestFetchAnthropicPagination(t *testing.T) {
	var gotAfter []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		after := r.URL.Query().Get("after_id")
		gotAfter = append(gotAfter, after)
		w.Header().Set("Content-Type", "application/json")
		if after == "a" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"id": "b"}}, "has_more": false, "last_id": "b",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": "a"}}, "has_more": true, "last_id": "a",
		})
	}))
	defer srv.Close()

	got, err := fetchAnthropicModels(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatalf("fetchAnthropicModels: %v", err)
	}
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("anthropic 翻页结果 = %#v", got)
	}
	if len(gotAfter) != 2 || gotAfter[1] != "a" {
		t.Fatalf("after_id 翻页 = %#v", gotAfter)
	}
}

// TestFetchAvailableModelsErrorDetail 验证全失败时把平台真实错误信息带进 Errors，
// 而不是只报 generic "all failed"（截图现象：用户无从判断原因）。
func TestFetchAvailableModelsErrorDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
	}))
	defer srv.Close()

	app, _ := newModelApp(t)
	v, err := app.FetchAvailableModels("p1", srv.URL, "", "bad")
	if err != nil {
		t.Fatalf("不应抛错，改为在 Errors 里带明细: %v", err)
	}
	if len(v.Errors) != 1 {
		t.Fatalf("Errors = %#v", v.Errors)
	}
	if !strings.Contains(v.Errors[0], "failed_detail") || !strings.Contains(v.Errors[0], "Incorrect API key") {
		t.Fatalf("应携带真实错误明细: %q", v.Errors[0])
	}
	if len(v.Models) != 0 {
		t.Fatalf("失败时不应有模型: %#v", v.Models)
	}
}

// TestOpenAICompatV1Fallback 验证 base 未带版本段且 /models 404 时回退 /v1/models。
func TestOpenAICompatV1Fallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "qwen3-coder-plus"}}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	got, err := fetchOpenAICompat(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatalf("fetchOpenAICompat: %v", err)
	}
	if strings.Join(got, ",") != "qwen3-coder-plus" {
		t.Fatalf("v1 回退结果 = %#v", got)
	}
}
