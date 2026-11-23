package agentapi

import (
	"regexp"
	"strings"
)

// answer.go 是「短回答直投」的归属判定：用户对最近一条对话（问句或字母选
// 项题）的无指向短回复，大概率就是对该问题的回答（2026-11-23 用户口径：
// 截图事故里裸回「A」被管理者循环反问一轮）。判定纯确定性，不经 LLM。

// shortAnswerMax 是 AnswerTarget 的输入长度上限（rune）：更长的输入可能是
// 新需求，交管理者循环（其语境含 answerHintSection 提示，模型兜底）。
const shortAnswerMax = 10

// optionLineRe 匹配行首字母选项标记：可选 -/* 列表符后接 A-H + 分隔符
//（. 、 : ： ) ）。只用 ASCII 字母：中文正文里行首「A.」基本是选择题标记；
// 数字列表（1. 2.）是普通正文形态，不算选项题。 FindAllStringSubmatchIndex
// 统计出现次数，≥2 即视为在等选择。
var optionLineRe = regexp.MustCompile(`(?m)^[ \t]*[-*]?[ \t]*[A-Ha-h][ \t]*[.、:：)）]`)

// hasOptionList 报告文本是否含 ≥2 个行首字母选项（A./B. …），即「选择题」
// 形态——覆盖选项题结尾不是问号的场景（如「…你确认后，我再开工」）。
func hasOptionList(text string) bool {
	return len(optionLineRe.FindAllStringIndex(text, 2)) == 2
}

// isAllDigits 报告输入是否纯数字（含全角）：数字是命令层/编号语义（#l 切换、
// 待选菜单），归属既有守卫，不得被短回答捷径劫持。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < '０' || r > '９') {
			return false
		}
	}
	return true
}

// mentionsAnySession 报告 input 是否点名了任一活跃会话（标题或工作区末段，
// ≥2 rune，大小写不敏感；与 mentionsOtherSession 同款启发）：命中即视为
// 「有指向」，交路由/LLM，不做无脑直投。
func mentionsAnySession(input string, sessions []Session) bool {
	low := strings.ToLower(input)
	hit := func(name string) bool {
		name = strings.ToLower(strings.TrimSpace(name))
		return len([]rune(name)) >= 2 && strings.Contains(low, name)
	}
	for _, s := range sessions {
		if hit(s.Title) || hit(baseName(s.Workspace)) {
			return true
		}
	}
	return false
}

// AnswerTarget 判定输入是否为「对最近一条提问的回答」，返回应直投的会话与
// 问题原文。判定链（全过才命中）：
//  1. trim 非空且 ≤ shortAnswerMax rune；
//  2. 非纯数字（命令层语义）；
//  3. 无指向（未点名任何活跃会话标题/工作区末段）；
//  4. 存在「在提问」的会话——最后一条可见消息是 agent 消息，且以 ？/? 结尾
//     或含 ≥2 个行首字母选项；末条是 user 说明问题已被回答过，不重复直投。
//
// 有意取舍（勿当缺陷修）：不做「新鲜度」时间门——会话几天前的问句也会命中
// 直投。这是用户口径（大概率是回答）明确接受的宽松判定，且直投成功后 send
// 链落 user 消息、末条不再指向 agent，天然自限不会对同一问题反复触发。
//
// 多会话同时在问时取最后一条 agent 消息 Ts 最大者（用户口径：最近一条对话；
// 平局看 Session.LastTs）。无命中返回 ok=false，调用方落回既有分流。
func (a *API) AnswerTarget(input string) (Session, string, bool) {
	input = strings.TrimSpace(input)
	if input == "" || len([]rune(input)) > shortAnswerMax || isAllDigits(input) {
		return Session{}, "", false
	}
	sessions := a.b.ActiveSessions()
	if mentionsAnySession(input, sessions) {
		return Session{}, "", false
	}
	type waiting struct {
		s  Session
		q  string
		ts int64
	}
	var found []waiting
	for _, s := range sessions {
		if s.ID == "" {
			continue
		}
		msgs := a.b.SessionMessages(s.ID)
		if len(msgs) == 0 || msgs[len(msgs)-1].Kind != "agent" {
			continue
		}
		last := msgs[len(msgs)-1]
		text := strings.TrimSpace(last.Text)
		if strings.HasSuffix(text, "？") || strings.HasSuffix(text, "?") || hasOptionList(text) {
			found = append(found, waiting{s: s, q: text, ts: last.Ts})
		}
	}
	if len(found) == 0 {
		return Session{}, "", false
	}
	best := found[0]
	for _, w := range found[1:] {
		if w.ts > best.ts || (w.ts == best.ts && w.s.LastTs > best.s.LastTs) {
			best = w
		}
	}
	return best.s, best.q, true
}
