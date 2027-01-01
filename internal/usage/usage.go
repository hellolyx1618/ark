// Package usage 统一 Ark 的 token 用量统计、旁路调用记账与上下文占用估算。
//
// # 归一化
//
// 模型供应商上报的 genai.GenerateContentResponseUsageMetadata 与 CustomMetadata
// 侧袋（Anthropic 缓存写入等）经 FromGenaiMetadata / FromEvent 归一化为
// TurnUsage，Clamped 统一约束各桶关系（缓存读/写是输入的子集），Total 优先
// 服务商上报的 TotalTokenCount，缺失时把输入、输出、思考与工具输入相加。
// 预算、AG-UI 事件用量与会话账本全部复用这一口径。
//
// # 一次对话轮次（实时）
//
//  1. Runner.streamADK 收到 ADK session.Event；!Partial 的事件经
//     tokenGuard.AddUsage 计入本轮预算，超限后在下一次 BeforeModel / BeforeTool 拦截。
//  2. streamAGUI 把同一事件交给 agui.Converter：ObserveContext 用 TurnTap 观察
//     流式分片（有 UsageMetadata 就覆盖），只在 TurnComplete 提交一次，再经
//     AddTurnUsage 按模型累加到 Converter.Usage()。
//  3. 终态事件 RUN_FINISHED / RUN_ERROR 的 usage 带上 Converter.Usage()，chat
//     写入 Turn.Usage，并在回答操作栏渲染「本轮用量」卡片。
//
// # 上下文占用
//
// 同样只在实时链路的 Converter.ObserveContext 里用 ContextFill 维护：完整
// 事件带 PromptTokenCount 时 Measure(实测输入, 响应内容估算)，否则把追加内容
// 计入未测尾部估算；压缩摘要事件 ResetBoundary(摘要内容估算)，旧实测值失效。
// 终态时 withContextMeta 把 Used() 写入元数据 contextUsed / contextEstimated
// （以及最近一次请求的 contextBreakdown），chat 读取到 Turn 与 Model 信号，
// 在输入框右下角渲染百分比与分项卡片。Converter.ContextState 提供同一份
// 快照，Runner 用它写出 turn_usage 侧袋事件（见下节）。
//
// # 旁路调用
//
// 会话标题、压缩摘要、子分支等调用不计入任何一轮的页脚，也不更新最近一次
// 对话请求与上下文实测值：标题调用由 Runner.persistSideUsage 写成无 Content、
// CustomMetadata 带 side_usage 的事件落库，并经 tokenGuard.Seed 计入首轮预算；
// 压缩摘要记为 Converter.SideUsage() 并触发上下文重置，事件本身由 ADK 落库；
// 回放按 side_usage 侧袋、Compaction 与 Branch 识别旁路（Classify）。
//
// # 持久化与回放
//
// 实时链路是唯一计算处：每轮在 streamAGUI 收口（RUN_FINISHED / RUN_ERROR）
// 时由 Runner.persistTurnUsage 把 Converter.ContextState 写成一条无 Content、
// InvocationID 与所属轮次相同的 turn_usage 侧袋事件；ADK 组装提示词时跳过无
// Content 的事件，它不会进入模型历史。打开会话时 chat 的 buildHistoryTurn 从
// 原始事件重建：AddUsage 对非 partial、非旁路的对话事件简单求和得到每轮页脚
// 用量；每轮的 ContextUsed / ContextEstimated 与会话的 ContextBreakdown 直接
// 读该 invocation 最后一条 turn_usage 侧袋结果，不再共享 ContextFill 重算。
// 会话级账本 Tracker 只做持久化用量的纯累加，Classify 判断一条事件的用量与
// 是否旁路，NewTrackerFromEvents 用它回放事件流。
package usage

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// CustomMetadata 键：供应商无法放进 genai UsageMetadata 的用量侧袋，
// 以及事件回放需要的模型标识。值随 ADK 事件持久化。
const (
	// CacheCreationTokensMetadataKey 是缓存写入 token 数的侧袋键。
	CacheCreationTokensMetadataKey = "cache_creation_input_tokens"
	// CacheCreation1hTokensMetadataKey 是缓存写入里 1 小时 TTL 的部分（写入桶的子集）。
	CacheCreation1hTokensMetadataKey = "cache_creation_1h_input_tokens"
	// ModelVersionMetadataKey 是服务端回显模型名在 CustomMetadata 里的落库键。
	ModelVersionMetadataKey = "model_version"
	// RequestedModelMetadataKey 是请求模型名在 CustomMetadata 里的落库键。
	RequestedModelMetadataKey = "requested_model"
)

// TurnUsage 是一次模型调用的归一化用量。
//
// InputTokens 是总提示词大小（包含缓存读取与缓存写入）；CachedInputTokens
// 与 CacheCreationInputTokens 都是它的子集且互不重叠，所以未缓存输入等于
// InputTokens - CachedInputTokens - CacheCreationInputTokens。ThoughtsTokens
// 是模型上报的思考 token；各供应商对它的归属不同（Gemini 计入总量且独立于
// CandidatesTokenCount，OpenAI 兼容接口的 completion_tokens 已包含它），因此
// 这里只做原样保存，不擅自并入输出。
type TurnUsage struct {
	InputTokens                int64
	CachedInputTokens          int64
	CacheCreationInputTokens   int64
	CacheCreation1hInputTokens int64
	OutputTokens               int64
	ThoughtsTokens             int64
	ToolUseTokens              int64
	// TotalTokens 是服务商上报的总量；<=0 时由 Total() 按分项推算。
	TotalTokens int64

	// EventID 是这次调用提交在 ADK 事件上的 ID，作为账本幂等键。
	EventID string
	// ModelVersion 是服务端响应回显的模型名，优先用于计费与展示。
	ModelVersion string
	// RequestedModel 是调用方请求的模型名；仅在与实际计费模型不同时记录。
	RequestedModel string
	// At 是历史回放保留的事件时间；零值表示使用当前时间。
	At time.Time
}

// FromGenaiMetadata 把 genai 的 UsageMetadata 与 CustomMetadata 侧袋归一化为
// TurnUsage。u 为 nil 时返回零值。总量口径与旧版 AG-UI 转换保持一致：优先
// 使用服务商上报的 TotalTokenCount，缺失时把输入、输出、思考与工具输入四项相加。
func FromGenaiMetadata(u *genai.GenerateContentResponseUsageMetadata, custom map[string]any) TurnUsage {
	if u == nil {
		return TurnUsage{}
	}
	total := int64(u.TotalTokenCount)
	if total <= 0 {
		total = int64(u.PromptTokenCount) +
			int64(u.CandidatesTokenCount) +
			int64(u.ThoughtsTokenCount) +
			int64(u.ToolUsePromptTokenCount)
	}
	return TurnUsage{
		InputTokens:                int64(u.PromptTokenCount),
		CachedInputTokens:          int64(u.CachedContentTokenCount),
		CacheCreationInputTokens:   metadataTokens(custom, CacheCreationTokensMetadataKey),
		CacheCreation1hInputTokens: metadataTokens(custom, CacheCreation1hTokensMetadataKey),
		OutputTokens:               int64(u.CandidatesTokenCount),
		ThoughtsTokens:             int64(u.ThoughtsTokenCount),
		ToolUseTokens:              int64(u.ToolUsePromptTokenCount),
		TotalTokens:                total,
	}
}

// FromEvent 从一条 ADK 事件提取用量；事件没有 UsageMetadata 时返回零值。
func FromEvent(ev *session.Event) TurnUsage {
	if ev == nil || ev.UsageMetadata == nil {
		return TurnUsage{}
	}
	u := FromGenaiMetadata(ev.UsageMetadata, ev.CustomMetadata)
	u.EventID = ev.ID
	u.ModelVersion = EventModelVersion(ev)
	u.RequestedModel = eventString(ev.CustomMetadata, RequestedModelMetadataKey)
	return u
}

// EventModelVersion 返回事件携带的模型名：优先 LLMResponse.ModelVersion，
// 其次 CustomMetadata 里持久化的 model_version（ADK 落库可能丢掉 ModelVersion）。
func EventModelVersion(ev *session.Event) string {
	if ev == nil {
		return ""
	}
	if mv := strings.TrimSpace(ev.ModelVersion); mv != "" {
		return mv
	}
	return eventString(ev.CustomMetadata, ModelVersionMetadataKey)
}

// Clamped 返回修正后的副本：顶层计数与总量先归零下限，缓存读取/写入依次
// 限制在输入桶内，保证未缓存输入不会为负；1 小时写入桶再限制在写入桶内。
// 对有矛盾上报的供应商，这只会缩小更贵的桶，不会凭空增加费用。
func (u TurnUsage) Clamped() TurnUsage {
	if u.InputTokens < 0 {
		u.InputTokens = 0
	}
	if u.OutputTokens < 0 {
		u.OutputTokens = 0
	}
	if u.ThoughtsTokens < 0 {
		u.ThoughtsTokens = 0
	}
	if u.ToolUseTokens < 0 {
		u.ToolUseTokens = 0
	}
	if u.TotalTokens < 0 {
		u.TotalTokens = 0
	}
	if u.CachedInputTokens > u.InputTokens {
		u.CachedInputTokens = u.InputTokens
	}
	if u.CachedInputTokens < 0 {
		u.CachedInputTokens = 0
	}
	if room := u.InputTokens - u.CachedInputTokens; u.CacheCreationInputTokens > room {
		u.CacheCreationInputTokens = room
	}
	if u.CacheCreationInputTokens < 0 {
		u.CacheCreationInputTokens = 0
	}
	if u.CacheCreation1hInputTokens > u.CacheCreationInputTokens {
		u.CacheCreation1hInputTokens = u.CacheCreationInputTokens
	}
	if u.CacheCreation1hInputTokens < 0 {
		u.CacheCreation1hInputTokens = 0
	}
	return u
}

// UncachedInputTokens 返回既非缓存读取也非缓存写入的输入部分；不会为负。
func (u TurnUsage) UncachedInputTokens() int64 {
	c := u.Clamped()
	n := c.InputTokens - c.CachedInputTokens - c.CacheCreationInputTokens
	if n < 0 {
		return 0
	}
	return n
}

// Total 返回这次调用的总 token 数：优先服务商上报的总量，缺失时用
// 输入、输出、思考与工具输入四项相加。
func (u TurnUsage) Total() int64 {
	c := u.Clamped()
	if c.TotalTokens > 0 {
		return c.TotalTokens
	}
	return c.InputTokens + c.OutputTokens + c.ThoughtsTokens + c.ToolUseTokens
}

// Empty 表示所有用量字段都是 0；用于跳过没有真实计数的占位事件。
func (u TurnUsage) Empty() bool {
	return u.InputTokens == 0 &&
		u.CachedInputTokens == 0 &&
		u.CacheCreationInputTokens == 0 &&
		u.OutputTokens == 0 &&
		u.ThoughtsTokens == 0 &&
		u.ToolUseTokens == 0 &&
		u.TotalTokens == 0
}

// metadataTokens 从 CustomMetadata 读取非负整数；兼容进程内 int/int64 与
// JSON 往返后的 float64/json.Number。
func metadataTokens(custom map[string]any, key string) int64 {
	if len(custom) == 0 {
		return 0
	}
	return intField(custom[key])
}

func eventString(custom map[string]any, key string) string {
	if len(custom) == 0 {
		return ""
	}
	v, _ := custom[key].(string)
	return strings.TrimSpace(v)
}

// intField 把元数据里的数值转成非负 int64；负数、NaN 越界与不支持的类型都读作 0。
func intField(v any) int64 {
	switch n := v.(type) {
	case int:
		if n < 0 {
			return 0
		}
		return int64(n)
	case int32:
		if n < 0 {
			return 0
		}
		return int64(n)
	case int64:
		if n < 0 {
			return 0
		}
		return n
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxInt64 {
			return 0
		}
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil || i < 0 {
			return 0
		}
		return i
	default:
		return 0
	}
}
