package model

import "time"

// AgentAppName 与 AgentUserID 是本机桌面应用传给 ADK session.Service 的固定标识。
const (
	AgentAppName = "ark"
	AgentUserID  = "local"
)

// Conversation 是一条对话会话。ID 是 ADK session.Service 生成的 UUID 字符串。
type Conversation struct {
	ID        string
	Title     string
	CreatedAt time.Time
}

// Message 是对话里的一条消息。ID 是事件 UUID；ToolCalls 从 content 里的函数部件推导。
type Message struct {
	ID        string
	ConvID    string
	Role      string // user | assistant | tool
	Content   string
	ToolCalls string
	CreatedAt time.Time

	// InvocationID 是这条消息所属的一轮对话。同一轮的 assistant 事件会被归并成
	// 一条消息，用它判断两条事件是否属于同一轮。
	InvocationID string `json:"-"`
}
