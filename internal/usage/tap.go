package usage

import (
	"google.golang.org/adk/v2/session"
)

// TurnTap 从 ADK 事件流中累计一次模型调用的用量。
//
// 流式分片的 UsageMetadata 可能是累计值（前面的分片带运行中总量，最后一片带
// 本次调用的最终总量），所以 Observe 每次覆盖上一次观察到的值，只在
// TurnComplete 时提交一次并清空；Peek 返回当前累计值，供实时界面显示。
// 零值可用，不适合并发使用（一条事件迭代器配一个）。
type TurnTap struct {
	last         TurnUsage
	modelVersion string
}

// Observe 记录事件的模型名与 UsageMetadata。没有 UsageMetadata 的事件不会
// 改动用量，但仍会捕获它携带的模型名。
func (t *TurnTap) Observe(ev *session.Event) {
	if ev == nil {
		return
	}
	if mv := EventModelVersion(ev); mv != "" {
		t.modelVersion = mv
	}
	if ev.UsageMetadata == nil {
		return
	}
	u := FromEvent(ev)
	if u.ModelVersion == "" {
		u.ModelVersion = t.modelVersion
	}
	t.last = u
}

// Commit 在事件是 TurnComplete 且累计用量非零时返回本次调用用量，并重置状态
// 供下一次模型调用使用；其余情况返回零值与 false。应在 Observe 之后调用。
func (t *TurnTap) Commit(ev *session.Event) (TurnUsage, bool) {
	if ev == nil || !ev.TurnComplete {
		return TurnUsage{}, false
	}
	if mv := EventModelVersion(ev); mv != "" {
		t.modelVersion = mv
	}
	u := t.last
	if u.ModelVersion == "" {
		u.ModelVersion = t.modelVersion
	}
	if ev.ID != "" {
		u.EventID = ev.ID
	}
	t.last = TurnUsage{}
	t.modelVersion = ""
	if u.Empty() {
		return TurnUsage{}, false
	}
	return u, true
}

// Peek 返回最近一次观察到的用量，不改变状态。
func (t *TurnTap) Peek() TurnUsage { return t.last }

// Reset 清空累计状态。
func (t *TurnTap) Reset() { *t = TurnTap{} }
