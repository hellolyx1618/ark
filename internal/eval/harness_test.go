package eval

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"

	"github.com/hellolyx1618/ark/internal/agent"
)

type fakeStep struct {
	events []aguiev.Event
	err    error
}

type fakeEvalRunner struct {
	steps  []fakeStep
	inputs []agent.RunInput
}

func (f *fakeEvalRunner) Run(ctx context.Context, in agent.RunInput) iter.Seq2[aguiev.Event, error] {
	f.inputs = append(f.inputs, in)
	index := len(f.inputs) - 1
	return func(yield func(aguiev.Event, error) bool) {
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		if index >= len(f.steps) {
			yield(nil, errors.New("unexpected Run call"))
			return
		}
		step := f.steps[index]
		for _, ev := range step.events {
			if !yield(ev, nil) {
				return
			}
		}
		if step.err != nil {
			yield(nil, step.err)
		}
	}
}

func evalInterrupt(id string) aguitypes.Interrupt {
	return aguitypes.Interrupt{
		ID:         id,
		Reason:     "tool_call",
		Message:    "需要用户批准",
		ToolCallID: "call-1",
		Metadata:   aguitypes.Metadata{"toolName": "run_command"},
	}
}

func TestRunConversationCollectsToolsUsageAndAnswer(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{{events: []aguiev.Event{
		aguiev.NewRunStartedEvent("s1", "r1"),
		aguiev.NewToolCallStartEvent("call-1", "read_file"),
		aguiev.NewToolCallArgsEvent("call-1", `{"path":`),
		aguiev.NewToolCallArgsEvent("call-1", `"/tmp/a.md"}`),
		aguiev.NewToolCallResultEvent("m2", "call-1", `{"path":"/tmp/a.md","content":"hi"}`),
		aguiev.NewTextMessageContentEvent("m1", "找到了"),
		aguiev.NewRunFinishedEventWithOptions("s1", "r1", aguiev.WithSuccessOutcome(),
			aguiev.WithUsage([]aguiev.TokenUsage{{TotalTokens: aguiev.TokenCount(12)}})),
	}}}}

	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{Prompts: []string{"读文件"}})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "completed" || trace.Answer != "找到了" || trace.TotalTokens != 12 {
		t.Fatalf("trace 不正确：%+v", trace)
	}
	if len(trace.Tools) != 1 || trace.Tools[0].Name != "read_file" ||
		trace.Tools[0].Args != `{"path":"/tmp/a.md"}` || !trace.Tools[0].HasResult {
		t.Fatalf("工具调用没有正确配对：%+v", trace.Tools)
	}
	if len(trace.Events) == 0 || trace.EventCount == 0 {
		t.Fatal("应保留原始事件")
	}
}

func TestRunConversationHandlesApprovalResume(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{
		{events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r1"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r1",
				aguiev.WithInterruptOutcome([]aguitypes.Interrupt{evalInterrupt("intr-1")})),
		}},
		{events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r2"),
			aguiev.NewTextMessageContentEvent("m1", "已完成"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r2", aguiev.WithSuccessOutcome()),
		}},
	}}
	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{
		Prompts:   []string{"跑命令"},
		Approvals: []string{"approve"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "completed" || len(trace.Approvals) != 1 || trace.Approvals[0].Decision != "approved" {
		t.Fatalf("审批恢复不正确：%+v", trace)
	}
	if len(runner.inputs) != 2 || len(runner.inputs[1].Resume) != 1 || runner.inputs[1].PromptText() != "" {
		t.Fatalf("恢复输入不正确：%+v", runner.inputs)
	}
	if !resumeConfirmed(t, runner.inputs[1]) {
		t.Fatal("批准应回传 confirmed=true")
	}
}

func TestRunConversationRejectsApproval(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{
		{events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r1"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r1",
				aguiev.WithInterruptOutcome([]aguitypes.Interrupt{evalInterrupt("intr-1")})),
		}},
		{events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r2"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r2", aguiev.WithSuccessOutcome()),
		}},
	}}
	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{
		Prompts:   []string{"跑命令"},
		Approvals: []string{"reject"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "completed" || trace.Approvals[0].Decision != "rejected" {
		t.Fatalf("拒绝审批应被记录：%+v", trace)
	}
	if resumeConfirmed(t, runner.inputs[1]) {
		t.Fatal("拒绝应回传 confirmed=false")
	}
}

func TestRunConversationUnexpectedApprovalStops(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{{
		events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r1"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r1",
				aguiev.WithInterruptOutcome([]aguitypes.Interrupt{evalInterrupt("intr-1")})),
		},
	}}}
	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{Prompts: []string{"跑命令"}})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "unexpected_approval" || len(trace.Approvals) != 1 || trace.Approvals[0].Decision != "unexpected" {
		t.Fatalf("未配置的审批不应静默放行：%+v", trace)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("未配置审批时不应自动 resume：%d 次调用", len(runner.inputs))
	}
}

func TestRunConversationRecordsUnusedApprovalsAndRunError(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{{
		events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r1"),
			aguiev.NewRunFinishedEventWithOptions("s1", "r1", aguiev.WithSuccessOutcome()),
		},
	}}}
	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{
		Prompts:   []string{"你好"},
		Approvals: []string{"approve"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "completed" || trace.UnusedApprovals != 1 {
		t.Fatalf("未消费的审批计划应被记录：%+v", trace)
	}

	errorCode := "rate_limit"
	errorRunner := &fakeEvalRunner{steps: []fakeStep{{
		events: []aguiev.Event{
			aguiev.NewRunStartedEvent("s1", "r1"),
			&aguiev.RunErrorEvent{BaseEvent: aguiev.NewBaseEvent(aguiev.EventTypeRunError), Code: &errorCode, Message: "请求太快"},
		},
	}}}
	trace, err = RunConversation(context.Background(), errorRunner, "s1", ConversationOptions{Prompts: []string{"你好"}})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "error" || trace.ErrorCode != "rate_limit" || trace.ErrorMessage != "请求太快" {
		t.Fatalf("RUN_ERROR 应进入 trace：%+v", trace)
	}
}

func TestApplyToolResultStatus(t *testing.T) {
	tool := &ToolCallTrace{Result: `{"error":{"code":"invalid_argument","message":"参数不合法","hint":"修正参数"}}`}
	applyToolResultStatus(tool)
	if !tool.Failed || tool.ErrorCode != "invalid_argument" || !strings.Contains(tool.ErrorMessage, "修正参数") {
		t.Fatalf("结构化错误没有解析：%+v", tool)
	}

	ok := &ToolCallTrace{Result: `{"result":{"cwd":"/w","exit_code":3,"timed_out":true}}`}
	applyToolResultStatus(ok)
	if ok.Failed || ok.ExitCode == nil || *ok.ExitCode != 3 || !ok.TimedOut {
		t.Fatalf("run_command 成功载荷的退出码/超时没有解析：%+v", ok)
	}
}

func TestRunConversationStreamError(t *testing.T) {
	runner := &fakeEvalRunner{steps: []fakeStep{{err: errors.New("boom")}}}
	trace, err := RunConversation(context.Background(), runner, "s1", ConversationOptions{Prompts: []string{"你好"}})
	if err != nil {
		t.Fatal(err)
	}
	if trace.Status != "error" || trace.ErrorMessage != "boom" {
		t.Fatalf("流错误应进入 trace：%+v", trace)
	}
}

func resumeConfirmed(t *testing.T, in agent.RunInput) bool {
	t.Helper()
	if len(in.Resume) != 1 {
		t.Fatalf("应有一个 resume entry：%+v", in.Resume)
	}
	payload, ok := in.Resume[0].Payload.(map[string]any)
	if !ok {
		t.Fatalf("resume payload 类型不对：%T", in.Resume[0].Payload)
	}
	confirmed, _ := payload["confirmed"].(bool)
	return confirmed
}
