package agent

import (
	"encoding/json"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

// EventSessionMeta 是首轮创建会话后回传给界面的会话元数据事件名。
//
// 这是 AG-UI 协议的应用级扩展（CUSTOM 事件）：标准 RUN_STARTED 只带 threadId，
// 没有标题字段。界面收到它后把草稿会话切换成真实会话并更新标题。
const EventSessionMeta = "session_meta"

// SessionMeta 是 EventSessionMeta 的载荷。
type SessionMeta struct {
	ThreadID string `json:"threadId"`
	Title    string `json:"title"`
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
	if meta.ThreadID == "" && meta.Title == "" {
		return SessionMeta{}, false
	}
	return meta, true
}
