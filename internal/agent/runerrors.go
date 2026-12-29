package agent

import (
	"context"
	"errors"

	adkagent "google.golang.org/adk/v2/agent"

	"github.com/hellolyx1618/ark/internal/agent/guard"
)

// RUN_ERROR 里携带的稳定错误码。界面和日志用它区分预算失败，不解析错误文案。
const (
	RunErrorCodeWallClockExceeded = "wall_clock_exceeded"
	RunErrorCodeModelCallBudget   = "model_call_budget"
	RunErrorCodeTokenBudget       = "token_budget"
	RunErrorCodeToolCallBudget    = "tool_call_budget"
	RunErrorCodeToolLoop          = "tool_loop"
	RunErrorCodeToolErrorStreak   = "tool_error_streak"

	// RunStopCodeUserStopped 是补写用户停止事件时 ErrorCode 字段里的标记。
	// 它不走 RUN_ERROR；history 看到它恢复 TurnCancelled。
	RunStopCodeUserStopped = "user_stopped"
)

// errWallClockExceeded 同时是 WithTimeoutCause 的 cause 和墙钟错误的返回值。
// 用户取消用标准 context.Canceled，由 streamAGUI 转成 user_stop 中断终态。
var errWallClockExceeded = errors.New("本轮执行超时，已停止。")

// RunError 是走到 RUN_ERROR 的运行错误。Code 是给界面与日志的稳定标识，
// Message 是用户可读的说明，Unwrap 让调用方仍能用 errors.Is 判断具体原因。
type RunError struct {
	Code    string
	Message string
	cause   error
}

func (e *RunError) Error() string { return e.Message }
func (e *RunError) Unwrap() error { return e.cause }

// RunErrorCode 返回 err 携带的稳定错误码；不是 RunError 时返回空串。
func RunErrorCode(err error) string {
	var runErr *RunError
	if errors.As(err, &runErr) {
		return runErr.Code
	}
	switch {
	case errors.Is(err, errWallClockExceeded):
		return RunErrorCodeWallClockExceeded
	case errors.Is(err, context.DeadlineExceeded):
		return RunErrorCodeWallClockExceeded
	case errors.Is(err, adkagent.ErrLLMCallsLimitExceeded):
		return RunErrorCodeModelCallBudget
	case errors.Is(err, guard.ErrTokenBudgetExceeded):
		return RunErrorCodeTokenBudget
	case errors.Is(err, guard.ErrToolCallBudgetExceeded):
		return RunErrorCodeToolCallBudget
	case errors.Is(err, guard.ErrToolLoopDetected):
		return RunErrorCodeToolLoop
	case errors.Is(err, guard.ErrToolErrorStreakExceeded):
		return RunErrorCodeToolErrorStreak
	}
	return ""
}

// RunErrorMessage 返回给用户看的错误文案。原始错误来自 ADK，文案在输出边界
// 转成中文；不认识的错误保留原文，避免吞掉诊断信息。
func RunErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errWallClockExceeded) {
		return errWallClockExceeded.Error()
	}
	if errors.Is(err, guard.ErrToolCallBudgetExceeded) {
		return guard.ErrToolCallBudgetExceeded.Error()
	}
	if errors.Is(err, guard.ErrToolLoopDetected) {
		return guard.ErrToolLoopDetected.Error()
	}
	if errors.Is(err, guard.ErrToolErrorStreakExceeded) {
		return guard.ErrToolErrorStreakExceeded.Error()
	}
	if errors.Is(err, guard.ErrTokenBudgetExceeded) {
		return guard.ErrTokenBudgetExceeded.Error()
	}
	if errors.Is(err, adkagent.ErrLLMCallsLimitExceeded) {
		return "本轮模型调用次数已达上限，已停止。"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "本轮执行超过时限，已停止。"
	}
	return err.Error()
}
