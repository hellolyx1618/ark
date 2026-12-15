package agent

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/app"
)

// turnEvent 造一条事件：正文与工具调用按需拼，事件 ID 与作者显式给出。
func turnEvent(id, author, text string, partial bool, call *genai.Part) *session.Event {
	parts := make([]*genai.Part, 0, 2)
	if text != "" {
		parts = append(parts, &genai.Part{Text: text})
	}
	if call != nil {
		parts = append(parts, call)
	}
	return &session.Event{
		ID:           id,
		Author:       author,
		InvocationID: "inv-1",
		LLMResponse: model.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: parts},
			Partial: partial,
		},
	}
}

// payloadLabel 把载荷压成一行短标签，便于断言整条序列。
func payloadLabel(p app.AgentTokenPayload) string {
	if p.Kind == app.PayloadKindDelta {
		return "delta:" + p.Delta
	}
	if p.Kind == app.PayloadKindStep && p.Step != nil {
		return "step:" + stepKindName(p.Step.Kind)
	}
	return fmt.Sprintf("%s", p.Kind)
}

// payloadLabels 把载荷序列压成标签序列。
func payloadLabels(payloads []app.AgentTokenPayload) []string {
	out := make([]string, 0, len(payloads))
	for _, p := range payloads {
		out = append(out, payloadLabel(p))
	}
	return out
}

// deltaTexts 只取正文增量载荷的文本，用来断言「这一轮出了什么正文」。
func deltaTexts(payloads []app.AgentTokenPayload) []string {
	out := make([]string, 0, len(payloads))
	for _, p := range payloads {
		if p.Kind == app.PayloadKindDelta {
			out = append(out, p.Delta)
		}
	}
	return out
}

// TestTurnFullEventTextComesBeforeToolCard 锁住同一条完整事件里的顺序：
// 正文增量必须先于工具卡片，界面才能按「预叙文本 → 工具卡片 → 最终回答」分段渲染
// （docs/mixed-response-plan.md §5.7.0）。
func TestTurnFullEventTextComesBeforeToolCard(t *testing.T) {
	tm := newTurn("conv-1", nil)
	call := genai.NewPartFromFunctionCall("search_photos", map[string]any{"query": "猫"})
	ev := turnEvent("e1", "ark_agent", "我先查一下相册", false, call)

	payloads, err := tm.consume(ev)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	got := payloadLabels(payloads)
	want := []string{"delta:我先查一下相册", "step:Text", "step:Call"}
	if len(got) != len(want) {
		t.Fatalf("载荷序列 = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("载荷序列 = %v，期望 %v", got, want)
		}
	}
}

// TestTurnPartialDeltaSkippedOnErrorEvent 锁住增量正文的位置：
// 事件带错时这一轮已经结束，那半截增量正文不下发，也不算作「见过增量」。
func TestTurnPartialDeltaSkippedOnErrorEvent(t *testing.T) {
	tm := newTurn("conv-1", nil)
	broken := turnEvent("e1", "ark_agent", "半句", true, nil)
	broken.ErrorMessage = "模型炸了"

	payloads, err := tm.consume(broken)
	if err == nil {
		t.Fatalf("带错事件应返回错误")
	}
	if got := deltaTexts(payloads); len(got) != 0 {
		t.Fatalf("带错事件不该下发正文，实际 = %v", got)
	}

	// 增量没被记下，同 ID 的完整事件仍要下发正文。
	full := turnEvent("e1", "ark_agent", "半句", false, nil)
	payloads, err = tm.consume(full)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	got := deltaTexts(payloads)
	want := []string{"半句"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("正文 = %v，期望 %v", got, want)
	}
}

// TestTurnFullTextDeduplicatedByEventID 锁住去重：
// adk-go 让增量块与完成它的那次响应共享同一个事件 ID，同 ID 的全文是增量重复。
func TestTurnFullTextDeduplicatedByEventID(t *testing.T) {
	tm := newTurn("conv-1", nil)

	partial := turnEvent("e1", "ark_agent", "你好", true, nil)
	payloads, err := tm.consume(partial)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	if got := payloadLabels(payloads); len(got) != 1 || got[0] != "delta:你好" {
		t.Fatalf("增量载荷 = %v，期望 [delta:你好]", got)
	}

	full := turnEvent("e1", "ark_agent", "你好", false, nil)
	payloads, err = tm.consume(full)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	if got := deltaTexts(payloads); len(got) != 0 {
		t.Fatalf("同 ID 全文应被去重，实际正文 = %v", got)
	}
}

// TestTurnDifferentEventIDIsStillPushed 锁住去重的另一半：
// 下一轮模型调用是新的事件 ID，它的全文必须下发，否则最终答案会被吞。
func TestTurnDifferentEventIDIsStillPushed(t *testing.T) {
	tm := newTurn("conv-1", nil)

	partial := turnEvent("e1", "ark_agent", "我先查一下", true, nil)
	if _, err := tm.consume(partial); err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}

	full := turnEvent("e2", "ark_agent", "查到了", false, nil)
	payloads, err := tm.consume(full)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	got := deltaTexts(payloads)
	want := []string{"查到了"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("正文 = %v，期望 %v", got, want)
	}
	if tm.anchorID != "e2" {
		t.Fatalf("锚点 = %q，期望 e2", tm.anchorID)
	}
}

// TestTurnAnchorIsSetBeforeDeduplication 锁住锚点时机：
// 锚点要在去重之前记下。正文被增量覆盖而不下发的那条事件仍是归并后消息的主键。
func TestTurnAnchorIsSetBeforeDeduplication(t *testing.T) {
	tm := newTurn("conv-1", nil)

	partial := turnEvent("e1", "ark_agent", "你好", true, nil)
	if _, err := tm.consume(partial); err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	full := turnEvent("e1", "ark_agent", "你好", false, nil)
	if _, err := tm.consume(full); err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	if tm.anchorID != "e1" {
		t.Fatalf("锚点 = %q，期望 e1", tm.anchorID)
	}
}

// TestTurnUserEventIsNotAnchor 锁住作者判断：
// 用户提问也是一条正文非空的事件，它不能成为这一轮回答的锚点。
func TestTurnUserEventIsNotAnchor(t *testing.T) {
	tm := newTurn("conv-1", nil)

	ev := turnEvent("e0", "user", "我的问题是什么", false, nil)
	payloads, err := tm.consume(ev)
	if err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	got := deltaTexts(payloads)
	want := []string{"我的问题是什么"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("用户事件的正文 = %v，期望 %v", got, want)
	}
	if tm.anchorID != "" {
		t.Fatalf("锚点 = %q，期望空", tm.anchorID)
	}
}

// TestTurnHasTextCountsPartialDelta 锁住「本轮是否出过正文」：
// 只有增量也算出过正文，模型就不会被判成「没有返回文本」。
func TestTurnHasTextCountsPartialDelta(t *testing.T) {
	tm := newTurn("conv-1", nil)
	if tm.hasText {
		t.Fatalf("新一轮不该有正文")
	}
	partial := turnEvent("e1", "ark_agent", "你好", true, nil)
	if _, err := tm.consume(partial); err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	if !tm.hasText {
		t.Fatalf("出过增量后应有正文")
	}
}

// TestTurnInterruptedIsNotError 锁住中断的语义：
// 中断要收口（StepFinish），但不算错误，这一轮还能正常收尾。
func TestTurnInterruptedIsNotError(t *testing.T) {
	tm := newTurn("conv-1", nil)
	ev := turnEvent("e1", "ark_agent", "", false, nil)
	ev.Interrupted = true

	payloads, err := tm.consume(ev)
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("错误 = %v，期望 errInterrupted", err)
	}
	got := payloadLabels(payloads)
	want := []string{"step:Finish"}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("载荷序列 = %v，期望 %v", got, want)
	}
}

// TestTurnUsageAccumulates 锁住用量累加：只统计完整事件的用量。
func TestTurnUsageAccumulates(t *testing.T) {
	tm := newTurn("conv-1", nil)
	ev := turnEvent("e1", "ark_agent", "你好", false, nil)
	ev.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:     11,
		CandidatesTokenCount: 7,
		TotalTokenCount:      18,
	}
	if _, err := tm.consume(ev); err != nil {
		t.Fatalf("consume 返回错误：%v", err)
	}
	if tm.usage.Prompt != 11 || tm.usage.Candidates != 7 || tm.usage.Total != 18 {
		t.Fatalf("用量 = %+v，期望 prompt=11 candidates=7 total=18", tm.usage)
	}
}
