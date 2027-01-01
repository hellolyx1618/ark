package domain

// RunErrorDetails 是护栏类运行错误的结构化进度：上限与已用量。
// 单位随错误码而定：模型调用次数、token 数、工具调用次数或秒数。
type RunErrorDetails struct {
	Limit int
	Used  int
}

// AG-UI RUN_ERROR 事件元数据里携带的上限与已用量键名。
const (
	RunErrorLimitMetadataKey = "errorLimit"
	RunErrorUsedMetadataKey  = "errorUsed"
)

// ADK 会话事件 CustomMetadata 里持久化的同名进度，历史恢复时还原。
const (
	RunErrorLimitCustomMetadataKey = "arkErrorLimit"
	RunErrorUsedCustomMetadataKey  = "arkErrorUsed"
)
