package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/app"
)

// errInterrupted 标记一轮对话被用户中断：不是错误，只是这一轮到此为止。
var errInterrupted = errors.New("ark/agent: 对话被中断")

// turn 是一轮对话的状态：事件流里的协议规则都收在这里。
//
// 一轮 = 一次 Runner.Run = 用户一次提问 + 完整的 agent 循环。turn 只做两件事：
// 把一条 ADK 事件翻译成要下发的载荷序列，以及记住这一轮已经发生了什么
// （正文是否出过、锚点是谁、哪些全文已经推过）。
type turn struct {
	convID string
	lookup app.ArtifactMetaLookup

	usage app.TokenUsage

	// anchorID 是本轮第一条 assistant 事件的 ID，也就是这一轮回答的锚点。
	// 落库归并按 invocation_id 把这一轮合成一条消息，ID 取组内第一个事件，
	// 所以锚点就是库内主键，MsgID 拿它不必回查数据库。
	anchorID string
	// partialSeen 记录见过增量的事件 ID；adk-go 让 partial 块与完成它们的
	// 那次响应共享同一个事件 ID，所以同 ID 的全文是增量的重复。
	partialSeen map[string]bool
	// pushedFull 记录已经推过全文的事件 ID，避免同一条事件重复下发。
	pushedFull map[string]bool
	// hasText 记录本轮是否出过正文。
	hasText bool
}

// newTurn 建一轮对话的状态。
func newTurn(convID string, lookup app.ArtifactMetaLookup) *turn {
	return &turn{
		convID:      convID,
		lookup:      lookup,
		partialSeen: map[string]bool{},
		pushedFull:  map[string]bool{},
	}
}

// consume 把一条 ADK 事件翻译成要下发的载荷序列，并更新本轮状态。
//
// 顺序即协议：完整事件的正文增量在同一条事件的工具卡片之前
// （docs/mixed-response-plan.md §5.7.0），界面才能按「预叙文本 → 工具卡片 →
// 最终回答」分段渲染。增量块排在错误检查之后：事件带错时这一轮已经结束，
// 剩下的半截正文不该再出去。
//
// 返回的 error 表示这条事件终结了这一轮：errInterrupted 是用户中断（不算错误），
// 其余是框架或模型级错误。错误事件仍会产出它自己的载荷（步骤等），由调用方先发完再收尾。
func (t *turn) consume(ev *session.Event) ([]app.AgentTokenPayload, error) {
	t.usage = app.AddEventUsage(t.usage, ev)
	if ev.Interrupted {
		return []app.AgentTokenPayload{t.finish()}, errInterrupted
	}

	delta := textParts(ev.Content)
	var payloads []app.AgentTokenPayload
	// 完整事件的正文先于同一事件的工具卡片下发。增量块留到错误检查之后：
	// 事件带错时框架已经终止了这一轮，那段增量正文不该再出去。
	if delta != "" && !ev.Partial {
		if payload, ok := t.textPayload(ev, delta); ok {
			payloads = append(payloads, payload)
		}
	}
	for _, se := range app.FromADKEvent(ev, t.lookup) {
		step := se
		payloads = append(payloads, app.AgentTokenPayload{
			ConvID: t.convID,
			Kind:   app.PayloadKindStep,
			Step:   &step,
		})
	}
	if ev.ErrorMessage != "" || ev.ErrorCode != "" {
		message := ev.ErrorMessage
		if message == "" {
			message = ev.ErrorCode
		}
		return payloads, errors.New(message)
	}
	if ev.Partial && delta != "" {
		if payload, ok := t.textPayload(ev, delta); ok {
			payloads = append(payloads, payload)
		}
	}
	return payloads, nil
}

// textPayload 把一条事件的正文变成增量载荷；正文已经推过时不重复下发。
func (t *turn) textPayload(ev *session.Event, delta string) (app.AgentTokenPayload, bool) {
	if ev.Partial {
		// 增量块先到，标记住这个事件 ID：它的完整响应稍后到达时不再重复下发。
		if ev.ID != "" {
			t.partialSeen[ev.ID] = true
		}
	} else {
		// 完整响应：本轮第一条 assistant 事件就是这一轮回答的锚点。
		// 它要在去重之前记下：这一条的正文可能因为已被增量覆盖而不下发，
		// 但它仍然是归并后消息的主键。
		if t.anchorID == "" && ev.ID != "" && ev.Author != "user" {
			t.anchorID = ev.ID
		}
		// adk-go 让 partial 块与完成它们的那次响应共享同一个事件 ID，
		// 所以同 ID 的全文是增量重复，跳过；不同 ID（下一轮模型调用）
		// 必须推，否则最终答案会被吞。
		if ev.ID != "" && (t.partialSeen[ev.ID] || t.pushedFull[ev.ID]) {
			return app.AgentTokenPayload{}, false
		}
		if ev.ID != "" {
			t.pushedFull[ev.ID] = true
		}
	}
	t.hasText = true
	return app.AgentTokenPayload{
		ConvID: t.convID,
		Kind:   app.PayloadKindDelta,
		Delta:  delta,
	}, true
}

// finish 收口本轮：把还在 running 的步骤标成中断。
func (t *turn) finish() app.AgentTokenPayload {
	return app.AgentTokenPayload{
		ConvID: t.convID,
		Kind:   app.PayloadKindStep,
		Step: &app.StepEvent{
			Kind:         app.StepFinish,
			FinishReason: "interrupted",
			At:           time.Now(),
		},
	}
}

// textParts 取一条内容里的正文，跳过思考内容。
func textParts(content *genai.Content) string {
	if content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range content.Parts {
		if part != nil && !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

// emitter 是本轮载荷的出口：所有载荷都从这里出去。
type emitter struct {
	ctx    context.Context
	convID string
	yield  func(app.AgentTokenPayload, error) bool
}

// emit 发一个普通载荷。消费者停止或上下文取消时返回 false。
func (e *emitter) emit(p app.AgentTokenPayload) bool {
	if e.ctx.Err() != nil {
		return false
	}
	return e.yield(p, nil)
}

// fail 发错误载荷并把错误一并交给消费者。usage 为 nil 时不带用量。
//
// 它不走 emit 的取消检查：错误即使在取消之后也要送达——消费者需要知道
// 这一轮失败了，而不是只看到「没有结束」。
func (e *emitter) fail(err error, usage *app.TokenUsage) bool {
	if err == nil {
		return true
	}
	return e.yield(app.AgentTokenPayload{
		ConvID: e.convID,
		Kind:   app.PayloadKindError,
		Error:  err.Error(),
		Done:   true,
		Usage:  usage,
	}, err)
}
