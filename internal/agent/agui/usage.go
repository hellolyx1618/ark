package agui

import (
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"google.golang.org/adk/v2/session"
)

// AddUsage 把一条 ADK 事件的用量累加进 dst（按 (Provider, Model) 分组求和），返回新切片。
//
// 跳过 partial 事件：流式分片与完成它们的完整响应带同一份总量，累加会重复计数。
// ADK 的计数是 int32，官方的是 *int64——nil 表示「没上报」，0 是有效数据。
func AddUsage(dst []events.TokenUsage, ev *session.Event) []events.TokenUsage {
	if ev == nil || ev.Partial || ev.UsageMetadata == nil {
		return dst
	}
	u := ev.UsageMetadata
	total := int64(u.TotalTokenCount)
	if total == 0 {
		// 兼容不填 TotalTokenCount 的 OpenAI 兼容接口。
		total = int64(u.PromptTokenCount) +
			int64(u.CandidatesTokenCount) +
			int64(u.ThoughtsTokenCount) +
			int64(u.ToolUsePromptTokenCount)
	}
	entry := events.TokenUsage{
		// ADK 事件不带 provider 标签，留空字符串。
		Provider:          "",
		Model:             ev.ModelVersion,
		InputTokens:       events.TokenCount(int64(u.PromptTokenCount)),
		OutputTokens:      events.TokenCount(int64(u.CandidatesTokenCount)),
		TotalTokens:       events.TokenCount(total),
		ReasoningTokens:   events.TokenCount(int64(u.ThoughtsTokenCount)),
		CachedInputTokens: events.TokenCount(int64(u.CachedContentTokenCount)),
		// CacheWriteInputTokens 在 ADK 侧没有对应字段，保持 nil。
		CacheWriteInputTokens: nil,
	}
	return addTokenUsage(dst, entry)
}

// MergeUsage 把 src 里已经汇总好的用量按 (Provider, Model) 分组加到 dst 上，
// 返回新切片。审批恢复会复用同一个 Turn，但恢复后的 run 只带新消耗的部分，
// 调用方用本函数把多段 run 的用量累加，而不是让后一段覆盖前一段。
// dst 不会被原地修改。
func MergeUsage(dst, src []events.TokenUsage) []events.TokenUsage {
	out := append([]events.TokenUsage(nil), dst...)
	for _, entry := range src {
		out = addTokenUsage(out, entry)
	}
	return out
}

// addTokenUsage 把一条用量并进 dst：同一个 (Provider, Model) 分组内逐字段求和。
func addTokenUsage(dst []events.TokenUsage, entry events.TokenUsage) []events.TokenUsage {
	for i := range dst {
		if dst[i].Provider != entry.Provider || dst[i].Model != entry.Model {
			continue
		}
		dst[i].InputTokens = sumCount(dst[i].InputTokens, entry.InputTokens)
		dst[i].OutputTokens = sumCount(dst[i].OutputTokens, entry.OutputTokens)
		dst[i].TotalTokens = sumCount(dst[i].TotalTokens, entry.TotalTokens)
		dst[i].ReasoningTokens = sumCount(dst[i].ReasoningTokens, entry.ReasoningTokens)
		dst[i].CachedInputTokens = sumCount(dst[i].CachedInputTokens, entry.CachedInputTokens)
		dst[i].CacheWriteInputTokens = sumCount(dst[i].CacheWriteInputTokens, entry.CacheWriteInputTokens)
		return dst
	}
	return append(dst, entry)
}

// sumCount 把两个计数相加：两边都非 nil 才相加；一边 nil 取另一边的值；两边都 nil 仍为 nil。
func sumCount(a, b *int64) *int64 {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return events.TokenCount(*a + *b)
}
