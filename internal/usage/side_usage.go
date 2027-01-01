package usage

import "strings"

// SideUsageKey 标记一条事件的 CustomMetadata 携带一次旁路调用（会话标题、
// 压缩摘要等）的用量：它花了会话的钱，但不是一段对话内容，不应进入本轮
// 页脚、最近一次请求或上下文占用。没有这个标记，账本重建会把任何带
// UsageMetadata 的事件都当成对话轮次。
const SideUsageKey = "side_usage"

// SideUsageAuthor 是承载旁路用量的事件作者名。这类事件没有 Content，
// 不会进入模型提示词，也不自成对话轮次。
const SideUsageAuthor = "ark_side_usage"

// SideUsageMetadata 把一次旁路调用用量编码成 CustomMetadata，随事件持久化。
// kind 用来区分来源（如 "title"），只做记录，不参与计算。
func SideUsageMetadata(kind, model string, u TurnUsage) map[string]any {
	u = u.Clamped()
	rec := map[string]any{
		"kind":                        kind,
		"model":                       strings.TrimSpace(model),
		"input_tokens":                u.InputTokens,
		"cached_input_tokens":         u.CachedInputTokens,
		"cache_creation_input_tokens": u.CacheCreationInputTokens,
		"cache_creation_1h_tokens":    u.CacheCreation1hInputTokens,
		"output_tokens":               u.OutputTokens,
		"thoughts_tokens":             u.ThoughtsTokens,
		"tool_use_tokens":             u.ToolUseTokens,
		"total_tokens":                u.TotalTokens,
	}
	if req := strings.TrimSpace(u.RequestedModel); req != "" && req != rec["model"] {
		rec["requested_model"] = req
	}
	return map[string]any{SideUsageKey: rec}
}

// SideUsageFrom 读出侧袋里的旁路调用用量；数字可能经过 JSON 往返，统一按
// float64/json.Number 兼容解析。没有侧袋时 ok 为 false。
func SideUsageFrom(meta map[string]any) (kind, model string, u TurnUsage, ok bool) {
	if len(meta) == 0 {
		return "", "", TurnUsage{}, false
	}
	rec, ok := meta[SideUsageKey].(map[string]any)
	if !ok {
		return "", "", TurnUsage{}, false
	}
	kind, _ = rec["kind"].(string)
	model, _ = rec["model"].(string)
	model = strings.TrimSpace(model)
	requested, _ := rec["requested_model"].(string)
	u = TurnUsage{
		InputTokens:                intField(rec["input_tokens"]),
		CachedInputTokens:          intField(rec["cached_input_tokens"]),
		CacheCreationInputTokens:   intField(rec["cache_creation_input_tokens"]),
		CacheCreation1hInputTokens: intField(rec["cache_creation_1h_tokens"]),
		OutputTokens:               intField(rec["output_tokens"]),
		ThoughtsTokens:             intField(rec["thoughts_tokens"]),
		ToolUseTokens:              intField(rec["tool_use_tokens"]),
		TotalTokens:                intField(rec["total_tokens"]),
		ModelVersion:               model,
		RequestedModel:             strings.TrimSpace(requested),
	}
	return kind, model, u, true
}

// IsSideUsageEvent 报告一条事件的 CustomMetadata 是否只是旁路用量记录。
func IsSideUsageEvent(meta map[string]any) bool {
	_, _, _, ok := SideUsageFrom(meta)
	return ok
}
