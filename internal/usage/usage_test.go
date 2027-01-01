package usage

import (
	"encoding/json"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

func TestTurnUsageFromMetadataClampsAndDerivesTotal(t *testing.T) {
	u := FromGenaiMetadata(&genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        100,
		CachedContentTokenCount: 120,
		CandidatesTokenCount:    20,
		ThoughtsTokenCount:      5,
		ToolUsePromptTokenCount: 3,
		TotalTokenCount:         0,
	}, map[string]any{CacheCreationTokensMetadataKey: float64(30)})
	if u.Total() != 128 {
		t.Fatalf("总量 = %d，期望 100+20+5+3=128", u.Total())
	}
	c := u.Clamped()
	if c.InputTokens != 100 || c.CachedInputTokens != 100 || c.CacheCreationInputTokens != 0 {
		t.Fatalf("缓存桶应依次压在输入桶内：%+v", c)
	}
	if got := c.UncachedInputTokens(); got != 0 {
		t.Fatalf("未缓存输入 = %d，期望 0", got)
	}

	u = FromGenaiMetadata(&genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        100,
		CachedContentTokenCount: 40,
		CandidatesTokenCount:    10,
		TotalTokenCount:         110,
	}, map[string]any{CacheCreationTokensMetadataKey: int64(25)})
	if u.UncachedInputTokens() != 35 {
		t.Fatalf("未缓存输入 = %d，期望 35", u.UncachedInputTokens())
	}
	if u.Total() != 110 {
		t.Fatalf("服务商上报总量应优先：%d", u.Total())
	}

	negative := TurnUsage{InputTokens: -5, OutputTokens: -1, TotalTokens: -9, CachedInputTokens: -2}
	if c := negative.Clamped(); c.InputTokens != 0 || c.OutputTokens != 0 || c.TotalTokens != 0 || c.CachedInputTokens != 0 {
		t.Fatalf("负数应被归零：%+v", c)
	}
	if !(TurnUsage{}).Empty() {
		t.Fatal("零值应为 Empty")
	}
}

func TestTurnUsageFromEventReadsCustomMetadata(t *testing.T) {
	ev := &session.Event{
		ID: "ev-1",
		LLMResponse: model.LLMResponse{
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 50, CandidatesTokenCount: 5, TotalTokenCount: 55,
			},
			CustomMetadata: map[string]any{
				ModelVersionMetadataKey:        "served-snapshot",
				RequestedModelMetadataKey:      "requested",
				CacheCreationTokensMetadataKey: 7,
			},
		},
	}
	u := FromEvent(ev)
	if u.EventID != "ev-1" || u.ModelVersion != "served-snapshot" || u.RequestedModel != "requested" {
		t.Fatalf("事件身份字段不对：%+v", u)
	}
	if u.CacheCreationInputTokens != 7 || u.Total() != 55 {
		t.Fatalf("侧袋或总量不对：%+v", u)
	}
	ev.ModelVersion = "echoed"
	if got := EventModelVersion(ev); got != "echoed" {
		t.Fatalf("LLMResponse.ModelVersion 应优先：%q", got)
	}
}

func TestTurnTapOverwritesCumulativeChunksAndCommitsOnce(t *testing.T) {
	var tap TurnTap
	chunk1 := &session.Event{
		ID: "ev-1",
		LLMResponse: model.LLMResponse{
			ModelVersion:  "m1",
			Partial:       true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 2, TotalTokenCount: 12},
		},
	}
	chunk2 := &session.Event{
		ID: "ev-1",
		LLMResponse: model.LLMResponse{
			ModelVersion:  "m1",
			Partial:       true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 4, TotalTokenCount: 14},
		},
	}
	final := &session.Event{
		ID: "ev-1",
		LLMResponse: model.LLMResponse{
			ModelVersion:  "m1",
			TurnComplete:  true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 6, TotalTokenCount: 16},
		},
	}
	tap.Observe(chunk1)
	tap.Observe(chunk2)
	if peek := tap.Peek(); peek.Total() != 14 {
		t.Fatalf("Peek 应返回最近分片累计值 14，实际 %d", peek.Total())
	}
	if u, ok := tap.Commit(chunk2); ok || !u.Empty() {
		t.Fatalf("非 TurnComplete 不应提交：%+v %v", u, ok)
	}
	tap.Observe(final)
	u, ok := tap.Commit(final)
	if !ok {
		t.Fatal("TurnComplete 应提交")
	}
	if u.Total() != 16 || u.EventID != "ev-1" || u.ModelVersion != "m1" {
		t.Fatalf("提交的用量不对：%+v", u)
	}
	if !tap.Peek().Empty() {
		t.Fatalf("提交后应清空：%+v", tap.Peek())
	}
	if _, ok := tap.Commit(final); ok {
		t.Fatal("同一次调用不应提交两次")
	}
}

func TestTurnTapCommitsUsageFromEarlierChunkOnFinal(t *testing.T) {
	var tap TurnTap
	// 某些兼容接口只在分片里带累计用量，最终完成事件不再带 UsageMetadata。
	partial := &session.Event{
		ID: "ev-1",
		LLMResponse: model.LLMResponse{
			Partial:       true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 20, CandidatesTokenCount: 3, TotalTokenCount: 23},
		},
	}
	final := &session.Event{
		ID:          "ev-1",
		LLMResponse: model.LLMResponse{ModelVersion: "m1", TurnComplete: true},
	}
	tap.Observe(partial)
	tap.Observe(final)
	u, ok := tap.Commit(final)
	if !ok || u.Total() != 23 || u.EventID != "ev-1" || u.ModelVersion != "m1" {
		t.Fatalf("最终事件应提交之前累计的用量：%+v %v", u, ok)
	}
}

func TestContextFillEstimatesAndResets(t *testing.T) {
	fill := NewContextFill()
	if used, est := fill.Used(); used != 0 || est {
		t.Fatalf("尚未实测时不应报告估算：%d %v", used, est)
	}
	fill.Measure(10_000, 100)
	if used, est := fill.Used(); used != 10_100 || !est {
		t.Fatalf("实测 + 尾部 = %d（估算=%v），期望 10100 true", used, est)
	}
	fill.AddPendingBytes(300)
	if used, est := fill.Used(); used != 10_200 || !est {
		t.Fatalf("追加 300 字节应折合 100 token：%d %v", used, est)
	}

	fill.ResetBoundary(500)
	if used, est := fill.Used(); used != 500 || !est {
		t.Fatalf("压缩后应从摘要估算重新开始：%d %v", used, est)
	}
	if got := fill.Baseline(); got != 0 {
		t.Fatalf("下一次实测前基线应为 0：%d", got)
	}
	fill.Measure(9_000, 0)
	if used, est := fill.Used(); used != 9_000 || est {
		t.Fatalf("实测应替换估算且无尾部时不算估算：%d %v", used, est)
	}
	if got := fill.Baseline(); got != 9_000 {
		t.Fatalf("压缩后第一次实测应成为基线：%d", got)
	}
}

func TestSideUsageMetadataRoundTrip(t *testing.T) {
	u := TurnUsage{
		InputTokens: 100, CachedInputTokens: 40, CacheCreationInputTokens: 10,
		OutputTokens: 20, ThoughtsTokens: 5, TotalTokens: 120,
	}
	meta := SideUsageMetadata("title", "m1", u)
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	kind, model, got, ok := SideUsageFrom(decoded)
	if !ok || kind != "title" || model != "m1" {
		t.Fatalf("解析侧袋失败：%q %q %v", kind, model, ok)
	}
	if got.InputTokens != 100 || got.CachedInputTokens != 40 || got.OutputTokens != 20 ||
		got.ThoughtsTokens != 5 || got.CacheCreationInputTokens != 10 || got.Total() != 120 {
		t.Fatalf("侧袋数值不对：%+v", got)
	}
	if !IsSideUsageEvent(decoded) || IsSideUsageEvent(map[string]any{"x": 1}) {
		t.Fatal("IsSideUsageEvent 判断不对")
	}
}

func TestTurnContextMetadataRoundTrip(t *testing.T) {
	bd := &ContextUsageBreakdown{System: 1700, Tools: 11800, Messages: 176500}
	meta := TurnContextMetadata(190_000, true, bd)
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	tc, ok := TurnContextFrom(decoded)
	if !ok || tc.Used != 190_000 || !tc.Estimated {
		t.Fatalf("解析 turn_usage 失败：%+v %v", tc, ok)
	}
	if tc.Breakdown == nil || *tc.Breakdown != *bd {
		t.Fatalf("分项往返不一致：%+v，期望 %+v", tc.Breakdown, bd)
	}
	if !IsTurnContextEvent(decoded) || IsTurnContextEvent(SideUsageMetadata("title", "m", TurnUsage{})) || IsTurnContextEvent(nil) {
		t.Fatal("IsTurnContextEvent 判断不对")
	}
	tc, ok = TurnContextFrom(TurnContextMetadata(12, false, nil))
	if !ok || tc.Used != 12 || tc.Estimated || tc.Breakdown != nil {
		t.Fatalf("无分项记录解析不对：%+v %v", tc, ok)
	}
}

func TestTrackerSeparatesSideUsageAndDedupesEventID(t *testing.T) {
	tracker := NewTracker()
	first := TurnUsage{EventID: "ev-1", InputTokens: 100, OutputTokens: 10, TotalTokens: 110, ModelVersion: "m1"}
	if _, ok := tracker.AppendUsage(first); !ok {
		t.Fatal("首次入账应成功")
	}
	if _, ok := tracker.AppendUsage(first); ok {
		t.Fatal("重复 EventID 不应再次入账")
	}
	if _, ok := tracker.AppendSideUsage(TurnUsage{
		EventID: "ev-side", InputTokens: 50, OutputTokens: 5, TotalTokens: 55, ModelVersion: "m2",
	}); !ok {
		t.Fatal("旁路调用应成功入账")
	}

	last, ok := tracker.Last()
	if !ok || last.InputTokens != 100 || last.ModelVersion != "m1" {
		t.Fatalf("Last 应跳过旁路调用：%+v %v", last, ok)
	}
	totals := tracker.Totals()
	if totals.Turns != 2 || totals.InputTokens != 150 || totals.OutputTokens != 15 || totals.TotalTokens != 165 {
		t.Fatalf("总量应含旁路调用：%+v", totals)
	}
	byModel := tracker.TotalsByModel()
	if byModel["m1"].TotalTokens != 110 || byModel["m2"].TotalTokens != 55 {
		t.Fatalf("按模型汇总不对：%+v", byModel)
	}

	restored := NewTracker()
	restored.RestoreTurns(tracker.All()...)
	if _, ok := restored.AppendUsage(first); ok {
		t.Fatal("恢复后的账本也应对相同 EventID 幂等")
	}
	if got := restored.Totals(); got != totals {
		t.Fatalf("恢复后总量不一致：%+v vs %+v", got, totals)
	}
}

func TestNewTrackerFromEventsReplaysConversationSideAndCompaction(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	events := []*session.Event{
		{
			ID: "ev-side-title", Author: SideUsageAuthor, Timestamp: now.Add(-time.Second),
			LLMResponse: model.LLMResponse{CustomMetadata: SideUsageMetadata("title", "m-side", TurnUsage{
				InputTokens: 40, OutputTokens: 6, TotalTokens: 46,
			})},
		},
		{
			ID: "ev-user", Author: "user", InvocationID: "inv-1", Timestamp: now,
			LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("你好", genai.RoleUser)},
		},
		{
			ID: "ev-1", Author: "ark_agent", InvocationID: "inv-1", Timestamp: now.Add(time.Second),
			LLMResponse: model.LLMResponse{
				Content:       genai.NewContentFromText("回答", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1000, CandidatesTokenCount: 20, TotalTokenCount: 1020},
			},
		},
		{
			// 审批恢复后同一 invocation 的新 run，用量应继续累加到账本但彼此独立。
			ID: "ev-2", Author: "ark_agent", InvocationID: "inv-1", Timestamp: now.Add(2 * time.Second),
			LLMResponse: model.LLMResponse{
				Content:       genai.NewContentFromText("继续", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1200, CandidatesTokenCount: 10, TotalTokenCount: 1210},
			},
		},
		{
			ID: "ev-compact", Author: "user", InvocationID: "inv-compact", Timestamp: now.Add(3 * time.Second),
			Actions: session.EventActions{Compaction: &session.EventCompaction{
				CompactedContent: genai.NewContentFromText("压缩摘要", genai.RoleModel),
			}},
			LLMResponse: model.LLMResponse{
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 5000, CandidatesTokenCount: 200, TotalTokenCount: 5200},
			},
		},
		{
			ID: "ev-3", Author: "ark_agent", InvocationID: "inv-2", Timestamp: now.Add(4 * time.Second),
			LLMResponse: model.LLMResponse{
				Content:       genai.NewContentFromText("新回答", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 900, CandidatesTokenCount: 5, TotalTokenCount: 905},
			},
		},
		{
			ID: "ev-child", Branch: "sub.bg", Author: "sub_agent", Timestamp: now.Add(5 * time.Second),
			LLMResponse: model.LLMResponse{
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 300, CandidatesTokenCount: 30, TotalTokenCount: 330},
			},
		},
		{
			// 每轮上下文结果侧袋事件没有用量，不进入账本。
			ID: "ev-turn-usage", Author: TurnContextAuthor, InvocationID: "inv-2", Timestamp: now.Add(6 * time.Second),
			LLMResponse: model.LLMResponse{CustomMetadata: TurnContextMetadata(905, false, &ContextUsageBreakdown{
				System: 100, Tools: 200, Messages: 605,
			})},
		},
	}

	tracker := NewTrackerFromEvents(events)
	all := tracker.All()
	if len(all) != 6 {
		t.Fatalf("账本条数 = %d，期望 6（标题 1 + 对话 3 + 压缩 1 + 子分支 1）：%+v", len(all), all)
	}
	if !all[0].Side || all[0].EventID != "ev-side-title" {
		t.Fatalf("标题用量应作为旁路入账：%+v", all[0])
	}
	if all[1].EventID != "ev-1" || all[2].EventID != "ev-2" || all[2].Side {
		t.Fatalf("对话事件顺序不正确：%+v", all[:3])
	}
	if !all[3].Side || all[3].EventID != "ev-compact" {
		t.Fatalf("压缩摘要应作为旁路入账：%+v", all[3])
	}
	if all[4].EventID != "ev-3" || all[4].Side {
		t.Fatalf("压缩后的对话仍为对话：%+v", all[4])
	}
	if !all[5].Side || all[5].EventID != "ev-child" {
		t.Fatalf("子分支应作为旁路入账：%+v", all[5])
	}
	if !all[0].At.Equal(now.Add(-time.Second)) || !all[1].At.Equal(now.Add(time.Second)) {
		t.Fatalf("回放应保留事件时间戳：%+v", all[:2])
	}
	last, ok := tracker.Last()
	if !ok || last.EventID != "ev-3" || last.InputTokens != 900 {
		t.Fatalf("Last 应为最后一次对话请求：%+v %v", last, ok)
	}
	if totals := tracker.Totals(); totals.TotalTokens != 46+1020+1210+5200+905+330 {
		t.Fatalf("总量应包含旁路调用：%d", totals.TotalTokens)
	}

	// 重复事件流回放不会重复计数。
	again := NewTrackerFromEvents(append(events, events...))
	if got := again.Totals(); got != tracker.Totals() {
		t.Fatalf("重复事件不应重复入账：%+v vs %+v", got, tracker.Totals())
	}
}
