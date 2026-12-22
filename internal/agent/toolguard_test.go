package agent

import (
	"context"
	"fmt"
	"iter"
	"sync/atomic"
	"testing"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/store"
)

func TestToolGuardStopsRepeatedSameCall(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mdl := &budgetToolLoopModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	r.policy.ToolBudget.MaxToolCalls = 0
	r.policy.ToolBudget.MaxToolErrorStreak = 0
	r.policy.ToolBudget.MaxSameToolCall = 2
	convID, err := r.createSession(context.Background(), "重复")
	if err != nil {
		t.Fatal(err)
	}

	runErr := runErrorEventOf(runStream(t, r, context.Background(), convID, "重复调用"))
	if runErr == nil || runErr.Code == nil || *runErr.Code != RunErrorCodeToolLoop {
		t.Fatalf("重复调用应触发 tool_loop RUN_ERROR：%+v", runErr)
	}
	if got := mdl.calls.Load(); got != 3 {
		t.Fatalf("模型调用次数 = %d，期望 3（第三次重复被 BeforeTool 拦住）", got)
	}
}

func TestToolGuardStopsConsecutiveErrors(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetToolLoopModel{})
	r.policy.ToolBudget.MaxToolCalls = 0
	r.policy.ToolBudget.MaxSameToolCall = 0
	r.policy.ToolBudget.MaxToolErrorStreak = 2
	convID, err := r.createSession(context.Background(), "失败")
	if err != nil {
		t.Fatal(err)
	}

	runErr := runErrorEventOf(runStream(t, r, context.Background(), convID, "连续失败"))
	if runErr == nil || runErr.Code == nil || *runErr.Code != RunErrorCodeToolErrorStreak {
		t.Fatalf("连续工具失败应触发 tool_error_streak RUN_ERROR：%+v", runErr)
	}
}

// varyingToolCallModel 每次都换一个 read_file 参数，避免被重复调用规则先拦住。
type varyingToolCallModel struct {
	calls atomic.Int64
}

func (*varyingToolCallModel) Name() string { return "fake-tool-guard-varying" }

func (*varyingToolCallModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *varyingToolCallModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		n := m.calls.Add(1)
		yield(&adkmodel.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   fmt.Sprintf("varying_call_%d", n),
					Name: "read_file",
					Args: map[string]any{"path": fmt.Sprintf("/nonexistent/toolguard-%d.txt", n)},
				},
			}}},
			TurnComplete: true,
		}, nil)
	}
}

func TestToolGuardStopsTotalToolCalls(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mdl := &varyingToolCallModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	r.policy.ToolBudget.MaxToolCalls = 2
	r.policy.ToolBudget.MaxSameToolCall = 0
	r.policy.ToolBudget.MaxToolErrorStreak = 0
	convID, err := r.createSession(context.Background(), "工具预算")
	if err != nil {
		t.Fatal(err)
	}

	runErr := runErrorEventOf(runStream(t, r, context.Background(), convID, "调用工具"))
	if runErr == nil || runErr.Code == nil || *runErr.Code != RunErrorCodeToolCallBudget {
		t.Fatalf("工具调用总数超限应触发 tool_call_budget RUN_ERROR：%+v", runErr)
	}
	if got := mdl.calls.Load(); got != 3 {
		t.Fatalf("模型调用次数 = %d，期望 3（第三次工具调用被 BeforeTool 拦住）", got)
	}
}
