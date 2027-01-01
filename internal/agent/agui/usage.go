package agui

import (
	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/usage"
)

// AddUsage 把一条 ADK 事件的用量累加进 dst（按 (Provider, Model) 分组求和），返回新切片。
//
// 跳过 partial 事件：流式分片与完成它们的完整响应带同一份总量，累加会重复计数。
// ADK 的计数是 int32，官方的是 *int64——nil 表示「没上报」，0 是有效数据。
func AddUsage(dst []aguiev.TokenUsage, ev *session.Event) []aguiev.TokenUsage {
	if ev == nil || ev.Partial || ev.UsageMetadata == nil {
		return dst
	}
	return AddTurnUsage(dst, usage.FromEvent(ev))
}

// AddTurnUsage 把一条归一化后的模型调用用量按 (Provider, Model) 分组加进 dst，
// 返回新切片。所有入口共用 usage.TurnUsage 的取整、缓存桶与总量口径。
func AddTurnUsage(dst []aguiev.TokenUsage, u usage.TurnUsage) []aguiev.TokenUsage {
	u = u.Clamped()
	entry := aguiev.TokenUsage{
		// ADK 事件不带 provider 标签，留空字符串。
		Provider:          "",
		Model:             u.ModelVersion,
		InputTokens:       aguiev.TokenCount(u.InputTokens),
		OutputTokens:      aguiev.TokenCount(u.OutputTokens),
		TotalTokens:       aguiev.TokenCount(u.Total()),
		ReasoningTokens:   aguiev.TokenCount(u.ThoughtsTokens),
		CachedInputTokens: aguiev.TokenCount(u.CachedInputTokens),
	}
	if u.CacheCreationInputTokens > 0 {
		entry.CacheWriteInputTokens = aguiev.TokenCount(u.CacheCreationInputTokens)
	}
	return addTokenUsage(dst, entry)
}

// MergeUsage 把 src 里已经汇总好的用量按 (Provider, Model) 分组加到 dst 上，
// 返回新切片。审批恢复会复用同一个 Turn，但恢复后的 run 只带新消耗的部分，
// 调用方用本函数把多段 run 的用量累加，而不是让后一段覆盖前一段。
// dst 不会被原地修改。
func MergeUsage(dst, src []aguiev.TokenUsage) []aguiev.TokenUsage {
	out := append([]aguiev.TokenUsage(nil), dst...)
	for _, entry := range src {
		out = addTokenUsage(out, entry)
	}
	return out
}

// addTokenUsage 把一条用量并进 dst：同一个 (Provider, Model) 分组内逐字段求和。
func addTokenUsage(dst []aguiev.TokenUsage, entry aguiev.TokenUsage) []aguiev.TokenUsage {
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
	return aguiev.TokenCount(*a + *b)
}
