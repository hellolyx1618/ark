package agent

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
)

const persistRunErrorTimeout = 2 * time.Second

// persistRunFailure 把 streamADK 的错误补写成一条 ADK 会话事件，这样重启后
// history.go 仍能从 agent_events 看到这一轮失败。事件与当前 invocation 同组，
// 没有 Content：ADK 组装后续模型请求时会跳过它，不影响下一轮。
//
// 写库不能沿用调用方的 ctx：墙钟到期时 ctx 已经结束。这里从 WithoutCancel
// 派生一个短超时的独立写入 context。
func (r *Runner) persistRunFailure(ctx context.Context, sessionID, invocationID string, err error, details agui.RunErrorDetails) {
	if err == nil {
		return
	}
	// 与 RUN_ERROR 用同一份用户可读文案，历史恢复后不会变回原始英文错误。
	r.persistRunEvent(ctx, sessionID, invocationID, RunErrorMessageFor(err, details), RunErrorCode(err), details)
}

// persistRunStopped 补写用户停止的会话事件。它只写 ErrorCode 标记，
// 不写 ErrorMessage，避免 history 把它恢复成 TurnFailed。
func (r *Runner) persistRunStopped(ctx context.Context, sessionID, invocationID string) {
	r.persistRunEvent(ctx, sessionID, invocationID, "", RunStopCodeUserStopped, agui.RunErrorDetails{})
}

func (r *Runner) persistRunEvent(ctx context.Context, sessionID, invocationID, message, code string, details agui.RunErrorDetails) {
	if r.sessions == nil || sessionID == "" || invocationID == "" || (message == "" && code == "") {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistRunErrorTimeout)
	defer cancel()

	resp, getErr := r.sessions.Get(writeCtx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if getErr != nil {
		slog.Warn("ark/agent: 读取会话以保存终态错误失败", "session", sessionID, "err", getErr)
		return
	}
	if resp == nil || resp.Session == nil {
		return
	}

	event := session.NewEvent(writeCtx, invocationID)
	if id, idErr := utils.NewUUIDv7(); idErr == nil {
		event.ID = id
	}
	event.Author = "ark_agent"
	event.ErrorMessage = message
	event.ErrorCode = code
	if details.Limit > 0 || details.Used > 0 {
		event.CustomMetadata = map[string]any{
			agui.RunErrorLimitCustomMetadataKey: details.Limit,
			agui.RunErrorUsedCustomMetadataKey:  details.Used,
		}
	}
	event.TurnComplete = true
	if appendErr := r.sessions.AppendEvent(writeCtx, resp.Session, event); appendErr != nil {
		slog.Warn("ark/agent: 保存终态错误失败", "session", sessionID, "err", appendErr)
	}
}
