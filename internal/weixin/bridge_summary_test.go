package weixin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/hub"
)

// summaryRecorder 记录 sendmessage 请求体，并模拟 getuploadurl / CDN 上传。
type summaryRecorder struct {
	mu        sync.Mutex
	sends     []map[string]any
	failOnce  int // 第 N 次 sendmessage 返回 -14（1 起；0 = 不注入）
	failCount int
	uploads   int
}

func (s *summaryRecorder) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/sendmessage":
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			s.mu.Lock()
			s.sends = append(s.sends, m)
			n := len(s.sends)
			fail := s.failOnce == n
			if fail {
				s.failCount++
			}
			s.mu.Unlock()
			if fail {
				_, _ = io.WriteString(w, `{"errcode":-14,"errmsg":"session timeout"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"message_id":%d}`, n)
		case "/ilink/bot/getuploadurl":
			_, _ = fmt.Fprintf(w, `{"upload_full_url":"http://%s/upload?encrypted_query_param=p&filekey=f"}`, r.Host)
		case "/upload":
			_, _ = io.Copy(io.Discard, r.Body)
			s.mu.Lock()
			s.uploads++
			s.mu.Unlock()
			w.Header().Set("x-encrypted-param", "dl-param")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func (s *summaryRecorder) reset() {
	s.mu.Lock()
	s.sends = nil
	s.mu.Unlock()
}

func (s *summaryRecorder) items() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, m := range s.sends {
		msg, _ := m["msg"].(map[string]any)
		list, _ := msg["item_list"].([]any)
		if len(list) != 1 {
			continue
		}
		item, _ := list[0].(map[string]any)
		out = append(out, item)
	}
	return out
}

func newSummaryBridge(t *testing.T, s *summaryRecorder) *Bridge {
	t.Helper()
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	b := NewBridge(NewClient("tok", srv.URL), &fakeExec{
		hasCur: true, current: hub.SessionRef{ChatID: "c1"},
	}, BridgeConfig{
		Wxid: "u1", Language: "zh-CN",
		SvrMapPath: filepath.Join(t.TempDir(), "weixin-svr-map.json"),
	})
	b.client.MediaBase = srv.URL
	b.client.HTTP = srv.Client()
	b.sleep = func(time.Duration) {}
	// 建立发送上下文（入站回执先记一条，随后 clear）。
	b.HandleInbound("u1", "ct-1", "你好")
	b.FlushForTest()
	s.reset()
	return b
}

func longText(n int) string {
	return strings.Repeat("长", n)
}

// TestBridgeSummarizesOverlongTerminal：终态超长文本 → 一条摘要 + 一个 .md 文件。
func TestBridgeSummarizesOverlongTerminal(t *testing.T) {
	s := &summaryRecorder{}
	b := newSummaryBridge(t, s)
	b.SetSummaryGate(func() bool { return true })
	b.SetSummarizer(func(_ context.Context, text string, maxRunes int) (string, error) {
		if !strings.Contains(text, "长") {
			t.Errorf("摘要输入缺少正文: %q", text[:20])
		}
		if maxRunes != summaryTargetRunes {
			t.Errorf("maxRunes = %d, want %d", maxRunes, summaryTargetRunes)
		}
		return "任务完成：改了三处，测试通过。", nil
	})

	original := longText(1600)
	b.DeliverHubMessage(hub.Message{
		Kind: "agent", Event: "done", Text: original,
		Workspace: "/w/moxi-proj", Tool: "claude", SessionTitle: "会话A",
	})
	b.FlushForTest()

	items := s.items()
	if len(items) != 2 {
		t.Fatalf("出站条数 = %d, want 2（摘要 + 文件）: %+v", len(items), items)
	}
	// 第一条：摘要文本，带标题栏。
	if items[0]["type"] != float64(1) {
		t.Fatalf("第一条不是文本: %v", items[0])
	}
	text := items[0]["text_item"].(map[string]any)["text"].(string)
	if !strings.Contains(text, "【moxi-proj · claude · 会话A】") {
		t.Errorf("摘要缺少标题栏: %q", text)
	}
	if !strings.Contains(text, "任务完成：改了三处") {
		t.Errorf("摘要正文缺失: %q", text)
	}
	if strings.Count(text, "长") > 10 {
		t.Errorf("摘要仍在重复原文: %q", text)
	}
	// 第二条：file_item，len 为明文字节数，文件名 .md。
	if items[1]["type"] != float64(4) {
		t.Fatalf("第二条不是文件: %v", items[1])
	}
	fi := items[1]["file_item"].(map[string]any)
	if !strings.HasSuffix(fi["file_name"].(string), ".md") {
		t.Errorf("文件名不是 .md: %v", fi["file_name"])
	}
	if fi["len"] != fmt.Sprint(len(original)) {
		t.Errorf("len = %v, want %d", fi["len"], len(original))
	}
	media := fi["media"].(map[string]any)
	if media["encrypt_query_param"] != "dl-param" || media["encrypt_type"] != float64(1) {
		t.Errorf("媒体引用不完整: %v", media)
	}
}

// TestBridgeLongNonTerminalNotSummarized：中途事件不压缩，仍按上限切片。
func TestBridgeLongNonTerminalNotSummarized(t *testing.T) {
	s := &summaryRecorder{}
	b := newSummaryBridge(t, s)
	b.SetSummaryGate(func() bool { return true })
	b.SetSummarizer(func(context.Context, string, int) (string, error) {
		t.Fatal("中途事件不应调用摘要")
		return "", nil
	})
	b.DeliverHubMessage(hub.Message{Kind: "agent", Event: "Notification", Text: longText(1600)})
	b.FlushForTest()

	items := s.items()
	if len(items) != 2 {
		t.Fatalf("出站条数 = %d, want 2（按 1500 切片）", len(items))
	}
	for _, it := range items {
		if it["type"] != float64(1) {
			t.Fatalf("中途事件不应产生文件: %v", it)
		}
	}
}

// TestBridgeSummaryDisabledByGate：weixin.summary=false 时维持切片。
func TestBridgeSummaryDisabledByGate(t *testing.T) {
	s := &summaryRecorder{}
	b := newSummaryBridge(t, s)
	b.SetSummaryGate(func() bool { return false })
	b.SetSummarizer(func(context.Context, string, int) (string, error) {
		t.Fatal("关闭时不应调用摘要")
		return "", nil
	})
	b.DeliverHubMessage(hub.Message{Kind: "agent", Event: "done", Text: longText(1600)})
	b.FlushForTest()
	if n := len(s.items()); n != 2 {
		t.Fatalf("出站条数 = %d, want 2（切片）", n)
	}
}

// TestBridgeSummaryFallsBackToTruncate：摘要失败 → 确定性截断 + 仍发附件。
func TestBridgeSummaryFallsBackToTruncate(t *testing.T) {
	s := &summaryRecorder{}
	b := newSummaryBridge(t, s)
	b.SetSummaryGate(func() bool { return true })
	b.SetSummarizer(func(context.Context, string, int) (string, error) {
		return "", errors.New("model down")
	})
	original := longText(2000)
	b.DeliverHubMessage(hub.Message{Kind: "agent", Event: "done", Text: original})
	b.FlushForTest()

	items := s.items()
	if len(items) != 2 {
		t.Fatalf("出站条数 = %d, want 2（截断文本 + 文件）", len(items))
	}
	text := items[0]["text_item"].(map[string]any)["text"].(string)
	if n := len([]rune(text)); n > maxSendRunes {
		t.Fatalf("回落文本 %d rune 仍超上限 %d", n, maxSendRunes)
	}
	if !strings.Contains(text, "…") {
		t.Errorf("回落文本缺少省略标记: %q", text)
	}
	if items[1]["type"] != float64(4) {
		t.Fatalf("回落时附件缺失: %v", items[1])
	}
}

// TestBridgeFilePendingOnSessionExpired：文件发送遇到 -14 进 pending，
// 下次入站补发成功（不重复上传丢失内容）。
func TestBridgeFilePendingOnSessionExpired(t *testing.T) {
	s := &summaryRecorder{failOnce: 2} // 第 1 条摘要成功，第 2 条（文件）返回 -14
	b := newSummaryBridge(t, s)
	b.SetSummaryGate(func() bool { return true })
	b.SetSummarizer(func(context.Context, string, int) (string, error) {
		return "摘要", nil
	})
	b.DeliverHubMessage(hub.Message{Kind: "agent", Event: "done", Text: longText(1600)})
	b.FlushForTest()

	if n := b.PendingCount(); n != 1 {
		t.Fatalf("pending = %d, want 1（文件待补发）", n)
	}
	// 下一次入站先 flushPending，再回执。
	b.HandleInbound("u1", "ct-2", "继续")
	b.FlushForTest()
	if n := b.PendingCount(); n != 0 {
		t.Fatalf("补发后 pending = %d, want 0", n)
	}
	found := false
	for _, it := range s.items() {
		if it["type"] == float64(4) {
			found = true
		}
	}
	if !found {
		t.Fatal("补发后仍未发出文件消息")
	}
}

// TestSummaryFileName：文件名由项目/会话组成，非法字符替换，含 .md。
func TestSummaryFileName(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 8, 7, 0, time.Local)
	got := summaryFileName(hub.Message{Workspace: "/w/a:b", SessionTitle: `会话/标题?`}, now)
	if !strings.HasSuffix(got, "-20261206-090807.md") {
		t.Fatalf("文件名时间戳不符: %q", got)
	}
	if strings.ContainsAny(got, `:/\?*`) {
		t.Fatalf("文件名残留非法字符: %q", got)
	}
	if !strings.Contains(got, "a_b") || !strings.Contains(got, "会话_标题_") {
		t.Fatalf("文件名缺少项目/会话: %q", got)
	}
}
