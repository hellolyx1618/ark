package domain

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
	UpdatedAt time.Time // 最近一次活动时间，会话列表按它倒序
}
