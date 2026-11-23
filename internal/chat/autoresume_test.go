package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/acp"
)

func TestShouldAutoResume(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		stop   string
		stderr string
		want   bool
	}{
		{name: "429 error", err: errors.New("acp rpc error -32603: 429 Requests are too frequent"), want: true},
		{name: "503 error", err: errors.New("upstream 503 Service Unavailable"), want: true},
		{name: "http 503", err: errors.New("HTTP 503 from upstream"), want: true},
		{name: "http error 503", err: errors.New("HTTP error: 503"), want: true},
		{name: "status 429 colon", err: errors.New("status: 429"), want: true},
		{name: "error code 429", err: errors.New("error code: 429"), want: true},
		{name: "response code 503", err: errors.New("response code 503"), want: true},
		{name: "503 unavailable", err: errors.New("503 unavailable"), want: true},
		{name: "bare number token count", err: errors.New("max tokens exceeded 5024"), want: false},
		{name: "bare number line", err: errors.New("failed at line 429"), want: false},
		{name: "timeout", err: errors.New("context deadline exceeded"), want: true},
		{name: "connection reset", err: errors.New("read tcp: connection reset by peer"), want: true},
		{name: "refusal with 429 stderr", stop: "refusal", stderr: "error: 429 too many requests", want: true},
		{name: "refusal with quota", stop: "refusal", stderr: "error: 429 insufficient quota", want: false},
		{name: "refusal without transient", stop: "refusal", stderr: "model refused", want: false},
		{name: "auth required", err: &acp.RPCError{Code: acp.ErrCodeAuthRequired, Message: "authRequired"}, want: false},
		{name: "invalid params", err: &acp.RPCError{Code: -32602, Message: "invalid params"}, want: false},
		{name: "model not found", err: errors.New("model not found"), want: false},
		{name: "quota", err: errors.New("quota exceeded"), want: false},
		{name: "canceled", err: context.Canceled, want: false},
		{name: "max tokens", stop: "max_tokens", want: false},
		{name: "end turn", stop: "end_turn", want: false},
		{name: "unknown internal", err: &acp.RPCError{Code: -32603, Message: "Internal error"}, want: false},
		// 维护窗口：文本同时含 503 瞬时特征，但 2s 后重试必然再败，归确定性不续跑。
		{name: "maintenance 503", err: errors.New(`acp rpc error -32603: Internal error: API Error: 503 {"type":"overloaded_error","message":"This group is under maintenance. Please try again later."}`), want: false},
		{name: "maintenance zh", err: errors.New(`acp rpc error -32603: Internal error: API Error: 503 {"message":"当前分组正在维护，请稍后再试。"}`), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldAutoResume(tc.err, tc.stop, tc.stderr); got != tc.want {
				t.Fatalf("shouldAutoResume(%v, %q, %q) = %v, want %v", tc.err, tc.stop, tc.stderr, got, tc.want)
			}
		})
	}
}

// 自动续跑延迟：首次 2s、第二次 10s；错误里带 Retry-After（秒）或 retryInMs 时
// 取该值，下限 2s、上限 60s——固定 2s 对限流/长退避窗口无效。
func TestAutoResumeDelayFor(t *testing.T) {
	cases := []struct {
		name    string
		attempt int
		text    string
		want    time.Duration
	}{
		{name: "first plain", attempt: 1, want: 2 * time.Second},
		{name: "second plain", attempt: 2, want: 10 * time.Second},
		{name: "retry-after seconds", attempt: 1, text: "429 too many requests, retry-after: 3", want: 3 * time.Second},
		{name: "retry-after capped", attempt: 1, text: "retry after 300", want: 60 * time.Second},
		{name: "retry-after floor", attempt: 1, text: "retry-after: 1", want: 2 * time.Second},
		{name: "retryInMs", attempt: 1, text: "retryInMs 15000", want: 15 * time.Second},
		{name: "second with retry-after", attempt: 2, text: "retry-after: 30", want: 30 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := autoResumeDelayFor(2*time.Second, tc.attempt, tc.text); got != tc.want {
				t.Fatalf("autoResumeDelayFor(2s, %d, %q) = %v, want %v", tc.attempt, tc.text, got, tc.want)
			}
		})
	}
}
