// Package agui 把 adk-go 的 session.Event 转成官方 AG-UI 事件。
//
// 这个包是 L1 转换层：只做事件语义的翻译，不做任何展示决策。
// 官方 SDK 类型直接在运行时传递，不再有内部同构事件包。
// Ark 自己的 CUSTOM 扩展事件也在此包声明（见 extensions.go），与官方事件分开。
//
// 分工只有一句话：**Converter 造事件，Emitter 送事件**。
//
//	Converter.Convert(ev) []aguiev.Event   一条 ADK 事件 → 官方事件序列（纯转换，不投递）
//	Emitter.Emit(evs...) bool               官方事件序列 → 消费者（只投递，不造事件）
//
// 转换层不碰投递层：调用方拿到 Convert 的结果，交给 Emitter.Emit 即可。
package agui

import (
	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

// Emitter 把**已经转换好的**官方 AG-UI 事件交给消费者。
//
// 它不造事件、不改事件：造事件是 Converter 的事。
// 它只做一件事：按顺序 yield 出去。
//
// Emit 返回 false 表示消费者已停止（yield 回调返回 false），调用方必须立即停止。
type Emitter struct {
	yield func(aguiev.Event) bool
	// closed 记下消费者是否已经 break。iter.Seq2 的 yield 返回 false 后
	// 不能再调用 yield；置位后 Emit 永远短路，即使调用方忘了 return。
	closed bool
}

// NewEmitter 建一个投递器。yield 回调返回 false 表示消费者已经 break。
func NewEmitter(yield func(aguiev.Event) bool) *Emitter {
	return &Emitter{yield: yield}
}

// Emit 按顺序投递一批事件。
//
// 返回 false 表示消费者已停止：已投递的事件留在消费者手里，剩下的不再投递。
func (e *Emitter) Emit(evs ...aguiev.Event) bool {
	if e.closed {
		return false
	}
	for _, ev := range evs {
		if ev == nil {
			continue
		}
		if !e.yield(ev) {
			e.closed = true
			return false
		}
	}
	return true
}
