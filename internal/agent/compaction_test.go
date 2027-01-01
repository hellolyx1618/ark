package agent

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/utils"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session/compaction"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/store"
)

func TestCompactionConfigForWindow(t *testing.T) {
	mdl := &streamingModel{chunks: []string{"好"}}
	policy := defaultRunPolicy()
	cases := []struct {
		name     string
		window   int
		fallback int
		policy   RunPolicy
		want     int
	}{
		{"window unknown with fallback", 0, DefaultCompactionFallbackThreshold, policy, DefaultCompactionFallbackThreshold},
		{"window unknown without fallback", 0, 0, policy, 0},
		{"fallback below min threshold", 0, 2000, policy, 0},
		{"known window ignores fallback", 64000, 100000, policy, 48000},
		{"tiny window", 4000, DefaultCompactionFallbackThreshold, policy, 0},
		{"ratio disabled", 64000, DefaultCompactionFallbackThreshold, func() RunPolicy { p := policy; p.CompactionThresholdRatio = 0; return p }(), 0},
		{"retention disabled", 64000, DefaultCompactionFallbackThreshold, func() RunPolicy { p := policy; p.EventRetentionSize = 0; return p }(), 0},
		{"64k window", 64000, DefaultCompactionFallbackThreshold, policy, 48000},
		{"custom ratio", 32000, DefaultCompactionFallbackThreshold, func() RunPolicy { p := policy; p.CompactionThresholdRatio = 0.5; return p }(), 16000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.policy
			p.CompactionFallbackThreshold = tc.fallback
			cfg, err := compactionConfigForWindow(tc.window, p, mdl)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == 0 {
				if cfg != nil {
					t.Fatalf("期望不启用压缩，实际 %+v", cfg)
				}
				return
			}
			if cfg == nil || cfg.TokenThreshold != tc.want {
				t.Fatalf("TokenThreshold = %v，期望 %d", cfg, tc.want)
			}
			if cfg.EventRetentionSize != p.EventRetentionSize || cfg.Summarizer == nil {
				t.Errorf("压缩配置不完整：%+v", cfg)
			}
		})
	}
}

func TestSummaryPromptTemplate(t *testing.T) {
	for _, want := range []string{
		compaction.ConversationHistoryPlaceholder,
		"对话语言",
		"工具原名",
		"Durable facts",
		"逐字照抄",
		"原样延续",
	} {
		if !strings.Contains(summaryPromptTemplate, want) {
			t.Errorf("中文摘要提示词缺少关键约束 %q", want)
		}
	}
	if _, err := compaction.NewLLMSummarizer(compaction.LLMSummarizerConfig{
		Model:          &compactionModel{},
		PromptTemplate: summaryPromptTemplate,
	}); err != nil {
		t.Fatalf("中文摘要提示词应能被 ADK 接受：%v", err)
	}
}

func TestParseRunPolicyCompaction(t *testing.T) {
	defaults := defaultRunPolicy()
	data := []byte(`{
		"compaction_threshold_ratio":0.6,
		"compaction_fallback_threshold":16384,
		"compaction_min_threshold":8192,
		"compaction_event_retention_size":4,
		"compaction_summary_timeout":"30s"
	}`)
	got, err := parseRunPolicy(data, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if got.CompactionThresholdRatio != 0.6 || got.CompactionFallbackThreshold != 16384 ||
		got.CompactionMinThreshold != 8192 ||
		got.EventRetentionSize != 4 || got.SummaryTimeout != 30*time.Second {
		t.Fatalf("压缩策略解析结果不正确：%+v", got)
	}

	// 未配置压缩字段时应沿用默认值。
	old, err := parseRunPolicy([]byte(`{"max_llm_calls":10}`), defaults)
	if err != nil {
		t.Fatal(err)
	}
	if old.CompactionThresholdRatio != defaults.CompactionThresholdRatio ||
		old.CompactionFallbackThreshold != defaults.CompactionFallbackThreshold ||
		old.EventRetentionSize != defaults.EventRetentionSize ||
		old.SummaryTimeout != defaults.SummaryTimeout {
		t.Fatalf("旧策略文件应保留压缩默认值：%+v", old)
	}

	for _, bad := range []string{
		`{"compaction_threshold_ratio":1.5}`,
		`{"compaction_threshold_ratio":-0.1}`,
		`{"compaction_fallback_threshold":-1}`,
		`{"compaction_min_threshold":-1}`,
		`{"compaction_event_retention_size":-1}`,
		`{"compaction_summary_timeout":"bad"}`,
	} {
		if _, err := parseRunPolicy([]byte(bad), defaults); err == nil {
			t.Errorf("非法压缩配置应报错：%s", bad)
		}
	}
}

// compactionModel 在普通回答里报告很大的 prompt token 数，在摘要调用
// （非流式）时返回一段摘要正文。
type compactionModel struct {
	summaries int
	answers   int
}

func (*compactionModel) Name() string                        { return "fake-compaction" }
func (*compactionModel) Capabilities() adkmodel.Capabilities { return adkmodel.Capabilities{} }

func (m *compactionModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		if !stream {
			m.summaries++
			yield(&adkmodel.LLMResponse{
				Content: genai.NewContentFromText("摘要：用户问了问题", genai.RoleModel),
				UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
					PromptTokenCount: 1000, CandidatesTokenCount: 20, TotalTokenCount: 1020,
				},
			}, nil)
			return
		}
		m.answers++
		yield(&adkmodel.LLMResponse{
			Content:      genai.NewContentFromText("回答", genai.RoleModel),
			TurnComplete: true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 50000, CandidatesTokenCount: 10, TotalTokenCount: 50010,
			},
		}, nil)
	}
}

// spreadEventTimestamps 把已有事件排成严格递增的过去时间戳，避免测试里
// 相邻轮次落在同一毫秒而让 ADK 的压缩窗口把同时间戳事件整体保留。
func spreadEventTimestamps(t *testing.T, st *store.Store, sessionID string) {
	t.Helper()
	rows, err := st.DB().Query(`SELECT id FROM agent_events WHERE session_id=? ORDER BY timestamp, id`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	base := time.Now().UTC().Add(-time.Duration(len(ids)+2) * time.Second)
	for i, id := range ids {
		ts := utils.ToMillis(base.Add(time.Duration(i) * time.Second))
		if _, err := st.DB().Exec(`UPDATE agent_events SET timestamp=? WHERE id=?`, ts, id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestContextWindowTriggersCompactionWithoutLeakingSummary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		window int
	}{
		{"known window", 60000},
		{"unknown window uses fallback", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testCompactionWithoutLeakingSummary(t, tc.window)
		})
	}
}

func testCompactionWithoutLeakingSummary(t *testing.T, window int) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestService(t, st, nil)
	defer svc.Close()
	mdl := &compactionModel{}
	r := NewRunner(svc.runnerDeps(nil, nil))
	r.model = mdl
	mutateTestPolicy(r, func(p *RunPolicy) { p.EventRetentionSize = 2 })

	conn := llm.Connection{
		ID: llm.DefaultConnectionID, Provider: llm.DeepSeek,
		Model: "deepseek-flash", BaseURL: "https://api.deepseek.com",
		APIKey: "sk-test", ContextWindow: window,
	}
	ctx := context.Background()
	if err := llm.SaveConnection(ctx, svc.SettingsService, conn); err != nil {
		t.Fatal(err)
	}
	if err := llm.SetActiveConnection(ctx, svc.SettingsService, conn.ID); err != nil {
		t.Fatal(err)
	}
	if cfg, err := r.compactionConfig(ctx, mdl, r.policy.Snapshot()); err != nil || cfg == nil {
		t.Fatalf("期望生成压缩配置，实际 cfg=%+v err=%v", cfg, err)
	}

	// 第一轮建立历史，后续轮次 prompt 超过阈值且尾部之外有可压缩窗口时触发压缩。
	first := runStream(t, r, ctx, "", "问题一")
	var sessionID string
	for _, ev := range first {
		if meta, ok := ev.(*aguiev.CustomEvent); ok {
			if sessionMeta, ok := agui.SessionMetaFromEvent(meta); ok {
				sessionID = sessionMeta.SessionID
			}
		}
	}
	if sessionID == "" {
		t.Fatal("首轮未产出会话 ID")
	}
	spreadEventTimestamps(t, st, sessionID)
	third := runStream(t, r, ctx, sessionID, "问题二")
	spreadEventTimestamps(t, st, sessionID)
	second := runStream(t, r, ctx, sessionID, "问题三")

	history, err := svc.ConversationService.SessionEvents(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if mdl.summaries == 0 {
		t.Fatal("上下文窗口应触发压缩摘要调用")
	}
	for _, run := range [][]aguiev.Event{first, third, second} {
		for _, ev := range run {
			if content, ok := ev.(*aguiev.TextMessageContentEvent); ok && strings.Contains(content.Delta, "摘要：") {
				t.Error("压缩摘要不应作为助手正文推给界面")
			}
		}
	}
	compacted := 0
	for _, ev := range history {
		if ev.Actions.Compaction != nil {
			compacted++
		}
	}
	if compacted == 0 {
		t.Error("压缩摘要事件未持久化到会话历史")
	}
	notified := 0
	for _, run := range [][]aguiev.Event{first, third, second} {
		for _, ev := range run {
			if ce, ok := ev.(*aguiev.CustomEvent); ok {
				if _, ok := agui.CompactionFromEvent(ce); ok {
					notified++
				}
			}
		}
	}
	if notified == 0 {
		t.Error("发生压缩时应向界面发出压缩提示事件")
	}
}
