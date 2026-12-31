package domain

// 本文件是 agent 与界面共享的 AG-UI 扩展协议类型和元数据键。

// ContextUsageBreakdown 是一次模型请求的上下文构成（token）：系统提示词、
// 工具定义与对话消息。按请求文本估算并按该次上报的 PromptTokenCount 校准，
// 三项之和等于该次请求的实际输入 token。
type ContextUsageBreakdown struct {
	System   int64 `json:"system"`
	Tools    int64 `json:"tools"`
	Messages int64 `json:"messages"`
}

// LastPromptTokensMetadataKey 是终态事件元数据里携带的「最近一次模型请求
// 上报的 PromptTokenCount」，用于计算当前上下文占窗口的比例。
const LastPromptTokensMetadataKey = "lastPromptTokens"

// ContextBreakdownMetadataKey 是终态事件元数据里携带的最近一次请求三部分估算。
const ContextBreakdownMetadataKey = "contextBreakdown"

// ContextBreakdownCustomMetadataKey 是 ADK 事件 CustomMetadata 里保存的一次
// 模型请求分项，随 agent_events 落库，供界面取最近一次请求还原上下文构成。
const ContextBreakdownCustomMetadataKey = "arkContextBreakdown"

// InvocationIDMetadataKey 是 RUN_STARTED 元数据里携带 ADK invocation ID 的键。
// AG-UI 的 runId 标识一次 run，ADK 的 invocation ID 则可能跨审批暂停/恢复复用，
// 两者不是同一个东西：界面用这个值归并逻辑轮次，用 runId 标识当前这一轮流。
const InvocationIDMetadataKey = "invocationId"
