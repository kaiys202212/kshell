package chat

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yangk/kshell/internal/acp"
)

// shouldAutoResume 判断一轮失败是否值得用「继续」自动重试。
// 只认明确的瞬时网络/限流特征；未知错误一律放弃，避免把确定性失败变成循环。
func shouldAutoResume(err error, stop, stderr string) bool {
	text := strings.ToLower(stderr)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return false
		}
		var rpc *acp.RPCError
		if errors.As(err, &rpc) {
			switch rpc.Code {
			case acp.ErrCodeAuthRequired, -32601, -32602:
				return false
			}
		}
		text = strings.ToLower(err.Error()) + "\n" + text
	} else {
		switch stop {
		case "", "end_turn", "cancelled", "max_tokens", "max_turn_requests":
			return false
		case "refusal":
			// 上游常把 429 映射成 refusal；只在 stderr 有瞬时特征、且不是配额等
			// 确定性失败时续跑。
			return !containsAny(text, deterministicHints) && containsAny(text, transientHints)
		default:
			return false
		}
	}
	if containsAny(text, deterministicHints) {
		return false
	}
	return containsAny(text, transientHints)
}

var transientHints = []string{
	"rate limit", "too many requests", "too frequent", "throttl",
	"http 429", "status 429", "status: 429", "status code 429", "code 429", "code: 429",
	"error 429", "error: 429", "response 429", "response code 429",
	"http 5", "status 5", "status: 5", "status code 5", "code 5", "code: 5",
	"error 5", "error: 5", "response 5", "response code 5",
	"unavailable", "bad gateway", "gateway timeout",
	"overloaded", "temporarily unavailable",
	"timeout", "timed out", "deadline exceeded",
	"connection reset", "connection refused", "connection closed",
	"socket hang up", "unexpected eof", "stream error", "network error",
	"econnreset", "econnrefused", "etimedout", "enotfound",
}

var deterministicHints = []string{
	"authrequired", "unauthorized", "forbidden", "invalid",
	"not found", "unsupported", "quota", "billing", "insufficient",
	"context length", "too long", "maximum context",
	"permission denied", "does not exist", "canceled", "cancelled",
	// 维护窗口：文本常含 503/overloaded 等瞬时特征，但 2s 后重试必然再败
	//（2026-11-21 真机：CLI 内部连试 10+ 分钟后产出「当前分组正在维护」）。
	"maintenance", "维护",
}

func containsAny(s string, hints []string) bool {
	for _, h := range hints {
		if strings.Contains(s, h) {
			return true
		}
	}
	return false
}

const autoResumeDefaultText = "Auto-resume: continue the unfinished task. Do not repeat completed steps; if everything is done, give the final answer."

// connStderrLen / connStderrDelta 取 stderr 水位与增量。*acp.Agent 提供 O(1)
// StderrLen 与原子 StderrSince；其他实现退化为整段字符串（仅测试桩会走到）。
func connStderrLen(c Conn) int {
	if c == nil {
		return 0
	}
	if x, ok := c.(interface{ StderrLen() int }); ok {
		return x.StderrLen()
	}
	return len(c.Stderr())
}

func connStderrDelta(c Conn, mark int) (string, int) {
	if c == nil {
		return "", 0
	}
	if x, ok := c.(interface {
		StderrSince(int) (string, int)
	}); ok {
		return x.StderrSince(mark)
	}
	full := c.Stderr()
	if mark < 0 || mark > len(full) {
		return full, len(full)
	}
	return full[mark:], len(full)
}

// connAlive 判断连接是否还能发下一轮；不支持 Alive 的实现按存活处理（测试桩）。
func connAlive(c Conn) bool {
	if c == nil {
		return false
	}
	if x, ok := c.(interface{ Alive() bool }); ok {
		return x.Alive()
	}
	return true
}

// cancelAutoResumeLocked 停止待执行的续跑并让已触发的定时器失效。调用方持锁。
func (s *session) cancelAutoResumeLocked() {
	if s.autoResumeTimer != nil {
		s.autoResumeTimer.Stop()
		s.autoResumeTimer = nil
	}
	s.autoResumeToken++
}

// scheduleAutoResumeLocked 在失败收尾后安排一次续跑；调用方持锁。
// turnToken 是本轮开始时的 token：用户 Cancel/关闭会递增 token，使本轮不再续跑。
func (m *Manager) scheduleAutoResumeLocked(s *session, turnToken int64, err error, stop, stderr string) {
	if !m.autoResume || s.exited || s.info.Status != StatusReady || s.promptInFlight ||
		len(s.queue) > 0 || len(s.pending) > 0 || len(s.pendingElicit) > 0 ||
		s.autoResumeToken != turnToken || !connAlive(s.conn) {
		return
	}
	worth := shouldAutoResume(err, stop, stderr)
	if !worth {
		logf("chat: 自动续跑跳过 id=%s 非瞬时失败 err=%v stop=%q stderr=%q", s.id, err, stop, stderr)
		return
	}
	if s.autoResumeCount >= autoResumeMaxAttempts {
		logf("chat: 自动续跑放弃 id=%s 已达上限 attempts=%d", s.id, s.autoResumeCount)
		return
	}
	// 失败轮次已持续过长：CLI 往往已自行长退避重试（真机 503 连发 10+ 分钟），
	// 再自动续跑一轮仍大概率落在同一失败窗口，交给用户决策。
	if !s.turnStart.IsZero() && time.Since(s.turnStart) > autoResumeLongTurnSkip {
		logf("chat: 自动续跑放弃 id=%s 长回合 %v > %v", s.id, time.Since(s.turnStart), autoResumeLongTurnSkip)
		return
	}
	text := autoResumeDefaultText
	if m.autoResumeText != nil {
		if v := strings.TrimSpace(m.autoResumeText()); v != "" {
			text = v
		}
	}
	s.autoResumeCount++
	attempt := s.autoResumeCount
	s.cancelAutoResumeLocked()
	token := s.autoResumeToken
	turn := s.turnSeq
	delay := autoResumeDelayFor(m.autoResumeDelay, attempt, autoResumeErrorText(err, stderr))
	logf("chat: 自动续跑已排程 id=%s attempt=%d delay=%v", s.id, attempt, delay)
	s.autoResumeTimer = time.AfterFunc(delay, func() { m.fireAutoResume(s.id, s, token, turn, text) })
}

// fireAutoResume 定时器触发：重新校验状态后投递自动续跑；任何一项不满足都放弃
// （留日志，便于区分「没发」与「发了但对方不回」）。
func (m *Manager) fireAutoResume(id string, s *session, token, turn int64, text string) {
	m.mu.Lock()
	if !m.autoResume || m.byID[id] != s || s.exited || s.info.Status != StatusReady || s.promptInFlight ||
		len(s.queue) > 0 || len(s.pending) > 0 || len(s.pendingElicit) > 0 ||
		s.autoResumeToken != token || s.turnSeq != turn || !connAlive(s.conn) {
		s.autoResumeTimer = nil
		// 诊断值必须在锁内取齐再打日志：解锁后读 m.byID/s 字段会与其他 goroutine
		// 的写入竞争（map 并发读写可致 fatal error）。
		logf("chat: 自动续跑触发放弃 id=%s 在册=%v 已退出=%v 状态=%s 在途=%v 队列=%d 权限=%d/%d token=%d/%d turn=%d/%d 连接=%v",
			id, m.byID[id] == s, s.exited, s.info.Status, s.promptInFlight, len(s.queue),
			len(s.pending), len(s.pendingElicit), s.autoResumeToken, token, s.turnSeq, turn, connAlive(s.conn))
		m.mu.Unlock()
		return
	}
	s.autoResumeTimer = nil
	m.mu.Unlock()
	if err := m.deliverTurn(id, s, queuedMsg{
		blocks:    []acp.ContentBlock{{Type: "text", Text: text}},
		auto:      true,
		autoToken: token,
		autoTurn:  turn,
	}, true); err != nil {
		logf("chat: 自动续跑投递失败 id=%s err=%v", id, err)
	}
}

// autoResumeMaxAttempts 是每轮失败后自动续跑的次数上限（首次 + 2 次）。
// 一次上限对限流/短维护窗口无效；更多则会拖长确定性故障。
const autoResumeMaxAttempts = 2 // 首次失败后最多再续跑 2 次

// autoResumeLongTurnSkip 是「失败轮次已持续超过该时长即不自动续跑」的阈值：
// 失败前 CLI 已自行长退避重试多轮时，紧接一次续跑命中同一窗口的概率极高。
var autoResumeLongTurnSkip = 10 * time.Minute

// autoResumeRetryAfterCap 是 Retry-After 的采用上限：更长的等待交还用户，
// 不让会话静默挂起半小时。
var autoResumeRetryAfterCap = 60 * time.Second

// autoResumeDelayFor 计算第 attempt 次自动续跑的延迟：基准为 base（生产 2s），
// 第二次起 5×base（10s）；错误文本带 Retry-After/retryInMs 时取其值（上限 60s）。
// base<=0（测试注入）时恒为 0，保证用例无需真实等待。
func autoResumeDelayFor(base time.Duration, attempt int, text string) time.Duration {
	if base <= 0 {
		return 0
	}
	d := base
	if attempt >= 2 {
		d = base * 5
	}
	if ra := parseRetryAfter(text); ra > d {
		d = ra
	}
	if d > autoResumeRetryAfterCap {
		d = autoResumeRetryAfterCap
	}
	return d
}

// parseRetryAfter 从错误/stderr 文本解析建议等待时长：支持 Retry-After 秒数
//（HTTP 标准头形态）与 SDK transcript 的 retryInMs 毫秒形态；解析不出返回 0。
func parseRetryAfter(text string) time.Duration {
	lower := strings.ToLower(text)
	for _, marker := range []string{"retryinms", "retry_in_ms", "retry in ms"} {
		if i := strings.Index(lower, marker); i >= 0 {
			if v, ok := firstInt(lower[i+len(marker):]); ok {
				return time.Duration(v) * time.Millisecond
			}
		}
	}
	for _, marker := range []string{"retry-after", "retry_after", "retry after"} {
		i := strings.Index(lower, marker)
		if i < 0 {
			continue
		}
		if v, ok := firstInt(lower[i+len(marker):]); ok {
			return time.Duration(v) * time.Second
		}
	}
	return 0
}

// firstInt 取 s 中第一段连续数字（跳过冒号/等号/空白等分隔符）。
func firstInt(s string) (int, bool) {
	start := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			start = i
			break
		}
		if s[i] != ':' && s[i] != '=' && s[i] != ' ' && s[i] != '\t' && s[i] != '"' && s[i] != '\'' {
			return 0, false
		}
	}
	if start < 0 {
		return 0, false
	}
	end := start
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n := 0
	for _, c := range s[start:end] {
		n = n*10 + int(c-'0')
		if n > 1<<30 {
			return 0, false
		}
	}
	return n, true
}

// autoResumeErrorText 拼接续跑延迟解析用文本（错误 + 本轮 stderr 增量）。
func autoResumeErrorText(err error, stderr string) string {
	if err != nil {
		return err.Error() + "\n" + stderr
	}
	return stderr
}
