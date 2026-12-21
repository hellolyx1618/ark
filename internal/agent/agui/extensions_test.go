package agui

import (
	"encoding/json"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

func TestSessionMetaCustomEventRoundTrip(t *testing.T) {
	want := SessionMeta{SessionID: "session-1", Title: "测试会话"}
	event := NewSessionMetaEvent(want)
	if event.Name != EventSessionMeta {
		t.Fatalf("事件名 = %q，期望 %q", event.Name, EventSessionMeta)
	}
	if got, ok := SessionMetaFromEvent(event); !ok || got != want {
		t.Fatalf("直接读取载荷 = %+v / %v，期望 %+v", got, ok, want)
	}

	// 事件越过 JSON 边界后 Value 会变成 map，解析仍要按字段名还原。
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var decoded events.CustomEvent
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if got, ok := SessionMetaFromEvent(&decoded); !ok || got != want {
		t.Fatalf("JSON 往返后的载荷 = %+v / %v，期望 %+v；原文 %s", got, ok, want, raw)
	}
	if got, ok := SessionMetaFromEvent(nil); ok || got != (SessionMeta{}) {
		t.Fatalf("nil 事件应解析失败，得到 %+v / %v", got, ok)
	}
}

func TestAgentTransferCustomEvent(t *testing.T) {
	event := NewAgentTransferEvent("researcher")
	if event.Name != EventAgentTransfer {
		t.Fatalf("事件名 = %q，期望 %q", event.Name, EventAgentTransfer)
	}
	payload, ok := event.Value.(AgentTransfer)
	if !ok || payload.Agent != "researcher" {
		t.Fatalf("载荷 = %#v，期望 AgentTransfer{Agent: %q}", event.Value, "researcher")
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	value, _ := got["value"].(map[string]any)
	if value["agent"] != "researcher" {
		t.Fatalf("JSON 载荷 = %s，期望 value.agent = researcher", raw)
	}
}
