package chat

import (
	"context"
	"iter"

	agui "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"

	"ark/internal/agent"
)

// Runner 负责产生一轮对话的 AG-UI 事件。
//
// 它是 chat 调用 agent 运行时的唯一入口；agent.Runner 按方法签名结构性地实现它，
// 编译期断言放在 chat 侧（依赖方向是 chat → agent）。
type Runner interface {
	Run(ctx context.Context, in agent.RunInput) iter.Seq2[agui.Event, error]
}

// TokenUsage 是一轮对话的用量摘要。
type TokenUsage struct {
	InputTokens  int
	OutputTokens int
	Model        string
}

var _ Runner = (*agent.Runner)(nil)
