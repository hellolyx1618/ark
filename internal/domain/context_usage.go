package domain

// 本文件是 agent 与界面共享的 AG-UI 扩展协议元数据键。

// ContextBreakdownMetadataKey 是终态事件元数据里携带的最近一次请求三部分估算。
const ContextBreakdownMetadataKey = "contextBreakdown"

// ContextUsedMetadataKey 是终态事件元数据里携带的当前上下文占用：
// 最近一次实测输入加上之后追加内容（本轮回复、工具结果等）的估算尾部。
const ContextUsedMetadataKey = "contextUsed"

// ContextEstimatedMetadataKey 表示上下文占用里包含尚未被模型请求实测的估算部分。
const ContextEstimatedMetadataKey = "contextEstimated"

// ContextBreakdownCustomMetadataKey 是 ADK 事件 CustomMetadata 里保存的一次
// 模型请求分项，随 agent_events 落库，供界面取最近一次请求还原上下文构成。
const ContextBreakdownCustomMetadataKey = "arkContextBreakdown"

// InvocationIDMetadataKey 是 RUN_STARTED 元数据里携带 ADK invocation ID 的键。
// AG-UI 的 runId 标识一次 run，ADK 的 invocation ID 则可能跨审批暂停/恢复复用，
// 两者不是同一个东西：界面用这个值归并逻辑轮次，用 runId 标识当前这一轮流。
const InvocationIDMetadataKey = "invocationId"
