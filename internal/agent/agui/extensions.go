package agui

import (
	"encoding/json"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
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
func NewSessionMetaEvent(meta SessionMeta) *events.CustomEvent {
	return events.NewCustomEvent(EventSessionMeta, events.WithValue(meta))
}

// SessionMetaFromEvent 从 CUSTOM 事件解析会话元数据；事件名或载荷不匹配时返回 false。
func SessionMetaFromEvent(e *events.CustomEvent) (SessionMeta, bool) {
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
func NewAgentTransferEvent(agent string) *events.CustomEvent {
	return events.NewCustomEvent(EventAgentTransfer, events.WithValue(AgentTransfer{Agent: agent}))
}
