package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/store"
)

// budgetHangingModel 发出一个可选的部分正文后阻塞，直到 context 结束。
type budgetHangingModel struct {
	partial bool
	calls   atomic.Int64
}

func (*budgetHangingModel) Name() string { return "fake-budget-hanging" }

func (*budgetHangingModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *budgetHangingModel) GenerateContent(ctx context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		m.calls.Add(1)
		if m.partial {
			if !yield(&adkmodel.LLMResponse{
				Content: genai.NewContentFromText("先想一下", genai.RoleModel),
				Partial: true,
			}, nil) {
				return
			}
		}
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}

// budgetToolLoopModel 每次都请求同一个工具，直到 ADK 的模型调用预算把它拦住。
type budgetToolLoopModel struct {
	calls atomic.Int64
	usage *genai.GenerateContentResponseUsageMetadata
}

func (*budgetToolLoopModel) Name() string { return "fake-budget-tool-loop" }

func (*budgetToolLoopModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *budgetToolLoopModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		n := m.calls.Add(1)
		yield(&adkmodel.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   fmt.Sprintf("budget_call_%d", n),
					Name: "read_file",
					Args: map[string]any{"path": "/nonexistent/ark-budget-test.txt"},
				},
			}}},
			UsageMetadata: m.usage,
			TurnComplete:  true,
		}, nil)
	}
}

func runErrorEventOf(evs []aguiev.Event) *aguiev.RunErrorEvent {
	for _, ev := range evs {
		if e, ok := ev.(*aguiev.RunErrorEvent); ok {
			return e
		}
	}
	return nil
}

func storedSessionEvents(t *testing.T, r *Runner, sessionID string) []*session.Event {
	t.Helper()
	resp, err := r.sessions.Get(context.Background(), &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []*session.Event
	for ev := range resp.Session.Events().All() {
		out = append(out, ev)
	}
	return out
}

func storedErrorEvents(t *testing.T, r *Runner, sessionID string) []*session.Event {
	t.Helper()
	var out []*session.Event
	for _, ev := range storedSessionEvents(t, r, sessionID) {
		if ev.ErrorMessage != "" || ev.ErrorCode != "" {
			out = append(out, ev)
		}
	}
	return out
}

func TestWallClockTimeoutProducesRunErrorCode(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetHangingModel{partial: true})
	mutateTestPolicy(r, func(p *RunPolicy) { p.WallClock = 30 * time.Millisecond })
	convID, err := r.createSession(ctx, "超时")
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	evs := runStream(t, r, ctx, convID, "慢慢想")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("墙钟没有及时生效：耗时 %s", elapsed)
	}
	runErr := runErrorEventOf(evs)
	if runErr == nil {
		t.Fatal("墙钟超时应产生 RUN_ERROR")
	}
	if runErr.Code == nil || *runErr.Code != RunErrorCodeWallClockExceeded {
		t.Fatalf("RUN_ERROR code = %v，期望 %q", runErr.Code, RunErrorCodeWallClockExceeded)
	}
	if runErr.Message != errWallClockExceeded.Error() {
		t.Fatalf("RUN_ERROR message = %q，期望 %q", runErr.Message, errWallClockExceeded.Error())
	}
	if got := streamText(evs); got != "先想一下" {
		t.Fatalf("超时前的正文应保留，实际 %q", got)
	}
	stored := storedErrorEvents(t, r, convID)
	if len(stored) != 1 || stored[0].ErrorCode != RunErrorCodeWallClockExceeded {
		t.Fatalf("墙钟错误应补写进一条会话事件：%+v", stored)
	}
	if stored[0].InvocationID == "" {
		t.Fatal("补写的会话错误事件必须带当前 InvocationID")
	}
	inSameInvocation := false
	for _, ev := range storedSessionEvents(t, r, convID) {
		if ev.Author == "user" && ev.InvocationID == stored[0].InvocationID {
			inSameInvocation = true
		}
	}
	if !inSameInvocation {
		t.Fatal("补写的错误事件必须与当前轮的 user 事件属于同一 InvocationID 组")
	}
	if stored[0].Content != nil || stored[0].ErrorMessage == "" {
		t.Fatalf("补写事件应只有错误字段、没有正文：%+v", stored[0])
	}
}

func TestWallClockTimeoutBeforeRunStartedReturnsCodedError(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetHangingModel{})
	mutateTestPolicy(r, func(p *RunPolicy) { p.WallClock = 20 * time.Millisecond })
	convID, err := r.createSession(ctx, "超时")
	if err != nil {
		t.Fatal(err)
	}

	_, runErr := runRunner(t, r, ctx, convID, "还没开始就超时")
	if runErr == nil {
		t.Fatal("RUN_STARTED 之前的墙钟超时应作为 Run 错误返回")
	}
	if got := RunErrorCode(runErr); got != RunErrorCodeWallClockExceeded {
		t.Fatalf("错误码 = %q，期望 %q", got, RunErrorCodeWallClockExceeded)
	}
	if !errors.Is(runErr, errWallClockExceeded) {
		t.Fatalf("错误应能 errors.Is(errWallClockExceeded)：%v", runErr)
	}
}

func TestCallerDeadlineExceededMapsToWallClockError(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetHangingModel{partial: true})
	convID, err := r.createSession(context.Background(), "外部超时")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	evs := runStream(t, r, ctx, convID, "由调用方的 deadline 结束")
	runErr := runErrorEventOf(evs)
	if runErr == nil {
		t.Fatal("调用方 deadline 到期应产生 RUN_ERROR")
	}
	if runErr.Code == nil || *runErr.Code != RunErrorCodeWallClockExceeded {
		t.Fatalf("RUN_ERROR code = %v，期望 %q", runErr.Code, RunErrorCodeWallClockExceeded)
	}
	if runErr.Message != "本轮执行超过时限，已停止。" {
		t.Fatalf("RUN_ERROR message = %q", runErr.Message)
	}
}

func TestMaxLLMCallsStopsEndlessToolLoop(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	mdl := &budgetToolLoopModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	mutateTestPolicy(r, func(p *RunPolicy) { p.MaxLLMCalls = 3 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolCalls = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxSameToolCall = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolErrorStreak = 0 })
	convID, err := r.createSession(ctx, "循环")
	if err != nil {
		t.Fatal(err)
	}

	evs := runStream(t, r, ctx, convID, "一直查")
	runErr := runErrorEventOf(evs)
	if runErr == nil {
		t.Fatal("模型调用预算耗尽应产生 RUN_ERROR")
	}
	if runErr.Code == nil || *runErr.Code != RunErrorCodeModelCallBudget {
		t.Fatalf("RUN_ERROR code = %v，期望 %q", runErr.Code, RunErrorCodeModelCallBudget)
	}
	if runErr.Message != "本轮模型调用次数已达上限（3 次），已停止。" {
		t.Fatalf("RUN_ERROR message = %q", runErr.Message)
	}
	if got := mdl.calls.Load(); got != 3 {
		t.Fatalf("模型调用次数 = %d，期望 3（预算用完后不再发起模型调用）", got)
	}
	stored := storedErrorEvents(t, r, convID)
	if len(stored) != 1 || stored[0].ErrorCode != RunErrorCodeModelCallBudget {
		t.Fatalf("模型预算错误应补写进一条会话事件：%+v", stored)
	}
	if stored[0].ErrorMessage != runErr.Message {
		t.Fatalf("落库的错误文案应与 RUN_ERROR 一致：%q，期望 %q", stored[0].ErrorMessage, runErr.Message)
	}
	if got := fmt.Sprint(stored[0].CustomMetadata[agui.RunErrorLimitCustomMetadataKey]); got != "3" {
		t.Fatalf("落库的上限 = %v，期望 3", got)
	}
	if got := fmt.Sprint(stored[0].CustomMetadata[agui.RunErrorUsedCustomMetadataKey]); got != "3" {
		t.Fatalf("落库的已用量 = %v，期望 3", got)
	}
	if runErr.BaseEvent == nil || runErr.BaseEvent.Metadata[agui.RunErrorLimitMetadataKey] != 3 ||
		runErr.BaseEvent.Metadata[agui.RunErrorUsedMetadataKey] != 3 {
		t.Fatalf("RUN_ERROR 元数据应携带上限与已用量：%+v", runErr.BaseEvent)
	}
}

func TestMaxTotalTokensStopsRun(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	mdl := &budgetToolLoopModel{
		usage: &genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 60},
	}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	mutateTestPolicy(r, func(p *RunPolicy) {
		p.MaxTotalTokens = 100
		p.ToolBudget.MaxToolCalls = 0
		p.ToolBudget.MaxSameToolCall = 0
		p.ToolBudget.MaxToolErrorStreak = 0
	})
	convID, err := r.createSession(ctx, "token预算")
	if err != nil {
		t.Fatal(err)
	}

	evs := runStream(t, r, ctx, convID, "一直查")
	runErr := runErrorEventOf(evs)
	if runErr == nil {
		t.Fatal("token 预算耗尽应产生 RUN_ERROR")
	}
	if runErr.Code == nil || *runErr.Code != RunErrorCodeTokenBudget {
		t.Fatalf("RUN_ERROR code = %v，期望 %q", runErr.Code, RunErrorCodeTokenBudget)
	}
	if runErr.Message != "本轮 token 预算已用尽，已停止。" {
		t.Fatalf("RUN_ERROR message = %q", runErr.Message)
	}
	if got := mdl.calls.Load(); got != 2 {
		t.Fatalf("模型调用次数 = %d，期望 2（两次累计 120 token 已超上限）", got)
	}
	stored := storedErrorEvents(t, r, convID)
	if len(stored) != 1 || stored[0].ErrorCode != RunErrorCodeTokenBudget {
		t.Fatalf("token 预算错误应补写进一条会话事件：%+v", stored)
	}
}

// 标题模型调用属于首轮预算：标题已花掉 90/90，主模型的第一次调用就应被拦截。
func TestTitleSideUsageCountsTowardTokenBudget(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	mdl := &titleAndMainModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	mutateTestPolicy(r, func(p *RunPolicy) { p.MaxTotalTokens = 90 })

	evs, err := runRunner(t, r, ctx, "", "帮我规划一下去北京玩三天的行程，包括交通住宿和美食推荐")
	if err != nil {
		// 第一次模型调用前就被拦住时，失败发生在 RUN_STARTED 之前，直接以 error 返回。
		if !strings.Contains(err.Error(), "本轮 token 预算已用尽") || !strings.Contains(err.Error(), "已用 90 / 上限 90") {
			t.Fatalf("预算错误信息异常：%v", err)
		}
	} else {
		runErr := runErrorEventOf(evs)
		if runErr == nil || runErr.Code == nil || *runErr.Code != RunErrorCodeTokenBudget {
			t.Fatalf("标题调用已耗尽预算，应产生 token_budget 的 RUN_ERROR：%+v", runErr)
		}
	}
	if got := mdl.titleCalls.Load(); got != 1 {
		t.Fatalf("标题模型应调用 1 次，实际 %d", got)
	}
	if got := mdl.mainCalls.Load(); got != 0 {
		t.Fatalf("主模型在预算耗尽后不应被调用，实际 %d", got)
	}
}

// approvalBudgetModel 每次模型调用都产生一次需要审批的 write_file 调用并上报 60 token。
// 恢复轮若不带入暂停前的用量，第二次模型调用后累计 60 < 100，不会触发预算错误；
// 带入后累计 120 >= 100，下一次工具调用会被拦截。
type approvalBudgetModel struct {
	path  string
	calls atomic.Int64
}

func (*approvalBudgetModel) Name() string { return "fake-approval-budget" }

func (*approvalBudgetModel) Capabilities() adkmodel.Capabilities { return adkmodel.Capabilities{} }

func (m *approvalBudgetModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		n := m.calls.Add(1)
		yield(&adkmodel.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   fmt.Sprintf("call_budget_%d", n),
					Name: "write_file",
					Args: map[string]any{"path": m.path, "content": "budget"},
				},
			}}},
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 60},
			TurnComplete:  true,
		}, nil)
	}
}

func TestMaxTotalTokensCoversApprovalResume(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	root := t.TempDir()
	t.Setenv("HOME", root)
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	target := filepath.Join(root, "outside", "approved.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	mdl := &approvalBudgetModel{path: target}
	r := NewRunner(newTestService(t, st, nil).runnerDeps(nil, nil))
	r.model = mdl
	mutateTestPolicy(r, func(p *RunPolicy) { p.MaxTotalTokens = 100 })
	convID, err := r.createSession(ctx, "审批预算")
	if err != nil {
		t.Fatal(err)
	}

	// 暂停前的一次模型调用已花 60 token，且等待审批。
	evs := runStream(t, r, ctx, convID, "帮我写一篇日记")
	if msg := streamError(evs); msg != "" {
		t.Fatalf("等待审批时不应报错：%s", msg)
	}
	interrupts := interruptOutcomeOf(t, evs)
	if len(interrupts) != 1 {
		t.Fatalf("应有一个待审批 interrupt，实际 %+v", interrupts)
	}

	// 恢复轮执行审批后的工具，再调用一次模型（60 token）。
	// 若带入暂停前的 60 token 则累计 120 超上限，下一次工具调用被拦截。
	resumed, err := runResume(t, r, ctx, convID, []aguitypes.ResumeEntry{{
		InterruptID: interrupts[0].ID,
		Status:      aguitypes.ResumeStatusResolved,
		Payload:     map[string]any{"confirmed": true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	runErr := runErrorEventOf(resumed)
	if runErr == nil {
		t.Fatal("恢复轮累计超过 token 上限应产生 RUN_ERROR")
	}
	if runErr.Code == nil || *runErr.Code != RunErrorCodeTokenBudget {
		t.Fatalf("RUN_ERROR code = %v，期望 %q", runErr.Code, RunErrorCodeTokenBudget)
	}
	if got := mdl.calls.Load(); got != 2 {
		t.Fatalf("模型调用次数 = %d，期望 2（暂停前 1 次 + 恢复后 1 次）", got)
	}
	stored := storedErrorEvents(t, r, convID)
	if len(stored) != 1 || stored[0].ErrorCode != RunErrorCodeTokenBudget {
		t.Fatalf("token 预算错误应补写进一条会话事件：%+v", stored)
	}
}

func TestUserStopIsNotClassifiedAsWallClockTimeout(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetHangingModel{partial: true})
	mutateTestPolicy(r, func(p *RunPolicy) { p.WallClock = 5 * time.Second })
	convID, err := r.createSession(context.Background(), "停止")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got []aguiev.Event
	stopped := false
	in := TextInput("停一下")
	in.SessionID = convID
	for ev, runErr := range r.Run(ctx, in) {
		if runErr != nil {
			t.Fatalf("用户停止不应作为 Run 错误返回：%v", runErr)
		}
		if ev != nil {
			got = append(got, ev)
		}
		if !stopped {
			if _, ok := ev.(*aguiev.TextMessageContentEvent); ok {
				stopped = true
				cancel()
			}
		}
	}
	if !stopped {
		t.Fatal("没有收到停止前的正文事件")
	}
	if runErr := runErrorEventOf(got); runErr != nil {
		t.Fatalf("用户停止不应产生 RUN_ERROR：%+v", runErr)
	}
	interrupts := interruptOutcomeOf(t, got)
	if len(interrupts) != 1 || interrupts[0].Reason != "user_stop" {
		t.Fatalf("停止原因 = %+v，期望 user_stop", interrupts)
	}
	stored := storedErrorEvents(t, r, convID)
	if len(stored) != 1 || stored[0].ErrorCode != RunStopCodeUserStopped {
		t.Fatalf("用户停止应补写一条停止标记事件：%+v", stored)
	}
	if stored[0].ErrorMessage != "" {
		t.Fatalf("停止标记不应带 ErrorMessage（否则会被恢复成失败）：%q", stored[0].ErrorMessage)
	}
}

func TestFollowUpTurnAfterPersistedBudgetError(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &budgetHangingModel{partial: true})
	mutateTestPolicy(r, func(p *RunPolicy) { p.WallClock = 30 * time.Millisecond })
	convID, err := r.createSession(ctx, "继续聊")
	if err != nil {
		t.Fatal(err)
	}
	if runErr := runErrorEventOf(runStream(t, r, ctx, convID, "先超时")); runErr == nil {
		t.Fatal("第一轮应当因墙钟超时失败")
	}

	// 补写的错误事件没有正文，ADK 组装下一轮请求时应跳过它。
	mutateTestPolicy(r, func(p *RunPolicy) { p.WallClock = 5 * time.Second })
	r.model = &streamingModel{chunks: []string{"好"}}
	evs := runStream(t, r, ctx, convID, "继续聊")
	if runErr := runErrorEventOf(evs); runErr != nil {
		t.Fatalf("错误事件不应污染下一轮请求：%+v", runErr)
	}
}

func TestParseRunPolicy(t *testing.T) {
	defaults := defaultRunPolicy()
	data := []byte(`{
		"wall_clock": "2m30s",
		"max_llm_calls": 12,
		"max_total_tokens": 8000,
		"tool_max_calls": 20,
		"tool_max_same_call": 2,
		"tool_max_error_streak": 4,
		"tool_max_output_bytes": 65536
	}`)
	got, err := parseRunPolicy(data, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if got.WallClock != 2*time.Minute+30*time.Second || got.MaxLLMCalls != 12 || got.MaxTotalTokens != 8000 ||
		got.ToolBudget.MaxToolCalls != 20 || got.ToolBudget.MaxSameToolCall != 2 ||
		got.ToolBudget.MaxToolErrorStreak != 4 || got.ToolBudget.MaxOutputBytes != 65536 {
		t.Fatalf("解析结果不正确：%+v", got)
	}
}

func TestDefaultRunPolicyEnablesMaxTotalTokens(t *testing.T) {
	if got := DefaultRunPolicy().MaxTotalTokens; got != DefaultMaxTotalTokens || got <= 0 {
		t.Fatalf("默认策略应启用 MaxTotalTokens，实际 %d", got)
	}
}

func TestParseRunPolicyZeroDisablesLimit(t *testing.T) {
	defaults := defaultRunPolicy()
	got, err := parseRunPolicy([]byte(`{"max_llm_calls":0,"max_total_tokens":0,"tool_max_calls":0,"tool_max_output_bytes":0}`), defaults)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxLLMCalls != 0 || got.MaxTotalTokens != 0 || got.ToolBudget.MaxToolCalls != 0 || got.ToolBudget.MaxOutputBytes != 0 {
		t.Fatalf("显式配置的 0 应覆盖默认值：%+v", got)
	}
	if got.ToolBudget.MaxSameToolCall != defaults.ToolBudget.MaxSameToolCall {
		t.Fatal("未配置的字段应保持默认值")
	}
}

func TestParseRunPolicyToolOutputBytes(t *testing.T) {
	defaults := defaultRunPolicy()
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{`131072`, 131072},
		{`0`, 0},
	} {
		got, err := parseRunPolicy([]byte(`{"tool_max_output_bytes":`+tc.raw+`}`), defaults)
		if err != nil {
			t.Errorf("tool_max_output_bytes=%s 解析失败：%v", tc.raw, err)
			continue
		}
		if got.ToolBudget.MaxOutputBytes != tc.want {
			t.Errorf("tool_max_output_bytes=%s 得到 %d，期望 %d", tc.raw, got.ToolBudget.MaxOutputBytes, tc.want)
		}
	}
	got, err := parseRunPolicy([]byte(`{}`), defaults)
	if err != nil || got.ToolBudget.MaxOutputBytes != defaults.ToolBudget.MaxOutputBytes {
		t.Fatalf("省略字段应沿用默认值：%+v / %v", got, err)
	}
}

func TestParseRunPolicyRejectsInvalidValues(t *testing.T) {
	for _, data := range []string{
		`{"wall_clock":"bad"}`,
		`{"wall_clock":"-1s"}`,
		`{"tool_max_calls":-1}`,
		`{"max_total_tokens":-1}`,
		`{"tool_max_output_bytes":-1}`,
		`{"tool_max_output_bytes":"128kb"}`,
		`{"tool_max_output_bytes":1.5}`,
		`{"tool_max_output_bytes":""}`,
		`{"unknown_field":1}`,
		`{"max_llm_calls":1}{"max_llm_calls":2}`,
	} {
		if _, err := parseRunPolicy([]byte(data), defaultRunPolicy()); err == nil {
			t.Errorf("非法配置应返回错误：%s", data)
		}
	}
}

func TestLoadRunPolicyFallsBackToDefaults(t *testing.T) {
	defaults := defaultRunPolicy()
	path := filepath.Join(t.TempDir(), "policy.json")
	if got := NewPolicyService(path, defaults).Snapshot(); !reflect.DeepEqual(got, defaults) {
		t.Fatalf("文件不存在时应使用默认值：%+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("文件不存在时应创建默认策略文件：%v", err)
	}
	if got, err := parseRunPolicy(data, defaults); err != nil || !reflect.DeepEqual(got, defaults) {
		t.Fatalf("默认策略文件内容不正确：%+v / %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"max_llm_calls":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := NewPolicyService(path, defaults).Snapshot(); got.MaxLLMCalls != 5 {
		t.Fatalf("文件中的值没有生效：%+v", got)
	}
}

func TestToolGuardStopsRepeatedSameCall(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mdl := &budgetToolLoopModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolCalls = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolErrorStreak = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxSameToolCall = 2 })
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
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolCalls = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxSameToolCall = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolErrorStreak = 2 })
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
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolCalls = 2 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxSameToolCall = 0 })
	mutateTestPolicy(r, func(p *RunPolicy) { p.ToolBudget.MaxToolErrorStreak = 0 })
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
