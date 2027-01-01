package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"

	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
)

// Runner 只依赖 Run，方便用假的流事件做 harness 单测；真实实现是 *agent.Runner。
type Runner interface {
	Run(ctx context.Context, in agent.RunInput) iter.Seq2[aguiev.Event, error]
}

type ConversationOptions struct {
	Prompts   []string
	Approvals []string
	Thinking  agent.ThinkingMode
	// MaxRunsPerPrompt 包含审批恢复，0 时默认 8。
	MaxRunsPerPrompt int
}

type ToolCallTrace struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Args         string `json:"args,omitempty"`
	Result       string `json:"result,omitempty"`
	HasResult    bool   `json:"has_result,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	TimedOut     bool   `json:"timed_out,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
}

type ApprovalTrace struct {
	ID         string `json:"id"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	Message    string `json:"message,omitempty"`
	Decision   string `json:"decision"` // approved / rejected / unexpected
}

// Trace 是一整个用例（可能包含多轮和前审批恢复）的运行记录。
type Trace struct {
	SessionID       string              `json:"session_id,omitempty"`
	Answers         []string            `json:"answers,omitempty"`
	Answer          string              `json:"answer,omitempty"`
	Tools           []ToolCallTrace     `json:"tools,omitempty"`
	Approvals       []ApprovalTrace     `json:"approvals,omitempty"`
	Usage           []aguiev.TokenUsage `json:"usage,omitempty"`
	TotalTokens     int64               `json:"total_tokens"`
	DurationMS      int64               `json:"duration_ms"`
	Status          string              `json:"status"`
	ErrorCode       string              `json:"error_code,omitempty"`
	ErrorMessage    string              `json:"error_message,omitempty"`
	EventCount      int                 `json:"event_count"`
	UnusedApprovals int                 `json:"unused_approvals,omitempty"`
	Events          []json.RawMessage   `json:"events,omitempty"`
}

// RunConversation 走完一条用例的所有用户输入。审批由 Approvals 自动回复：
// 每个中断消耗一个决定，省略的审批不会被悄悄当成同意。
func RunConversation(ctx context.Context, runner Runner, sessionID string, opts ConversationOptions) (Trace, error) {
	if runner == nil {
		return Trace{}, errors.New("eval: runner 不能为空")
	}
	if len(opts.Prompts) == 0 {
		return Trace{}, errors.New("eval: 没有 prompt")
	}
	for i, prompt := range opts.Prompts {
		if strings.TrimSpace(prompt) == "" {
			return Trace{}, fmt.Errorf("eval: prompts[%d] 不能为空", i)
		}
	}
	for i, decision := range opts.Approvals {
		if !isApprovalDecision(decision) {
			return Trace{}, fmt.Errorf("eval: approvals[%d] 不合法：%q", i, decision)
		}
	}
	maxRuns := opts.MaxRunsPerPrompt
	if maxRuns <= 0 {
		maxRuns = 8
	}

	trace := Trace{SessionID: sessionID, Status: "running"}
	started := time.Now()
	approvalIndex := 0
	decisions := append([]string(nil), opts.Approvals...)
	toolStarted := make(map[string]time.Time)

	abort := func(status, code, message string) (Trace, error) {
		trace.Status = status
		trace.ErrorCode = code
		trace.ErrorMessage = message
		trace.UnusedApprovals = len(decisions) - approvalIndex
		trace.DurationMS = time.Since(started).Milliseconds()
		trace.TotalTokens = totalTokens(trace.Usage)
		return trace, nil
	}

	for _, prompt := range opts.Prompts {
		var answer strings.Builder
		in := agent.TextInput(prompt)
		in.SessionID = trace.SessionID
		in.Thinking = opts.Thinking
		completed := false
		for runIndex := 0; runIndex < maxRuns; runIndex++ {
			var finished *aguiev.RunFinishedEvent
			var runFailed *aguiev.RunErrorEvent

			for ev, err := range runner.Run(ctx, in) {
				if err != nil {
					if ctx.Err() != nil {
						return abort(runErrorStatus(ctx), "", context.Cause(ctx).Error())
					}
					return abort("error", "", err.Error())
				}
				if ev == nil {
					continue
				}
				trace.EventCount++
				if raw, jsonErr := ev.ToJSON(); jsonErr == nil {
					trace.Events = append(trace.Events, json.RawMessage(raw))
				}
				switch e := ev.(type) {
				case *aguiev.RunStartedEvent:
					if trace.SessionID == "" {
						trace.SessionID = e.ThreadIDValue
					}
				case *aguiev.TextMessageContentEvent:
					answer.WriteString(e.Delta)
				case *aguiev.ToolCallStartEvent:
					touchTool(&trace, e.ToolCallID, e.ToolCallName)
					if _, seen := toolStarted[e.ToolCallID]; !seen {
						toolStarted[e.ToolCallID] = time.Now()
					}
				case *aguiev.ToolCallArgsEvent:
					t := touchTool(&trace, e.ToolCallID, "")
					t.Args += e.Delta
				case *aguiev.ToolCallResultEvent:
					t := touchTool(&trace, e.ToolCallID, "")
					t.Result = e.Content
					t.HasResult = true
					if start, ok := toolStarted[e.ToolCallID]; ok {
						t.DurationMS = time.Since(start).Milliseconds()
					}
					applyToolResultStatus(t)
				case *aguiev.RunFinishedEvent:
					finished = e
					trace.Usage = agentagui.MergeUsage(trace.Usage, e.Usage)
				case *aguiev.RunErrorEvent:
					runFailed = e
					trace.Usage = agentagui.MergeUsage(trace.Usage, e.Usage)
				}
			}

			if runFailed != nil {
				code := ""
				if runFailed.Code != nil {
					code = *runFailed.Code
				}
				return abort("error", code, runFailed.Message)
			}
			if finished == nil {
				return abort("incomplete", "", "流结束但没有 RUN_FINISHED")
			}
			interrupts := []aguitypes.Interrupt(nil)
			if finished.Outcome != nil {
				interrupts = finished.Outcome.Interrupts
			}
			if len(interrupts) == 0 || finished.Outcome == nil || finished.Outcome.Type != aguiev.RunFinishedOutcomeTypeInterrupt {
				completed = true
				break
			}

			entries := make([]aguitypes.ResumeEntry, 0, len(interrupts))
			for _, intr := range interrupts {
				if approvalIndex >= len(decisions) {
					trace.Approvals = append(trace.Approvals, ApprovalTrace{
						ID: intr.ID, ToolCallID: intr.ToolCallID, ToolName: interruptToolName(intr),
						Message: intr.Message, Decision: "unexpected",
					})
					return abort("unexpected_approval", "", "模型触发了未配置的审批："+intr.Message)
				}
				decision := decisions[approvalIndex]
				approvalIndex++
				approved := decisionApproved(decision)
				trace.Approvals = append(trace.Approvals, ApprovalTrace{
					ID: intr.ID, ToolCallID: intr.ToolCallID, ToolName: interruptToolName(intr),
					Message: intr.Message, Decision: approvalDecision(decision),
				})
				entries = append(entries, aguitypes.ResumeEntry{
					InterruptID: intr.ID,
					Status:      aguitypes.ResumeStatusResolved,
					Payload:     map[string]any{"confirmed": approved},
				})
			}
			in = agent.RunInput{SessionID: trace.SessionID, Thinking: opts.Thinking, Resume: entries}
		}
		if !completed {
			return abort("max_runs", "", fmt.Sprintf("超过每次 prompt 的最大运行次数 %d", maxRuns))
		}
		trace.Answers = append(trace.Answers, answer.String())
		trace.Answer = answer.String()
	}
	trace.Status = "completed"
	trace.UnusedApprovals = len(decisions) - approvalIndex
	trace.DurationMS = time.Since(started).Milliseconds()
	trace.TotalTokens = totalTokens(trace.Usage)
	return trace, nil
}

func runErrorStatus(ctx context.Context) string {
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return "timeout"
	}
	return "cancelled"
}

func approvalDecision(decision string) string {
	if decisionApproved(decision) {
		return "approved"
	}
	return "rejected"
}

func decisionApproved(decision string) bool {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "approve", "approved":
		return true
	}
	return false
}

func interruptToolName(intr aguitypes.Interrupt) string {
	if intr.Metadata == nil {
		return ""
	}
	if name, ok := intr.Metadata["toolName"].(string); ok {
		return name
	}
	return ""
}

func touchTool(trace *Trace, id, name string) *ToolCallTrace {
	if id == "" {
		id = "(unknown)"
	}
	for i := range trace.Tools {
		if trace.Tools[i].ID == id {
			if name != "" {
				trace.Tools[i].Name = name
			}
			return &trace.Tools[i]
		}
	}
	trace.Tools = append(trace.Tools, ToolCallTrace{ID: id, Name: name})
	return &trace.Tools[len(trace.Tools)-1]
}

// applyToolResultStatus 把 functiontool 的 {"error": ...} 结果标成失败，
// 并从成功的 run_command 结果里抽出 exit_code / timed_out 供报告使用。
func applyToolResultStatus(t *ToolCallTrace) {
	var decoded map[string]any
	if err := json.Unmarshal([]byte(t.Result), &decoded); err != nil {
		return
	}
	if errValue, exists := decoded["error"]; exists && errValue != nil {
		t.Failed = true
		t.ErrorCode, t.ErrorMessage = errorFields(errValue)
		return
	}
	payload := decoded
	for _, wrapper := range []string{"result", "output"} {
		if nested, ok := decoded[wrapper].(map[string]any); ok {
			if errValue, exists := nested["error"]; exists && errValue != nil {
				t.Failed = true
				t.ErrorCode, t.ErrorMessage = errorFields(errValue)
				return
			}
			payload = nested
		}
	}
	if code, ok := payload["exit_code"].(float64); ok {
		v := int(code)
		t.ExitCode = &v
	}
	if timedOut, ok := payload["timed_out"].(bool); ok {
		t.TimedOut = timedOut
	}
}

func errorFields(value any) (code, message string) {
	object, ok := value.(map[string]any)
	if !ok {
		return "", fmt.Sprint(value)
	}
	if v, ok := object["code"].(string); ok {
		code = v
	}
	if v, ok := object["message"].(string); ok {
		message = v
	}
	if hint, ok := object["hint"].(string); ok && hint != "" {
		if message != "" {
			message += "；"
		}
		message += hint
	}
	return code, message
}

func totalTokens(usage []aguiev.TokenUsage) int64 {
	var total int64
	for _, item := range usage {
		if item.TotalTokens != nil {
			total += *item.TotalTokens
			continue
		}
		if item.InputTokens != nil {
			total += *item.InputTokens
		}
		if item.OutputTokens != nil {
			total += *item.OutputTokens
		}
	}
	return total
}
