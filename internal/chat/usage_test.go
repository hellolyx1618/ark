package chat

import (
	"context"
	"iter"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
	usagepkg "github.com/hellolyx1618/ark/internal/usage"
)

type stopUsageRunner struct {
	started chan struct{}
}

func (r *stopUsageRunner) Run(ctx context.Context, _ agent.RunInput) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		if !yield(runStartedWithInvocation("session-1", "run-1", "inv-1"), nil) {
			return
		}
		close(r.started)
		<-ctx.Done()
		yield(aguiev.NewRunFinishedEventWithOptions("session-1", "run-1",
			aguiev.WithInterruptOutcome([]types.Interrupt{{ID: "run-1", Reason: "user_stop"}}),
			aguiev.WithUsage([]aguiev.TokenUsage{{
				TotalTokens: aguiev.TokenCount(15),
			}})), nil)
	}
}

func TestStopDeliversUsageFromCancelledRun(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	runner := &stopUsageRunner{started: make(chan struct{})}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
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
		t.Fatalf("停止前已产生的用量仍应显示入口：%v", tt.Texts())
	}
	if _, ok := tt.Find("回答操作栏"); !ok {
		t.Fatalf("停止轮次仍应显示回答操作栏：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestApplyTurnEventKeepsUsageAfterStop(t *testing.T) {
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewRunStartedEvent("s1", "r1"))

	// Stop() 会先把 Turn 置为 TurnCancelled，之后到达的终态只更新用量。
	turn.Status.Set(TurnCancelled)
	usage := []aguiev.TokenUsage{{
		InputTokens: aguiev.TokenCount(12), OutputTokens: aguiev.TokenCount(3), TotalTokens: aguiev.TokenCount(15),
	}}
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("s1", "r1",
		aguiev.WithInterruptOutcome([]types.Interrupt{{ID: "r1", Reason: "user_stop"}}),
		aguiev.WithUsage(usage)))

	if got := usageTotal(turn.Usage.Peek()); got != 15 {
		t.Fatalf("停止后仍应保留已消耗的用量，实际 %d，期望 15：%v", got, turn.Usage.Peek())
	}
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("停止后的轮次状态不应被终态事件改写：%v", turn.Status.Peek())
	}
}

func TestUsageBreakdownAggregatesCalls(t *testing.T) {
	got := usageBreakdownOf([]aguiev.TokenUsage{
		{
			InputTokens: aguiev.TokenCount(100), CachedInputTokens: aguiev.TokenCount(80),
			OutputTokens: aguiev.TokenCount(20), ReasoningTokens: aguiev.TokenCount(4),
			TotalTokens: aguiev.TokenCount(120),
		},
		{
			InputTokens: aguiev.TokenCount(50), CachedInputTokens: aguiev.TokenCount(20),
			CacheWriteInputTokens: aguiev.TokenCount(10),
			OutputTokens:          aguiev.TokenCount(10), TotalTokens: aguiev.TokenCount(60),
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
	if got := usageBreakdownOf([]aguiev.TokenUsage{{TotalTokens: aguiev.TokenCount(7)}}); got.HasInput || got.HasCachedInput || got.HasCacheWriteInput {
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
	bd := &usagepkg.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500}
	m := contextUsageMetricsOf(190_000, 1_000_000, bd, false)
	if !m.HasRatio || m.Ratio != 0.19 || contextUsagePercent(m) != "19%" {
		t.Fatalf("最近一次请求占窗口比例不对：%+v %q", m, contextUsagePercent(m))
	}
	if got := contextUsagePercent(contextUsageMetricsOf(190_000, 1_000_000, bd, true)); got != "~19%" {
		t.Fatalf("含估算尾部时百分比应带 ~ 前缀，实际 %q", got)
	}
	if got := contextUsageApproxText(bd.System, bd != nil); got != "~1.7K" {
		t.Fatalf("估算文本 = %q，期望 ~1.7K", got)
	}
	if got := contextUsageApproxText(0, false); got != "—" {
		t.Fatalf("没有分项时应显示 —，实际 %q", got)
	}
	for _, tc := range []struct{ used, window int64 }{{0, 1_000_000}, {190_000, 0}, {0, 0}} {
		if got := contextUsageMetricsOf(tc.used, tc.window, nil, false); got.HasRatio || contextUsagePercent(got) != "" {
			t.Fatalf("used=%d window=%d 时不应显示占比：%+v", tc.used, tc.window, got)
		}
	}
}

func TestSyncContextUsageUsesLastRequest(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	first := NewTurn("t1", "第一问")
	first.ContextUsed = 1000
	second := NewTurn("t2", "第二问")
	second.ContextUsed = 190_000
	second.ContextEstimated = true
	s.Turns.Set([]*Turn{first, second})
	bd := &usagepkg.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500}
	s.ContextBreakdown = bd

	m.syncContextUsage(s)
	if got := m.ContextUsed.Peek(); got != 190_000 {
		t.Fatalf("ContextUsed = %d，期望最近一次请求的 190000", got)
	}
	if !m.ContextEstimated.Peek() {
		t.Fatal("ContextEstimated 应为最近一轮的估算标记")
	}
	if m.ContextBreakdown.Peek() != bd {
		t.Fatalf("ContextBreakdown 应为最近一次请求的分项")
	}
}

func TestApplyGUIEventUpdatesContextBreakdown(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	turn := NewTurn("t1", "你好")
	s.Turns.Set([]*Turn{turn})
	fin := aguiev.NewRunFinishedEventWithOptions("s1", "r1", aguiev.WithSuccessOutcome(),
		aguiev.WithUsage([]aguiev.TokenUsage{{InputTokens: aguiev.TokenCount(190_000), TotalTokens: aguiev.TokenCount(190_500)}}))
	fin.BaseEvent.Metadata = types.Metadata{
		agentagui.ContextUsedMetadataKey:      int64(190_000),
		agentagui.ContextBreakdownMetadataKey: usagepkg.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500},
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
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	first := &session.Event{
		ID: "ev-1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Now(),
		LLMResponse: model.LLMResponse{
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1000, CandidatesTokenCount: 10, TotalTokenCount: 1010},
		},
	}
	firstUsage := &session.Event{
		ID: "ev-tu-1", InvocationID: "inv-1", Author: usagepkg.TurnContextAuthor, Timestamp: time.Now().Add(500 * time.Millisecond),
		LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(1010, false,
			&usagepkg.ContextUsageBreakdown{System: 100, Tools: 200, Messages: 700})},
	}
	second := &session.Event{
		ID: "ev-2", InvocationID: "inv-2", Author: "ark_agent", Timestamp: time.Now().Add(time.Second),
		LLMResponse: model.LLMResponse{
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 190_000, CandidatesTokenCount: 500, TotalTokenCount: 190_500},
		},
	}
	secondUsage := &session.Event{
		ID: "ev-tu-2", InvocationID: "inv-2", Author: usagepkg.TurnContextAuthor, Timestamp: time.Now().Add(1500 * time.Millisecond),
		LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(190_000, false,
			&usagepkg.ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500})},
	}
	m.applyHistory(s, []*session.Event{first, firstUsage, second, secondUsage})
	if bd := s.ContextBreakdown; bd == nil || bd.System != 1700 || bd.Tools != 11800 || bd.Messages != 176500 {
		t.Fatalf("历史回放应取最近一次 turn_usage 分项：%+v", bd)
	}
	turns := s.Turns.Peek()
	if len(turns) != 2 || turns[0].ContextUsed != 1010 || turns[1].ContextUsed != 190_000 || turns[1].ContextEstimated {
		t.Fatalf("历史轮次应保留持久化的上下文占用：%+v", turns)
	}
	if got := m.ContextUsed.Peek(); got != 190_000 {
		t.Fatalf("ContextUsed = %d，期望 190000", got)
	}
}

func TestApplyGUIEventCompactionSetsTurnFlag(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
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

func TestApplyHistoryReadsPersistedTurnContext(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	now := time.Now()
	history := []*session.Event{
		{ID: "ev-u1", InvocationID: "inv-1", Author: "user", Timestamp: now,
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("你好", genai.RoleUser)}},
		{ID: "ev-a1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: now.Add(time.Second),
			LLMResponse: model.LLMResponse{
				Content: genai.NewContentFromText("回答", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
					PromptTokenCount: 1000, CandidatesTokenCount: 2, TotalTokenCount: 1002,
				},
			}},
		{ID: "ev-tu-1", InvocationID: "inv-1", Author: usagepkg.TurnContextAuthor, Timestamp: now.Add(1500 * time.Millisecond),
			LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(1002, true,
				&usagepkg.ContextUsageBreakdown{System: 100, Tools: 200, Messages: 702})}},
		{ID: "ev-u2", InvocationID: "inv-2", Author: "user", Timestamp: now.Add(2 * time.Second),
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("第二个问题", genai.RoleUser)}},
		{ID: "ev-c", InvocationID: "inv-compact", Author: "user", Timestamp: now.Add(3 * time.Second),
			Actions: session.EventActions{Compaction: &session.EventCompaction{
				CompactedContent: genai.NewContentFromText("摘要", genai.RoleModel),
			}},
			LLMResponse: model.LLMResponse{
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
					PromptTokenCount: 5000, CandidatesTokenCount: 2, TotalTokenCount: 5002,
				},
			}},
		{ID: "ev-tu-2", InvocationID: "inv-2", Author: usagepkg.TurnContextAuthor, Timestamp: now.Add(3500 * time.Millisecond),
			LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(42, true,
				&usagepkg.ContextUsageBreakdown{System: 10, Tools: 12, Messages: 20})}},
	}
	m.applyHistory(s, history)
	turns := s.Turns.Peek()
	if len(turns) != 2 {
		t.Fatalf("压缩事件与 turn_usage 事件不应自成一轮，实际轮次数 %d", len(turns))
	}
	// 历史回放直接读持久化的 turn_usage 结果，不再从事件重算估算。
	if turns[0].ContextUsed != 1002 || !turns[0].ContextEstimated {
		t.Fatalf("第一轮上下文应取持久化结果，实际 used=%d estimated=%v", turns[0].ContextUsed, turns[0].ContextEstimated)
	}
	if turns[1].ContextUsed != 42 || !turns[1].ContextEstimated {
		t.Fatalf("第二轮上下文应取持久化结果，实际 used=%d estimated=%v", turns[1].ContextUsed, turns[1].ContextEstimated)
	}
	if !turns[1].Compaction.Get() {
		t.Fatal("历史回放应恢复压缩提示")
	}
	if got := m.ContextUsed.Peek(); got != 42 {
		t.Fatalf("ContextUsed = %d，期望持久化的 42", got)
	}
	if !m.ContextEstimated.Peek() {
		t.Fatal("ContextEstimated 应保持持久化的估算标记")
	}
	if bd := s.ContextBreakdown; bd == nil || bd.System != 10 || bd.Tools != 12 || bd.Messages != 20 {
		t.Fatalf("会话分项应取最近一轮 turn_usage：%+v", bd)
	}
	// 压缩摘要调用属旁路用量，不应出现在第二轮页脚。
	for _, u := range turns[1].Usage.Peek() {
		if u.TotalTokens != nil && *u.TotalTokens >= 5000 {
			t.Fatalf("压缩摘要调用不应并入轮次页脚：%+v", u)
		}
	}
}

func TestApplyHistorySkipsSideUsageEvents(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	now := time.Now()
	history := []*session.Event{
		{ID: "ev-side", Author: usagepkg.SideUsageAuthor, Timestamp: now,
			LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.SideUsageMetadata("title", "deepseek-chat",
				usagepkg.TurnUsage{InputTokens: 80, OutputTokens: 10, TotalTokens: 90})}},
		{ID: "ev-u", InvocationID: "inv-1", Author: "user", Timestamp: now.Add(time.Second),
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("问题", genai.RoleUser)}},
		{ID: "ev-a", InvocationID: "inv-1", Author: "ark_agent", Timestamp: now.Add(2 * time.Second),
			LLMResponse: model.LLMResponse{
				Content: genai.NewContentFromText("回答", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
					PromptTokenCount: 100, CandidatesTokenCount: 10, TotalTokenCount: 110,
				},
			}},
		{ID: "ev-tu", InvocationID: "inv-1", Author: usagepkg.TurnContextAuthor, Timestamp: now.Add(2500 * time.Millisecond),
			LLMResponse: model.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(102, true, nil)}},
	}
	m.applyHistory(s, history)
	turns := s.Turns.Peek()
	if len(turns) != 1 {
		t.Fatalf("旁路用量事件不应自成一轮，实际 %d 轮", len(turns))
	}
	var total int64
	for _, u := range turns[0].Usage.Peek() {
		if u.TotalTokens != nil {
			total += int64(*u.TotalTokens)
		}
	}
	if total != 110 {
		t.Fatalf("页脚用量 = %d，期望仅主对话 110", total)
	}
	if turns[0].ContextUsed != 102 || !turns[0].ContextEstimated {
		t.Fatalf("上下文应取持久化结果，实际 used=%d estimated=%v", turns[0].ContextUsed, turns[0].ContextEstimated)
	}
}

func TestApplyHistoryRestoresCompaction(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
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

func TestHistoryStoppedTurnKeepsCompletedCallUsage(t *testing.T) {
	started := time.Date(2027, 1, 2, 1, 59, 0, 0, time.Local)
	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	history := []*session.Event{
		{ID: "u1", InvocationID: "inv-1", Author: "user", Timestamp: started,
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("写今天的日记", genai.RoleUser)}},
		{ID: "a1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: started.Add(time.Second),
			LLMResponse: model.LLMResponse{
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
					PromptTokenCount: 1000, CandidatesTokenCount: 50, TotalTokenCount: 1050,
				},
			}},
		{ID: "stop-1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: started.Add(2 * time.Second),
			LLMResponse: model.LLMResponse{ErrorCode: agent.RunStopCodeUserStopped, TurnComplete: true}},
	}
	m.applyHistory(s, history)

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	turns := s.Turns.Peek()
	if len(turns) != 1 || turns[0].Status.Peek() != TurnCancelled {
		t.Fatalf("历史应恢复为已停止轮次：%+v", turns)
	}
	if !tt.HasExactText("用量 1.1K tok") {
		t.Fatalf("停止前已完成调用的用量应保留：%v", tt.Texts())
	}
	if !tt.HasExactText("用户已停止") {
		t.Fatalf("停止轮次正文处应显示「用户已停止」：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}
