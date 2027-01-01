package chat

import (
	"math"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/uitest"
	"github.com/hellolyx1618/ark/internal/usage"
)

// testModelSwitcher 为只需要模型/提供方标签的测试提供最小 ModelSwitcher 实现。
type testModelSwitcher struct {
	modelLabel    *ui.Signal[string]
	providerLabel *ui.Signal[string]
	connections   *ui.Signal[[]llm.Connection]
	current       *ui.Signal[string]
}

func (s *testModelSwitcher) ActiveModelLabel() *ui.Signal[string]         { return s.modelLabel }
func (s *testModelSwitcher) ActiveProviderLabel() *ui.Signal[string]      { return s.providerLabel }
func (s *testModelSwitcher) ConnectionList() *ui.Signal[[]llm.Connection] { return s.connections }
func (s *testModelSwitcher) CurrentConnection() *ui.Signal[string]        { return s.current }
func (s *testModelSwitcher) ConnectionSaving() *ui.Signal[bool]           { return nil }
func (s *testModelSwitcher) SetActiveConnection(string)                   {}

func replyFooterTestTurn() *Turn {
	turn := NewTurn("reply-1", "帮我找出去年在海边的照片")
	turn.Started = time.Date(2026, 12, 20, 23, 29, 0, 0, time.Local)
	turn.Final.Set("这是去年夏天在海边拍的照片。")
	total := int64(28_600)
	turn.Usage.Set([]aguiev.TokenUsage{{TotalTokens: &total}})
	turn.Status.Set(TurnCompleted)
	return turn
}

func usageDetailTestTurn() *Turn {
	turn := replyFooterTestTurn()
	turn.Usage.Set([]aguiev.TokenUsage{{
		InputTokens:       aguiev.TokenCount(2_324_676),
		CachedInputTokens: aguiev.TokenCount(2_322_560),
		OutputTokens:      aguiev.TokenCount(3_634),
		ReasoningTokens:   aguiev.TokenCount(196),
		TotalTokens:       aguiev.TokenCount(2_328_310),
	}})
	return turn
}

// 回答操作栏排成一行：复制、赞、踩、用量和时间；分享暂不提供，也不再展示模型名和完整 token 文案。
func TestReplyFooterUsesCompactActionBar(t *testing.T) {
	m := NewModel(Deps{
		Paths:         testPaths(t),
		ModelSwitcher: &testModelSwitcher{modelLabel: ui.NewSignal("deepseek-v4-flash")},
	})
	turn := replyFooterTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("用量 28.6K tok") {
		t.Fatalf("用量应压缩成“用量 28.6K tok”，当前文本：%v", tt.Texts())
	}
	if !tt.HasExactText("23:29") {
		t.Fatalf("回答时间应显示为 23:29，当前文本：%v", tt.Texts())
	}
	for _, old := range []string{"共消耗", "tokens", "deepseek-v4-flash", "分享回答"} {
		if tt.HasText(old) {
			t.Fatalf("新版操作栏不应再显示 %q，当前文本：%v", old, tt.Texts())
		}
	}

	bar, ok := tt.Find("回答操作栏")
	if !ok {
		t.Fatal("找不到回答操作栏")
	}
	labels := []string{"复制回答", "回答有帮助", "回答没有帮助"}
	lastX := float32(-1)
	for _, label := range labels {
		rect, found := tt.Find(label)
		if !found {
			t.Fatalf("找不到操作：%s", label)
		}
		if centerY := rect.Y + rect.H/2; math.Abs(float64(centerY-(bar.Y+bar.H/2))) > 0.5 {
			t.Fatalf("%s 应与操作栏其余内容同一行：%+v，操作栏 %+v", label, rect, bar)
		}
		if rect.X <= lastX {
			t.Fatalf("%s 应按复制、赞、踩的顺序从左到右排列", label)
		}
		lastX = rect.X
	}
	usage, ok := tt.Find("回答用量")
	if !ok || usage.X <= lastX {
		t.Fatalf("用量应排在操作按钮之后，实际 %+v，前一个按钮 %v", usage, lastX)
	}
	at, ok := tt.Find("回答时间")
	if !ok || at.X <= usage.X {
		t.Fatalf("时间应排在用量之后，实际 %+v，用量 %+v", at, usage)
	}

	uitest.CheckClean(t, tt)
}

// 失败轮次的操作栏与正常完成的一轮一致：复制、赞、踩、用量与时间都保留。
func TestReplyFooterShowsUsageOnFailedTurn(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := replyFooterTestTurn()
	turn.Status.Set(TurnFailed)
	turn.Error.Set(TurnError{Message: "本轮模型调用次数已达上限，已停止。", Code: "model_call_budget"})
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("用量 28.6K tok") {
		t.Fatalf("失败轮次也应显示 token 用量，当前文本：%v", tt.Texts())
	}
	if !tt.HasExactText("23:29") {
		t.Fatalf("失败轮次也应显示回答时间，当前文本：%v", tt.Texts())
	}
	for _, label := range []string{"复制回答", "回答有帮助", "回答没有帮助"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("失败轮次操作栏应与正常轮次一致，缺少：%s", label)
		}
	}
	if err := tt.Click("本轮用量明细"); err != nil {
		t.Fatalf("失败轮次的用量入口应可展开：%v", err)
	}
	if !tt.HasExactText("本轮用量") {
		t.Fatalf("失败轮次点击用量入口后应展开明细卡片：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestReplyFooterActions(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := replyFooterTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("复制回答"); err != nil {
		t.Fatalf("点击复制回答：%v", err)
	}
	tt.Frame()
	if got, want := tt.Clipboard(), turnText(turn); got != want {
		t.Fatalf("复制回答写入剪贴板的文本不对：%q，期望 %q", got, want)
	}

	if tt.Checked("回答有帮助") || tt.Checked("回答没有帮助") {
		t.Fatal("新回答的赞和踩都应是未选中状态")
	}
	if err := tt.Click("回答有帮助"); err != nil {
		t.Fatalf("点赞：%v", err)
	}
	tt.Frame()
	if !tt.Checked("回答有帮助") || tt.Checked("回答没有帮助") {
		t.Fatal("点赞后应只选中“有帮助”")
	}
	if err := tt.Click("回答没有帮助"); err != nil {
		t.Fatalf("点踩：%v", err)
	}
	tt.Frame()
	if tt.Checked("回答有帮助") || !tt.Checked("回答没有帮助") {
		t.Fatal("点踩后应取消点赞并选中“没有帮助”")
	}
	if err := tt.Click("回答没有帮助"); err != nil {
		t.Fatalf("取消点踩：%v", err)
	}
	tt.Frame()
	if tt.Checked("回答有帮助") || tt.Checked("回答没有帮助") {
		t.Fatal("再次点击应能取消点踩")
	}

	uitest.CheckClean(t, tt)
}

// 提问和回答的复制按钮使用同一套 30 像素热区、16 像素图标和对勾反馈，不再让提问侧多出“已复制”文字。
func TestPromptAndReplyCopyButtonsMatch(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := replyFooterTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	askCopy, ok := tt.Find("复制提问")
	if !ok {
		t.Fatal("找不到复制提问按钮")
	}
	answerCopy, ok := tt.Find("复制回答")
	if !ok {
		t.Fatal("找不到复制回答按钮")
	}
	if askCopy.W != answerCopy.W || askCopy.H != answerCopy.H {
		t.Fatalf("提问和回答的复制按钮应同尺寸：提问 %+v，回答 %+v", askCopy, answerCopy)
	}
	if askCopy.W != 30 || askCopy.H != 30 {
		t.Fatalf("复制按钮热区应为 30×30，实际 %+v", askCopy)
	}

	if err := tt.Click("复制提问"); err != nil {
		t.Fatalf("复制提问：%v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != turn.Prompt {
		t.Fatalf("复制提问写入剪贴板的文本不对：%q，期望 %q", got, turn.Prompt)
	}
	if tt.HasText("已复制") {
		t.Fatalf("复制成功应由共用的对勾图标反馈，不应额外挤入“已复制”文字：%v", tt.Texts())
	}

	tt.Advance(2*time.Second + 50*time.Millisecond)
	tt.Frame()
	if err := tt.Click("复制回答"); err != nil {
		t.Fatalf("复制回答：%v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != turnText(turn) {
		t.Fatalf("复制回答写入剪贴板的文本不对：%q，期望 %q", got, turnText(turn))
	}
	if tt.HasText("已复制") {
		t.Fatalf("复制回答同样不应额外显示“已复制”文字：%v", tt.Texts())
	}

	uitest.CheckClean(t, tt)
}

func TestFormatTokenCount(t *testing.T) {
	for n, want := range map[int64]string{
		0:         "—",
		999:       "999",
		1_000:     "1K",
		28_600:    "28.6K",
		999_949:   "999.9K",
		999_999:   "1M",
		1_286_000: "1.3M",
	} {
		if got := formatTokenCount(n); got != want {
			t.Errorf("formatTokenCount(%d) = %q，期望 %q", n, got, want)
		}
	}
}

func TestReplyFooterUsageDetailCard(t *testing.T) {
	m := NewModel(Deps{
		Paths: testPaths(t),
		ModelSwitcher: &testModelSwitcher{
			modelLabel:    ui.NewSignal("deepseek-flash"),
			providerLabel: ui.NewSignal("deepseek"),
		},
	})
	turn := usageDetailTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasExactText("本轮用量") {
		t.Fatal("用量明细卡片不应在悬停前出现")
	}
	if err := tt.Hover("本轮用量明细"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(650 * time.Millisecond)
	if !tt.HasExactText("本轮用量") {
		t.Fatalf("悬停后应出现用量明细卡片：%v", tt.Texts())
	}
	for _, want := range []string{
		"2,328,310 tok",
		"deepseek / deepseek-flash",
		"99.9%",
		"2,116 tok",
		"2,322,560 tok",
		"3,634 tok",
	} {
		if !tt.HasExactText(want) {
			t.Fatalf("用量明细缺少 %q：%v", want, tt.Texts())
		}
	}
	if tt.HasExactText("0 tok") {
		t.Fatalf("DeepSeek 没有上报缓存写入，不应显示成 0 tok：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestUsageDetailLongModelStaysSingleLineWithTooltip(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := usageDetailTestTurn()
	usage := turn.Usage.Get()
	usage[0].Provider = "volchengine"
	usage[0].Model = "doubao-seed-2-1-lite-260915"
	turn.Usage.Set(usage)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	if err := tt.Click("本轮用量明细"); err != nil {
		t.Fatal(err)
	}
	const full = "volchengine / doubao-seed-2-1-lite-260915"
	const label = "用量数值-提供方 / 模型"
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("用量卡片应显示提供方/模型：%v", tt.Texts())
	}
	if r.H > 24 {
		t.Fatalf("提供方/模型应单行展示，实际行高 %.1f", r.H)
	}
	if err := tt.Hover(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(full) {
		t.Fatalf("悬浮截断的模型名应显示全文 %q，当前文本：%v", full, tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestReplyFooterUsageDetailCardClickToggles(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := usageDetailTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("本轮用量明细"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText("本轮用量") {
		t.Fatalf("点击用量入口后应展开明细卡片：%v", tt.Texts())
	}
	if err := tt.Click("本轮用量明细"); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText("本轮用量") {
		t.Fatalf("再次点击用量入口应收起明细卡片：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

// 事件时间以 UTC 落库；消息时间和回答时间都必须按本地时区显示，
// 回答时间还应使用本轮结束时刻，而不是提问时刻。
func TestMessageTimesUseLocalZoneAndReplyFinish(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()

	started := time.Date(2026, 12, 23, 1, 30, 0, 0, time.UTC)
	ended := started.Add(time.Minute)
	if got := formatMessageTime(started); got != "09:30" {
		t.Fatalf("UTC 时间应按本地时区显示为 09:30，实际 %q", got)
	}

	m := NewModel(Deps{Paths: testPaths(t)})
	turn := replyFooterTestTurn()
	turn.Started = started
	turn.Ended = ended
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("09:30") {
		t.Fatalf("提问时间应显示为本地 09:30，当前文本：%v", tt.Texts())
	}
	if !tt.HasExactText("09:31") {
		t.Fatalf("回答时间应为本轮结束的本地 09:31，当前文本：%v", tt.Texts())
	}
	for _, wrong := range []string{"01:30", "01:31"} {
		if tt.HasExactText(wrong) {
			t.Fatalf("不应显示未经时区换算的 UTC 时间 %q：%v", wrong, tt.Texts())
		}
	}
	if err := tt.Hover("回答时间"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(650 * time.Millisecond)
	if !tt.HasExactText("2026-12-23 09:31") {
		t.Fatalf("悬停时间应显示本地完整日期，当前文本：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func contextUsageTestModel(t *testing.T) *Model {
	m := NewModel(Deps{
		Paths: testPaths(t),
		ModelSwitcher: &testModelSwitcher{
			connections: ui.NewSignalFunc([]llm.Connection{{ID: "default", Name: "demo", ContextWindow: 1_000_000}}, nil),
			current:     ui.NewSignal("default"),
		},
	})
	m.ContextUsed.Set(190_000)
	m.ContextBreakdown.Set(&usage.ContextUsageBreakdown{System: 1_700, Tools: 11_800, Messages: 176_500})
	return m
}

func exactTextCount(texts []string, want string) int {
	n := 0
	for _, text := range texts {
		if text == want {
			n++
		}
	}
	return n
}

// 输入框右下角显示最近一次请求占上下文窗口的百分比，卡片列出三部分构成。
func TestComposerContextUsageBadgeAndCard(t *testing.T) {
	m := contextUsageTestModel(t)
	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("19%") {
		t.Fatalf("输入框右下角应显示 19%%：%v", tt.Texts())
	}
	if tt.HasExactText("上下文已用 19%") {
		t.Fatal("上下文卡片不应在点击前出现")
	}
	if err := tt.Click("上下文占用"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"上下文已用 19%", "~190K / 1M",
		"系统提示词", "~1.7K",
		"工具定义", "~11.8K",
		"对话消息", "~176.5K",
	} {
		if !tt.HasExactText(want) {
			t.Fatalf("上下文卡片缺少 %q：%v", want, tt.Texts())
		}
	}
	for _, old := range []string{"模型输出", "会话累计输入"} {
		if tt.HasExactText(old) {
			t.Fatalf("上下文卡片不应再显示 %q：%v", old, tt.Texts())
		}
	}
	if err := tt.Click("上下文占用"); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText("上下文已用 19%") {
		t.Fatal("再次点击应收起上下文卡片")
	}
	uitest.CheckClean(t, tt)
}

// 旧会话没有分项元数据时，三项显示 —，不加说明文字。
func TestComposerContextUsageCardWithoutBreakdown(t *testing.T) {
	m := contextUsageTestModel(t)
	m.ContextBreakdown.Set(nil)
	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("上下文占用"); err != nil {
		t.Fatal(err)
	}
	if got := exactTextCount(tt.Texts(), "—"); got != 3 {
		t.Fatalf("无分项时三项应显示 —，实际出现 %d 次：%v", got, tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

// 上下文占用含未测尾部估算时，百分比带 ~ 前缀，卡片不再额外显示估算说明。
func TestComposerContextUsageCardMarksEstimate(t *testing.T) {
	m := contextUsageTestModel(t)
	m.ContextEstimated.Set(true)
	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("~19%") {
		t.Fatalf("含估算尾部时徽标应显示 ~19%%：%v", tt.Texts())
	}
	if err := tt.Click("上下文占用"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText("上下文已用 ~19%") {
		t.Fatalf("估算态上下文卡片标题应显示 ~19%%：%v", tt.Texts())
	}
	if tt.HasExactText("含尚未计入请求的估算内容") {
		t.Fatalf("上下文卡片不应显示估算说明：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

// 没有配置窗口或还没有模型请求用量时不显示徽标。
func TestComposerContextUsageBadgeNeedsWindowAndUsage(t *testing.T) {
	m := contextUsageTestModel(t)
	m.ContextUsed.Set(0)
	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasExactText("19%") {
		t.Fatalf("没有请求用量时不应显示上下文徽标：%v", tt.Texts())
	}
	m.ContextUsed.Set(190_000)
	m.ModelSwitcher().(*testModelSwitcher).connections.Update(func([]llm.Connection) []llm.Connection {
		return []llm.Connection{{ID: "default", Name: "demo", ContextWindow: 0}}
	})
	tt.Frame()
	if tt.HasExactText("19%") {
		t.Fatalf("没有配置上下文窗口时不应显示上下文徽标：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}
