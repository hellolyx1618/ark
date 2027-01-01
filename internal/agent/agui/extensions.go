package agui

import (
	"encoding/json"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

// 这个文件集中声明 Ark 自己的 AG-UI CUSTOM 事件。官方事件类型仍直接使用
// AG-UI SDK；这些载荷是 Ark 的应用级扩展，由 agent 产出、chat 消费。

// EventSessionMeta 是首轮创建会话后回传给界面的会话元数据事件名。
//
// 标准 RUN_STARTED 只带 threadId，没有标题字段。界面收到它后把草稿会话
// 切换成真实会话并更新标题。
const EventSessionMeta = "session_meta"

// SessionMeta 是 EventSessionMeta 的载荷。
// SessionID 与同一轮 RUN_STARTED 的 threadId 相同。
type SessionMeta struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
}

// NewSessionMetaEvent 构造会话元数据事件。
func NewSessionMetaEvent(meta SessionMeta) *aguiev.CustomEvent {
	return aguiev.NewCustomEvent(EventSessionMeta, aguiev.WithValue(meta))
}

// SessionMetaFromEvent 从 CUSTOM 事件解析会话元数据；事件名或载荷不匹配时返回 false。
func SessionMetaFromEvent(e *aguiev.CustomEvent) (SessionMeta, bool) {
	if e == nil || e.Name != EventSessionMeta || e.Value == nil {
		return SessionMeta{}, false
	}
	switch v := e.Value.(type) {
	case SessionMeta:
		return v, true
	case *SessionMeta:
		if v == nil {
			return SessionMeta{}, false
		}
		return *v, true
	}
	raw, err := json.Marshal(e.Value)
	if err != nil {
		return SessionMeta{}, false
	}
	var meta SessionMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return SessionMeta{}, false
	}
	if meta.SessionID == "" && meta.Title == "" {
		return SessionMeta{}, false
	}
	return meta, true
}

// EventAgentTransfer 是 ADK 把执行转给子 agent 时的 CUSTOM 事件名。
const EventAgentTransfer = "agent_transfer"

// AgentTransfer 是 EventAgentTransfer 的载荷。
type AgentTransfer struct {
	Agent string `json:"agent"`
}

// NewAgentTransferEvent 构造子 agent 切换事件。
func NewAgentTransferEvent(agent string) *aguiev.CustomEvent {
	return aguiev.NewCustomEvent(EventAgentTransfer, aguiev.WithValue(AgentTransfer{Agent: agent}))
}

// EventCompaction 是本轮发生上下文压缩时的 CUSTOM 事件名。
// 压缩摘要本身不是助手正文，界面只用它显示一条「正在压缩」分割线。
const EventCompaction = "compaction"

// CompactionInfo 是 EventCompaction 的载荷。
type CompactionInfo struct {
	StartTimestamp string `json:"startTimestamp,omitempty"`
	EndTimestamp   string `json:"endTimestamp,omitempty"`
}

// NewCompactionEvent 构造压缩提示事件。
func NewCompactionEvent(info CompactionInfo) *aguiev.CustomEvent {
	return aguiev.NewCustomEvent(EventCompaction, aguiev.WithValue(info))
}

// CompactionFromEvent 从 CUSTOM 事件解析压缩提示；事件名或载荷不匹配时返回 false。
func CompactionFromEvent(e *aguiev.CustomEvent) (CompactionInfo, bool) {
	if e == nil || e.Name != EventCompaction || e.Value == nil {
		return CompactionInfo{}, false
	}
	switch v := e.Value.(type) {
	case CompactionInfo:
		return v, true
	case *CompactionInfo:
		if v == nil {
			return CompactionInfo{}, false
		}
		return *v, true
	}
	raw, err := json.Marshal(e.Value)
	if err != nil {
		return CompactionInfo{}, false
	}
	var info CompactionInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return CompactionInfo{}, false
	}
	return info, true
}
