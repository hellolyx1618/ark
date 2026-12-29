package chat

import (
	"context"
	"iter"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

type stopUsageRunner struct {
	started chan struct{}
}

func (r *stopUsageRunner) Run(ctx context.Context, _ agent.RunInput) iter.Seq2[events.Event, error] {
	return func(yield func(events.Event, error) bool) {
		if !yield(runStartedWithInvocation("session-1", "run-1", "inv-1"), nil) {
			return
		}
		close(r.started)
		<-ctx.Done()
		yield(events.NewRunFinishedEventWithOptions("session-1", "run-1",
			events.WithInterruptOutcome([]types.Interrupt{{ID: "run-1", Reason: "user_stop"}}),
			events.WithUsage([]events.TokenUsage{{
				TotalTokens: events.TokenCount(15),
			}})), nil)
	}
}

func TestStopDeliversUsageFromCancelledRun(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	runner := &stopUsageRunner{started: make(chan struct{})}
	m := NewModel(nil, nil, runner, nil, testPaths(t))
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("你好")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("runner 没有启动")
	}
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		return s != nil && len(s.Turns.Peek()) == 1 && s.Turns.Peek()[0].Status.Peek() == TurnRunning
	})

	m.Stop()
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		return s != nil && len(s.Turns.Peek()) == 1 && usageTotal(s.Turns.Peek()[0].Usage.Peek()) == 15
	})
	turn := m.Current().Turns.Peek()[0]
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("轮次状态 = %v，期望 TurnCancelled", turn.Status.Peek())
	}
	if !tt.HasExactText("用量 15 tok") {
		t.Fatalf("停止后的轮次也应显示用量入口：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestApplyTurnEventKeepsUsageAfterStop(t *testing.T) {
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewRunStartedEvent("s1", "r1"))

	// Stop() 会先把 Turn 置为 TurnCancelled，之后到达的终态只更新用量。
	turn.Status.Set(TurnCancelled)
	usage := []events.TokenUsage{{
		InputTokens: events.TokenCount(12), OutputTokens: events.TokenCount(3), TotalTokens: events.TokenCount(15),
	}}
	applyTurnEvent(turn, rt, events.NewRunFinishedEventWithOptions("s1", "r1",
		events.WithInterruptOutcome([]types.Interrupt{{ID: "r1", Reason: "user_stop"}}),
		events.WithUsage(usage)))

	if got := usageTotal(turn.Usage.Peek()); got != 15 {
		t.Fatalf("停止后仍应保留已消耗的用量，实际 %d，期望 15：%v", got, turn.Usage.Peek())
	}
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("停止后的轮次状态不应被终态事件改写：%v", turn.Status.Peek())
	}
}

func TestUsageBreakdownAggregatesCalls(t *testing.T) {
	got := usageBreakdownOf([]events.TokenUsage{
		{
			InputTokens: events.TokenCount(100), CachedInputTokens: events.TokenCount(80),
			OutputTokens: events.TokenCount(20), ReasoningTokens: events.TokenCount(4),
			TotalTokens: events.TokenCount(120),
		},
		{
			InputTokens: events.TokenCount(50), CachedInputTokens: events.TokenCount(20),
			CacheWriteInputTokens: events.TokenCount(10),
			OutputTokens:          events.TokenCount(10), TotalTokens: events.TokenCount(60),
		},
	})
	if got.Total != 180 || got.Input != 150 || got.CachedInput != 100 || got.CacheWriteInput != 10 ||
		got.Output != 30 || got.Reasoning != 4 {
		t.Fatalf("用量分项汇总不正确：%+v", got)
	}
	if got.uncachedInput() != 40 {
		t.Fatalf("未缓存输入 = %d，期望 40", got.uncachedInput())
	}
	if rate, ok := got.cacheHitRate(); !ok || rate < 66.66 || rate > 66.67 {
		t.Fatalf("缓存命中率 = %v（%v），期望约 66.67%%", rate, ok)
	}
	if got := usageBreakdownOf([]events.TokenUsage{{TotalTokens: events.TokenCount(7)}}); got.HasInput || got.HasCachedInput || got.HasCacheWriteInput {
		t.Fatalf("nil 字段不应被当成已上报：%+v", got)
	}
	if rate, ok := (usageBreakdown{}).cacheHitRate(); ok || rate != 0 {
		t.Fatalf("没有输入时不应计算缓存命中率：%v %v", rate, ok)
	}
}

func TestFormatTokenCountExact(t *testing.T) {
	for n, want := range map[int64]string{
		0:         "0",
		999:       "999",
		1_000:     "1,000",
		2_116:     "2,116",
		2_328_310: "2,328,310",
		1_000_000: "1,000,000",
	} {
		if got := formatTokenCountExact(n); got != want {
			t.Errorf("formatTokenCountExact(%d) = %q，期望 %q", n, got, want)
		}
	}
}

func TestContextUsageMetrics(t *testing.T) {
	bd := &agentagui.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500}
	m := contextUsageMetricsOf(190_000, 1_000_000, bd)
	if !m.HasRatio || m.Ratio != 0.19 || contextUsagePercent(m) != "19%" {
		t.Fatalf("最近一次请求占窗口比例不对：%+v %q", m, contextUsagePercent(m))
	}
	if got := contextUsageApproxText(bd.System, bd != nil); got != "~1.7K" {
		t.Fatalf("估算文本 = %q，期望 ~1.7K", got)
	}
	if got := contextUsageApproxText(0, false); got != "—" {
		t.Fatalf("没有分项时应显示 —，实际 %q", got)
	}
	for _, tc := range []struct{ used, window int64 }{{0, 1_000_000}, {190_000, 0}, {0, 0}} {
		if got := contextUsageMetricsOf(tc.used, tc.window, nil); got.HasRatio || contextUsagePercent(got) != "" {
			t.Fatalf("used=%d window=%d 时不应显示占比：%+v", tc.used, tc.window, got)
		}
	}
}

func TestSyncContextUsageUsesLastRequest(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	first := NewTurn("t1", "第一问")
	first.LastPromptTokens = 1000
	second := NewTurn("t2", "第二问")
	second.LastPromptTokens = 190_000
	s.Turns.Set([]*Turn{first, second})
	bd := &agentagui.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500}
	s.ContextBreakdown = bd

	m.syncContextUsage(s)
	if got := m.ContextUsed.Peek(); got != 190_000 {
		t.Fatalf("ContextUsed = %d，期望最近一次请求的 190000", got)
	}
	if m.ContextBreakdown.Peek() != bd {
		t.Fatalf("ContextBreakdown 应为最近一次请求的分项")
	}
}

func TestApplyGUIEventUpdatesContextBreakdown(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "你好")
	s.Turns.Set([]*Turn{turn})
	fin := events.NewRunFinishedEventWithOptions("s1", "r1", events.WithSuccessOutcome(),
		events.WithUsage([]events.TokenUsage{{InputTokens: events.TokenCount(190_000), TotalTokens: events.TokenCount(190_500)}}))
	fin.BaseEvent.Metadata = types.Metadata{
		agentagui.LastPromptTokensMetadataKey: int64(190_000),
		agentagui.ContextBreakdownMetadataKey: agentagui.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500},
	}
	m.applyGUIEvent(s, turn, fin)
	if bd := s.ContextBreakdown; bd == nil || bd.System != 1700 || bd.Tools != 11800 || bd.Messages != 176500 {
		t.Fatalf("终态事件应写入最近一次分项：%+v", bd)
	}
	if got := m.ContextUsed.Peek(); got != 190_000 {
		t.Fatalf("ContextUsed = %d，期望 190000", got)
	}
}

func TestApplyHistoryRestoresLastContextBreakdown(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	first := &session.Event{
		ID: "ev-1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Now(),
		LLMResponse: model.LLMResponse{
			UsageMetadata:  &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1000, CandidatesTokenCount: 10, TotalTokenCount: 1010},
			CustomMetadata: map[string]any{agentagui.ContextBreakdownCustomMetadataKey: map[string]any{"system": 100, "tools": 200, "messages": 700}},
		},
	}
	second := &session.Event{
		ID: "ev-2", InvocationID: "inv-2", Author: "ark_agent", Timestamp: time.Now().Add(time.Second),
		LLMResponse: model.LLMResponse{
			UsageMetadata:  &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 190_000, CandidatesTokenCount: 500, TotalTokenCount: 190_500},
			CustomMetadata: map[string]any{agentagui.ContextBreakdownCustomMetadataKey: map[string]any{"system": 1700, "tools": 11800, "messages": 176500}},
		},
	}
	m.applyHistory(s, []*session.Event{first, second})
	if bd := s.ContextBreakdown; bd == nil || bd.System != 1700 || bd.Tools != 11800 || bd.Messages != 176500 {
		t.Fatalf("历史回放应取最近一次分项：%+v", bd)
	}
	turns := s.Turns.Peek()
	if len(turns) != 2 || turns[1].LastPromptTokens != 190_000 {
		t.Fatalf("历史轮次应保留最近一次模型请求输入：%+v", turns)
	}
	if got := m.ContextUsed.Peek(); got != 190_000 {
		t.Fatalf("ContextUsed = %d，期望 190000", got)
	}
}

func TestApplyGUIEventCompactionSetsTurnFlag(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "你好")
	s.Turns.Set([]*Turn{turn})
	if turn.Compaction.Get() {
		t.Fatal("初始轮次不应标记压缩")
	}

	m.applyGUIEvent(s, turn, agentagui.NewCompactionEvent(agentagui.CompactionInfo{
		StartTimestamp: "2026-12-29T07:57:26.845Z",
		EndTimestamp:   "2026-12-29T09:31:26.041Z",
	}))
	if !turn.Compaction.Get() {
		t.Fatal("收到压缩提示事件后应标记本轮发生过压缩")
	}
}

func TestApplyHistoryRestoresCompaction(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	now := time.Now()
	history := []*session.Event{
		{ID: "ev-1", InvocationID: "inv-1", Author: "user", Timestamp: now,
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("问题", genai.RoleUser)}},
		{ID: "ev-2", InvocationID: "inv-1", Author: "ark_agent", Timestamp: now.Add(time.Second),
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("回答", genai.RoleModel)}},
		{ID: "ev-3", InvocationID: "inv-compaction", Author: "ark_agent", Timestamp: now.Add(2 * time.Second),
			Actions: session.EventActions{Compaction: &session.EventCompaction{
				CompactedContent: genai.NewContentFromText("摘要", genai.RoleModel),
			}}},
	}
	m.applyHistory(s, history)
	turns := s.Turns.Peek()
	if len(turns) != 1 {
		t.Fatalf("压缩事件不应自成一轮，实际轮次数 %d", len(turns))
	}
	if !turns[0].Compaction.Get() {
		t.Fatal("历史回放应恢复压缩提示")
	}
}
