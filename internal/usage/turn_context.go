package usage

// TurnContextKey 标记一条事件的 CustomMetadata 携带某一轮结束时的上下文
// 占用结果（context_used / context_estimated / context_breakdown）。实时链路
// 是唯一计算处：Converter 在轮次收口时把 ContextFill 与最近一次请求分项交给
// Runner，Runner 写一条无 Content 的侧袋事件落库。历史回放与账本只读这份
// 结果，不再从事件流重算一遍估算，保证实时与回放看到的是同一份数据。
const TurnContextKey = "ark_turn_usage"

// TurnContextAuthor 是承载每轮上下文结果的事件作者名。这类事件没有 Content，
// 不会进入模型提示词，也不自成对话轮次；InvocationID 与所属轮次相同。
const TurnContextAuthor = "ark_turn_usage"

// TurnContext 是一轮结束时持久化的上下文占用结果。
type TurnContext struct {
	// Used 是当时的上下文占用：最近实测输入加上之后追加内容的估算尾部。
	Used int64
	// Estimated 表示 Used 含尚未被模型请求实测的估算部分。
	Estimated bool
	// Breakdown 是当时最近一次模型请求的三部分分项；nil 表示没有分项。
	Breakdown *ContextUsageBreakdown
}

// TurnContextMetadata 把一轮上下文结果编码成 CustomMetadata，随事件持久化。
func TurnContextMetadata(used int64, estimated bool, bd *ContextUsageBreakdown) map[string]any {
	rec := map[string]any{
		"context_used":      used,
		"context_estimated": estimated,
	}
	if bd != nil {
		rec["context_breakdown"] = map[string]any{
			"system":   bd.System,
			"tools":    bd.Tools,
			"messages": bd.Messages,
		}
	}
	return map[string]any{TurnContextKey: rec}
}

// TurnContextFrom 读出侧袋里的每轮上下文结果；数字可能经过 JSON 往返，
// 统一走 intField 兼容解析。没有侧袋时 ok 为 false。
func TurnContextFrom(meta map[string]any) (TurnContext, bool) {
	if len(meta) == 0 {
		return TurnContext{}, false
	}
	rec, ok := meta[TurnContextKey].(map[string]any)
	if !ok {
		return TurnContext{}, false
	}
	tc := TurnContext{
		Used:      intField(rec["context_used"]),
		Estimated: boolField(rec["context_estimated"]),
	}
	if bd, ok := rec["context_breakdown"].(map[string]any); ok {
		tc.Breakdown = &ContextUsageBreakdown{
			System:   intField(bd["system"]),
			Tools:    intField(bd["tools"]),
			Messages: intField(bd["messages"]),
		}
	}
	return tc, true
}

// IsTurnContextEvent 报告一条事件的 CustomMetadata 是否只是每轮上下文结果。
func IsTurnContextEvent(meta map[string]any) bool {
	_, ok := TurnContextFrom(meta)
	return ok
}

func boolField(v any) bool {
	b, _ := v.(bool)
	return b
}
