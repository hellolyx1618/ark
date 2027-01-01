package agui

import (
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

func TestEmitterDoesNotCallYieldAfterConsumerBreak(t *testing.T) {
	ev := aguiev.NewRunStartedEvent("thread-1", "run-1")
	calls := 0
	e := NewEmitter(func(aguiev.Event) bool {
		calls++
		return calls == 1
	})

	if e.Emit(ev, ev) {
		t.Fatal("第二个事件的 yield 返回 false 后，Emit 应返回 false")
	}
	if calls != 2 {
		t.Fatalf("yield 调用次数 = %d，期望 2", calls)
	}

	if e.Emit(ev) {
		t.Fatal("关闭后的 Emit 应继续返回 false")
	}
	if calls != 2 {
		t.Fatalf("关闭后不应再调用 yield，实际调用 %d 次", calls)
	}
}
