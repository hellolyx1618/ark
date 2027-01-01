package usage

// ContextUsageBreakdown 是一次模型请求的上下文构成（token）：系统提示词、
// 工具定义与对话消息。按请求文本估算并按该次上报的 PromptTokenCount 校准，
// 三项之和等于该次请求的实际输入 token。
type ContextUsageBreakdown struct {
	System   int64 `json:"system"`
	Tools    int64 `json:"tools"`
	Messages int64 `json:"messages"`
}
