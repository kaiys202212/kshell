package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// ModelsFetchView 是拉取模型列表的结果：Models 为多端合并去重升序；
// Errors 为失败端点的稳定 wire key 或 `failed_detail|<proto>|<detail>`（带平台真实报错）。
type ModelsFetchView struct {
	Models []string `json:"Models"`
	Errors []string `json:"Errors"`
}

// fetchTimeout 拉取模型列表的单请求超时。
const fetchTimeout = 10 * time.Second

// 协议标识：用于错误 wire key 与错误明细标签。
const (
	protoOpenAI    = "openai"
	protoAnthropic = "anthropic"
)

// FetchAvailableModels 用前端传入的表单端点与密钥并发拉取可用模型列表并合并去重
// （编辑未保存也能拉）。协议适配全部在后端完成，前端四参签名不变：
//
//   - OpenAI 兼容端点（OpenAI/DeepSeek/DashScope/MiniMax/Moonshot/GLM/OpenRouter/…）：
//     GET {base}/models，Bearer 鉴权；若 base 未带版本段导致 404，回退 {base}/v1/models。
//   - 同一 base 的 Gemini 兜底：GET {host}/v1beta/models，x-goog-api-key，解析 models[].name。
//   - Anthropic 端点：GET {base}[/v1]/models，x-api-key + anthropic-version，按 has_more/last_id 翻页。
//
// platformID 仅透传日志用，不参与拉取。
func (a *App) FetchAvailableModels(platformID, openaiURL, anthropicURL, apiKey string) (ModelsFetchView, error) {
	oaiURL := strings.TrimRight(strings.TrimSpace(openaiURL), "/")
	antURL := strings.TrimRight(strings.TrimSpace(anthropicURL), "/")
	if oaiURL == "" && antURL == "" {
		return ModelsFetchView{}, fmt.Errorf("err.model_fetch.no_endpoint")
	}
	if platformID != "" {
		log.Printf("[model_fetch] 平台 %q 拉取模型列表", platformID)
	}

	var (
		mu     sync.Mutex
		models []string
		errs   []string
		wg     sync.WaitGroup
		seen   = map[string]bool{}
	)
	collect := func(list []string) {
		mu.Lock()
		for _, id := range list {
			if id != "" && !seen[id] {
				seen[id] = true
				models = append(models, id)
			}
		}
		mu.Unlock()
	}
	fail := func(proto string, err error) {
		key := "err.model_fetch." + proto + "_failed"
		if detail := sanitizeDetail(err.Error()); detail != "" {
			// 带平台真实错误（如 "Incorrect API key provided"），前端 translateBackend 渲染
			key = "err.model_fetch.failed_detail|" + proto + "|" + detail
		}
		mu.Lock()
		errs = append(errs, key)
		mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	wg.Add(2)
	go func() {
		defer wg.Done()
		if oaiURL == "" {
			return
		}
		list, err := fetchOpenAIEndpoint(ctx, oaiURL, apiKey)
		if err != nil {
			fail(protoOpenAI, err)
			return
		}
		collect(list)
	}()
	go func() {
		defer wg.Done()
		if antURL == "" {
			return
		}
		list, err := fetchAnthropicModels(ctx, antURL, apiKey)
		if err != nil {
			fail(protoAnthropic, err)
			return
		}
		collect(list)
	}()
	wg.Wait()

	sort.Strings(models)
	out := ModelsFetchView{Models: models, Errors: errs}
	if models == nil {
		out.Models = []string{}
	}
	// nil slice 会被 JSON 序列化成 null，前端读 length 会崩溃，统一兜底为空数组
	if errs == nil {
		out.Errors = []string{}
	}
	// 各端点失败不再整体抛错：把带平台真实报错的 Errors 交给前端逐条渲染，
	// 避免只剩一句 generic "all failed"（用户无法判断是路径错还是 key 错）。
	return out, nil
}

// fetchOpenAIEndpoint 解析一个「OpenAI 系」声明的端点：先按 OpenAI 兼容协议拉，
// 失败再尝试同主机的 Gemini 原生协议（兼容用户把 Gemini 网关填在 OpenAI Base URL）。
func fetchOpenAIEndpoint(ctx context.Context, base, apiKey string) ([]string, error) {
	models, err := fetchOpenAICompat(ctx, base, apiKey)
	if err == nil {
		return models, nil
	}
	if gm, gerr := fetchGeminiModels(ctx, base, apiKey); gerr == nil {
		return gm, nil
	}
	return nil, err
}

// fetchOpenAICompat 请求 OpenAI 兼容端点的模型列表：GET {base}/models，
// 若返回 404/405（base 未带版本段，如 DashScope compatible-mode），回退 {base}/v1/models。
func fetchOpenAICompat(ctx context.Context, base, apiKey string) ([]string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, fmt.Errorf("empty base url")
	}
	headers := map[string]string{"Authorization": "Bearer " + apiKey}
	status, body, err := httpGet(ctx, base+"/models", headers)
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK {
		return parseModels(body)
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		st2, b2, err2 := httpGet(ctx, base+"/v1/models", headers)
		if err2 != nil {
			return nil, err2
		}
		if st2 == http.StatusOK {
			return parseModels(b2)
		}
		return nil, fmt.Errorf("%s", errorDetailOr(b2, st2))
	}
	return nil, fmt.Errorf("%s", errorDetailOr(body, status))
}

// fetchAnthropicModels 请求 Anthropic 端点的模型列表：GET {base}[/v1]/models，
// x-api-key + anthropic-version 鉴权，按 has_more/last_id 用 after_id 翻页。
func fetchAnthropicModels(ctx context.Context, base, apiKey string) ([]string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, fmt.Errorf("empty base url")
	}
	endpoint := base + "/v1/models"
	if strings.HasSuffix(base, "/v1") {
		endpoint = base + "/models"
	}
	headers := map[string]string{
		"x-api-key":         apiKey,
		"anthropic-version": "2023-06-01",
	}

	var (
		out   []string
		seen  = map[string]bool{}
		after string
	)
	for page := 0; page < 50; page++ {
		u := endpoint
		if after != "" {
			u += "?after_id=" + url.QueryEscape(after)
		}
		status, body, err := httpGet(ctx, u, headers)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("%s", errorDetailOr(body, status))
		}
		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, err
		}
		for _, m := range resp.Data {
			id := strings.TrimSpace(m.ID)
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		if !resp.HasMore || resp.LastID == "" || resp.LastID == after {
			break
		}
		after = resp.LastID
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// fetchGeminiModels 请求 Gemini 原生接口：GET {host}/v1beta/models，x-goog-api-key 鉴权，
// 解析 models[].name（剥离 models/ 前缀），按 nextPageToken 翻页。
func fetchGeminiModels(ctx context.Context, base, apiKey string) ([]string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, fmt.Errorf("empty base url")
	}
	// 只取 scheme://host，忽略 base 里的路径段（兼容 .../v1beta/openai 这类 OpenAI 兼容基址）
	root := base
	if u, err := url.Parse(base); err == nil && u.Scheme != "" && u.Host != "" {
		root = u.Scheme + "://" + u.Host
	}
	endpoint := root + "/v1beta/models"
	headers := map[string]string{"x-goog-api-key": apiKey}

	var (
		out       []string
		seen      = map[string]bool{}
		pageToken string
	)
	for page := 0; page < 20; page++ {
		u := endpoint
		if pageToken != "" {
			u += "?pageToken=" + url.QueryEscape(pageToken)
		}
		status, body, err := httpGet(ctx, u, headers)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("%s", errorDetailOr(body, status))
		}
		var resp struct {
			Models []struct {
				Name string `json:"name"`
				ID   string `json:"id"`
			} `json:"models"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, err
		}
		for _, m := range resp.Models {
			id := m.Name
			if id == "" {
				id = m.ID
			}
			id = strings.TrimPrefix(strings.TrimSpace(id), "models/")
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		if resp.NextPageToken == "" || resp.NextPageToken == pageToken {
			break
		}
		pageToken = resp.NextPageToken
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// parseModels 容错解析多种返回体，按优先级提取模型 id：
// data[].id（OpenAI/Anthropic）→ models[].name（Gemini，剥 models/ 前缀）→ 顶层字符串数组；
// 去空、剥离 models/ 前缀、保序去重。
func parseModels(body []byte) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	add := func(raw string) {
		id := strings.TrimPrefix(strings.TrimSpace(raw), "models/")
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}

	var obj struct {
		Data   []map[string]any `json:"data"`
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(body, &obj); err == nil && (obj.Data != nil || obj.Models != nil) {
		for _, m := range obj.Data {
			add(firstString(m, "id", "name"))
		}
		if len(out) == 0 {
			for _, m := range obj.Models {
				add(firstString(m, "id", "name"))
			}
		}
		return out, nil
	}

	var arr []string
	if err := json.Unmarshal(body, &arr); err == nil {
		for _, s := range arr {
			add(s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("unrecognized models response")
}

// httpGet 发起 GET 并读取（有上限的）响应体，返回状态码与 body；非 2xx 也正常返回 body 供解析错误。
func httpGet(ctx context.Context, rawURL string, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, body, nil
}

// errorDetailOr 从错误响应体里提取平台真实报错信息；解析不到时回落到 "http <code>"。
func errorDetailOr(body []byte, status int) string {
	if msg := platformErrMessage(body); msg != "" {
		return msg
	}
	return fmt.Sprintf("http %d", status)
}

// platformErrMessage 尽力从各种错误体里取人类可读消息：
// {"error":{"message":"..."}} / {"error":{"code":..,"message":"..."}} / {"error":"..."} / {"message":"..."}
func platformErrMessage(body []byte) string {
	var obj struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return ""
	}
	if len(obj.Error) > 0 {
		var s string
		if json.Unmarshal(obj.Error, &s) == nil && strings.TrimSpace(s) != "" {
			return s
		}
		var eo struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(obj.Error, &eo) == nil && strings.TrimSpace(eo.Message) != "" {
			return eo.Message
		}
	}
	return obj.Message
}

// firstString 取 map 中首个非空字符串字段值。
func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

// sanitizeDetail 清理错误明细：去掉 wire key 分隔符 |、换行，截断到 200 字，避免撑爆 UI。
func sanitizeDetail(s string) string {
	s = strings.ReplaceAll(s, "|", "/")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
