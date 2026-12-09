package agent

import (
	"context"

	"github.com/egoist/mygo"

	"ark/internal/app"
)

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
type Runner struct {
	window *mygo.Window // 回复经此窗口流式推送；为空时用 Broadcast
}

// NewRunner 创建对话运行器。
func NewRunner(win *mygo.Window) *Runner { return &Runner{window: win} }

// Send 处理一条用户消息，并把回复以增量形式推送给界面。
//
// TODO(M3):
//   - 用 adk-go 的 agent + runner 组装单 Agent，工具由 Tools 的四个方法包装；
//   - 模型实例来自 llm.Registry.Build；
//   - 把 ADK Runner 吐出的事件转换为 app.AgentTokenPayload：
//     文本增量 → Delta，本轮结束 → Done，出错 → Error；
//   - 对话历史落库（conversations / messages）。
//
// 这是自研的事件流桥接层：ADK 事件 → 进程内事件 → 原生界面渲染（流式打字机效果）。
// 接口保持窄，以便 adk-go 出现破坏性变更时只改这一处。
func (r *Runner) Send(ctx context.Context, convID int64, text string) (int64, error) {
	return 0, ErrNotImplemented
}

// emit 推送一个对话事件。
func (r *Runner) emit(payload app.AgentTokenPayload) error {
	if r.window != nil {
		return app.AgentToken.Emit(r.window, payload)
	}
	return app.AgentToken.Broadcast(payload)
}
