package chat

import (
	"context"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/service"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
	"ark/internal/uitest"
)

// titleQuery 超过 20 字，用于触发 LLM 标题总结路径。
const titleQuery = "帮我总结一下北京三天的旅行行程和吃过的餐厅"

type runnerEmbedder struct{}

func (runnerEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, store.EmbeddingDim)
		out[i][0] = 1
	}
	return out, nil
}

type runnerModel struct {
	titleCalls    atomic.Int64
	titleStarted  chan struct{}
	titleRelease  chan struct{}
	answerStarted chan struct{}
}

func (*runnerModel) Name() string { return "fake-runner-model" }

func (*runnerModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *runnerModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	var prompt strings.Builder
	for _, content := range req.Contents {
		for _, part := range content.Parts {
			if part != nil {
				prompt.WriteString(part.Text)
			}
		}
	}
	if strings.Contains(prompt.String(), "请给下面这段用户问题起一个会话标题") {
		m.titleCalls.Add(1)
		return func(yield func(*model.LLMResponse, error) bool) {
			if m.titleStarted != nil {
				close(m.titleStarted)
				<-m.titleRelease
			}
			yield(&model.LLMResponse{Content: genai.NewContentFromText(" LLM 摘要标题 ", genai.RoleModel)}, nil)
		}
	}
	return func(yield func(*model.LLMResponse, error) bool) {
		if m.answerStarted != nil {
			close(m.answerStarted)
		}
		for _, chunk := range []string{"你", "好"} {
			if !yield(&model.LLMResponse{
				Content: genai.NewContentFromText(chunk, genai.RoleModel),
				Partial: true,
			}, nil) {
				return
			}
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("你好", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestChatStreamsFromRunner(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	mdl := &runnerModel{}
	runner := agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl)

	m := newTestModel(svc, nil)
	m.SetRunner(runner)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	reply := ask(t, m, tt, titleQuery)
	if messageText(reply) != "你好" {
		t.Fatalf("流式回复应为“你好”，实际 %q", messageText(reply))
	}
	if !reply.Real || !reply.Done.Peek() || !reply.Complete.Peek() {
		t.Errorf("真实回复应标记为完成：%+v", reply)
	}
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	conv := m.Current()
	if conv == nil || len(conv.ID) != 36 {
		t.Fatalf("新会话应使用 ADK 生成的 UUID，实际 %+v", conv)
	}
	stored, err := st.ListConversations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].ID != conv.ID {
		t.Fatalf("侧栏会话 ID 应与 agent_sessions.id 一致：%+v / %q", stored, conv.ID)
	}
	if stored[0].Title != "LLM 摘要标题" {
		t.Fatalf("LLM 标题应写回数据库：%q", stored[0].Title)
	}
	if got := mdl.titleCalls.Load(); got != 1 {
		t.Fatalf("长问句应只调用一次 LLM 摘要，实际 %d 次", got)
	}
	uitest.CheckClean(t, tt)
}

func TestNewChatCreatesSessionOnFirstMessage(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	runner := agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{})

	m := newTestModel(svc, nil)
	m.SetRunner(runner)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if conv := m.Current(); conv == nil || conv.ID != draftThreadID {
		t.Fatalf("点击新对话应只重置 UI，保留草稿 ID，实际 %+v", conv)
	}
	stored, err := st.ListConversations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 0 {
		t.Fatalf("点击新对话不应提前落库，实际 %+v", stored)
	}

	ask(t, m, tt, titleQuery)
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	conv := m.Current()
	if conv == nil || len(conv.ID) != 36 {
		t.Fatalf("首问发送后才应拿到 ADK UUID，实际 %+v", conv)
	}
	stored, err = st.ListConversations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].ID != conv.ID {
		t.Fatalf("首问发送后应落库：%+v / %q", stored, conv.ID)
	}
	uitest.CheckClean(t, tt)
}

func TestShortQuestionUsesQueryAsTitle(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	mdl := &runnerModel{}
	m := newTestModel(svc, nil)
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	const shortQuery = "你好"
	ask(t, m, tt, shortQuery)
	conv := m.Current()
	if conv == nil || conv.Title != shortQuery || len(conv.ID) != 36 {
		t.Fatalf("短问句应直接用原句建会话，实际 %+v", conv)
	}
	if got := mdl.titleCalls.Load(); got != 0 {
		t.Fatalf("不超过 20 字不应调用 LLM 摘要，实际 %d 次", got)
	}
	stored, err := st.ListConversations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].ID != conv.ID || stored[0].Title != shortQuery {
		t.Fatalf("短问句标题应随 session 落库：%+v", stored)
	}
	uitest.CheckClean(t, tt)
}

func TestNewChatShowsSummaryBeforeAnswer(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	started := make(chan struct{})
	release := make(chan struct{})
	answerStarted := make(chan struct{})
	mdl := &runnerModel{titleStarted: started, titleRelease: release, answerStarted: answerStarted}
	m := newTestModel(svc, nil)
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type(titleQuery)
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}

	<-started
	if conv := m.Current(); conv == nil || conv.Title != "新对话" {
		t.Fatalf("标题总结完成前应保持“新对话”，实际 %+v", conv)
	}
	select {
	case <-answerStarted:
		t.Fatal("标题总结完成前不应开始 LLM 回答")
	default:
	}
	close(release)

	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	uitest.WaitUntil(t, tt, func() bool {
		select {
		case <-answerStarted:
			return true
		default:
			return false
		}
	})
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && len(conv.Msgs.Peek()) == 2 && conv.Msgs.Peek()[1].Done.Peek()
	})
	uitest.CheckClean(t, tt)
}

func TestChatAppliesToolEvidenceAndArtifact(t *testing.T) {
	m := newTestModel(nil, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	msg := newAssistantMessage("conv-1", true)
	msg.ID = "msg-1"
	msg.Found.Set(true)
	m.Current().Msgs.Set([]Message{msg})

	m.applyGUIEvent(msg, toolStart("c1", agent.ToolSearchPhotos))
	m.applyGUIEvent(msg, toolArgs("c1", `{"query":"北京"}`))
	m.applyGUIEvent(msg, toolEnd("c1"))
	m.applyGUIEvent(msg, toolResult("tool-c1", "c1",
		`{"result":[{"id":7,"caption":"海边","originPath":"/photos/a.jpg"}]}`))
	artifact := events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"name": "report.md", "version": 2},
	}))
	artifact.SetTimestamp(time.Unix(1002, 0).UnixMilli())
	m.applyGUIEvent(msg, artifact)
	msg.Done.Set(true)
	msg.Complete.Set(true)
	tt.Frame()

	cards := historyToolCards(msg)
	if len(cards) != 1 || cards[0].Status != "ok" {
		t.Fatalf("调用与响应应合成一张已完成工具卡：%+v", cards)
	}
	if got := stepEvidenceAll(msg); len(got) != 1 || got[0].ID != 7 {
		t.Fatalf("依据应挂到对应工具卡：%+v", got)
	}
	artifacts := historyArtifacts(msg)
	if len(artifacts) != 1 || artifacts[0].FileName != "report.md" || artifacts[0].Version != 2 {
		t.Fatalf("生成物信号不正确：%+v", artifacts)
	}
	if !tt.HasText("生成物") || !tt.HasText("report.md") {
		t.Error("生成物卡片没有显示文件名")
	}
	if tt.HasText("text/markdown") || tt.HasText("42 B") {
		t.Error("生成物卡片不应显示文件类型或大小")
	}
	if tt.HasText("预览加载中") {
		t.Error("非图片生成物不应显示“预览加载中”")
	}
	if _, ok := tt.Find("生成物文件图标：report.md"); !ok {
		t.Error("非图片生成物应显示文件图标")
	}
	if tt.HasText("另存为") || tt.HasText("导出") || tt.HasText("打开") {
		t.Error("生成物卡片不应出现导出或打开按钮")
	}
	title, okTitle := tt.Find("完成状态文案")
	arrow, okArrow := tt.Find("展开图标")
	if !okTitle || !okArrow {
		t.Fatalf("完成状态文案或展开图标没有显示：title=%v arrow=%v", okTitle, okArrow)
	}
	if arrow.X <= title.X+title.W {
		t.Errorf("展开图标应在完成状态文案后边：titleX=%.1f titleW=%.1f arrowX=%.1f", title.X, title.W, arrow.X)
	}
	if err := tt.Click("执行过程"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("“北京”") || !tt.HasText("找到 1 张照片") {
		t.Error("展开后没有显示工具卡摘要")
	}
	if _, ok := tt.Find("检索图标"); !ok {
		t.Error("照片检索工具卡没有显示检索图标")
	}
	if _, okParams := tt.Find("工具参数"); !okParams {
		t.Fatal("工具卡应显示参数段")
	}
	if _, okResult := tt.Find("工具结果"); !okResult {
		t.Fatal("工具卡应显示结果段")
	}
	// 点开工具卡才看详情：耗时、参数全文与结果全文都在展开态里。
	if err := tt.Click("方法名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("工具耗时"); !ok {
		t.Error("展开工具卡后应显示耗时")
	}
	if _, ok := tt.Find("工具结果全文"); !ok {
		t.Error("展开工具卡后应显示结果全文")
	}
	if _, ok := tt.Find("步骤记忆卡片"); !ok || !tt.HasText("海边") {
		t.Error("展开后没有在对应工具卡内显示记忆卡片")
	}
	uitest.CheckClean(t, tt)
}

// historyToolCards 取一条消息里的全部工具卡。
func historyToolCards(msg Message) []ToolCard {
	if msg.Parts == nil {
		return nil
	}
	var out []ToolCard
	for _, p := range msg.Parts.Peek() {
		if p.Kind != PartTools || p.Tools == nil {
			continue
		}
		out = append(out, p.Tools.Peek()...)
	}
	return out
}

// historyArtifacts 取一条消息里的全部生成物。
func historyArtifacts(msg Message) []Artifact {
	if msg.Parts == nil {
		return nil
	}
	var out []Artifact
	for _, p := range msg.Parts.Peek() {
		if p.Kind != PartArtifacts || p.Artifacts == nil {
			continue
		}
		out = append(out, p.Artifacts.Peek()...)
	}
	return out
}

// mixedRunnerModel 造混合响应：第一轮先说一句再调工具，第二轮给最终回答。
type mixedRunnerModel struct{ calls atomic.Int64 }

func (*mixedRunnerModel) Name() string { return "fake-mixed-runner" }

func (*mixedRunnerModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *mixedRunnerModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		var prompt strings.Builder
		for _, content := range req.Contents {
			for _, part := range content.Parts {
				if part != nil {
					prompt.WriteString(part.Text)
				}
			}
		}
		if strings.Contains(prompt.String(), "请给下面这段用户问题起一个会话标题") {
			yield(&model.LLMResponse{Content: genai.NewContentFromText("相册标题", genai.RoleModel)}, nil)
			return
		}
		if m.calls.Add(1) == 1 {
			// 预叙文本先以增量到达，再和工具调用合成同一个响应。
			for _, chunk := range []string{"我先查一下", "相册"} {
				if !yield(&model.LLMResponse{
					Content: genai.NewContentFromText(chunk, genai.RoleModel),
					Partial: true,
				}, nil) {
					return
				}
			}
			mixed := genai.NewContentFromText("我先查一下相册", genai.RoleModel)
			mixed.Parts = append(mixed.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{
				ID:   "call_mixed_1",
				Name: "search_photos",
				Args: map[string]any{"query": "相册"},
			}})
			yield(&model.LLMResponse{Content: mixed}, nil)
			return
		}
		for _, chunk := range []string{"查到", "了"} {
			if !yield(&model.LLMResponse{
				Content: genai.NewContentFromText(chunk, genai.RoleModel),
				Partial: true,
			}, nil) {
				return
			}
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("查到了", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

// blockingMixedModel 在预叙与工具调用之后停住，让测试能在「流进行中」断言渲染顺序。
type blockingMixedModel struct {
	calls   atomic.Int64
	release chan struct{}
}

func (*blockingMixedModel) Name() string { return "fake-blocking-mixed-runner" }

func (*blockingMixedModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *blockingMixedModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		var prompt strings.Builder
		for _, content := range req.Contents {
			for _, part := range content.Parts {
				if part != nil {
					prompt.WriteString(part.Text)
				}
			}
		}
		if strings.Contains(prompt.String(), "请给下面这段用户问题起一个会话标题") {
			yield(&model.LLMResponse{Content: genai.NewContentFromText("相册标题", genai.RoleModel)}, nil)
			return
		}
		if m.calls.Add(1) == 1 {
			for _, chunk := range []string{"我先查一下", "相册"} {
				if !yield(&model.LLMResponse{
					Content: genai.NewContentFromText(chunk, genai.RoleModel),
					Partial: true,
				}, nil) {
					return
				}
			}
			mixed := genai.NewContentFromText("我先查一下相册", genai.RoleModel)
			mixed.Parts = append(mixed.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{
				ID:   "call_block_1",
				Name: "search_photos",
				Args: map[string]any{"query": "相册"},
			}})
			yield(&model.LLMResponse{Content: mixed}, nil)
			return
		}
		// 第二轮停住：这一段里回复还在生成中。
		<-m.release
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("查到了", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

// TestChatSegmentsPutPreambleBeforeToolCard 锁定 C4-seg 的目标形态：
// 预叙文本在工具卡片上方、最终回答在下方；实时流与历史恢复的分段结构一致。
func TestChatSegmentsPutPreambleBeforeToolCard(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{Caption: "unused"}
	svc := app.NewService(st, fake.Start(t))
	m := newTestModel(svc, nil)
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, &mixedRunnerModel{}))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	reply := ask(t, m, tt, "查一下相册")
	parts := reply.Parts.Peek()
	if len(parts) != 3 {
		t.Fatalf("期望 3 段（正文 → 工具卡片 → 正文），得到 %d：%+v", len(parts), snapshot(parts))
	}
	if parts[0].Kind != PartText || parts[1].Kind != PartTools || parts[2].Kind != PartText {
		t.Fatalf("分段顺序不正确：%+v", snapshot(parts))
	}
	if got := parts[0].Text.Peek(); got != "我先查一下相册" {
		t.Fatalf("第一段应是预叙文本，实际 %q", got)
	}
	if got := parts[2].Text.Peek(); got != "查到了" {
		t.Fatalf("第三段应是最终回答，实际 %q", got)
	}
	if got := len(parts[1].Tools.Peek()); got != 1 {
		t.Fatalf("工具片段应有 1 张卡，实际 %d", got)
	}

	// 渲染顺序：预叙文本在面板上方，最终回答在面板下方。
	preamble, okPre := tt.Find("我先查一下相册")
	panel, okPanel := tt.Find("执行过程")
	answer, okAnswer := tt.Find("查到了")
	if !okPre || !okPanel || !okAnswer {
		t.Fatalf("预叙文本、工具面板或最终回答没有显示：preamble=%v panel=%v answer=%v", okPre, okPanel, okAnswer)
	}
	if preamble.Y >= panel.Y {
		t.Errorf("预叙文本应在工具面板上方：preambleY=%.1f panelY=%.1f", preamble.Y, panel.Y)
	}
	if answer.Y <= panel.Y {
		t.Errorf("最终回答应在工具面板下方：answerY=%.1f panelY=%.1f", answer.Y, panel.Y)
	}

	// 历史恢复：重开会话后分段结构与实时流一致。
	tt.Close()
	m2 := newTestModel(svc, nil)
	tt2 := ui.NewTesterWith(mount(m2), 1180, 760, ui.TesterOptions{})
	defer tt2.Close()
	tt2.Frame()
	uitest.WaitUntil(t, tt2, func() bool {
		items := m2.Threads.Peek()[0].Msgs.Peek()
		return len(items) >= 2 && len(items[1].Parts.Peek()) == 3
	})
	restored := m2.Threads.Peek()[0].Msgs.Peek()[1]
	restoredParts := restored.Parts.Peek()
	if restoredParts[0].Kind != PartText || restoredParts[1].Kind != PartTools || restoredParts[2].Kind != PartText {
		t.Fatalf("历史恢复的分段顺序不正确：%+v", snapshot(restoredParts))
	}
	if got := restoredParts[0].Text.Peek(); got != "我先查一下相册" {
		t.Fatalf("历史恢复的第一段应是预叙文本，实际 %q", got)
	}
	if got := restoredParts[2].Text.Peek(); got != "查到了" {
		t.Fatalf("历史恢复的第三段应是最终回答，实际 %q", got)
	}
	if !tt2.HasText("我先查一下相册") || !tt2.HasText("查到了") {
		t.Error("历史恢复后正文应照常显示")
	}
	uitest.CheckClean(t, tt2)
}

// TestChatSegmentsDuringStreamShowPreambleAbovePanel 锁定「流进行中」的渲染顺序：
// 预叙文本要立刻出现在工具面板上方，不能等到对话结束、消息重建之后才归位。
func TestChatSegmentsDuringStreamShowPreambleAbovePanel(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{Caption: "unused"}
	svc := app.NewService(st, fake.Start(t))
	m := newTestModel(svc, nil)
	blocker := &blockingMixedModel{release: make(chan struct{})}
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, blocker))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	before := len(m.Current().Msgs.Peek())
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("查一下相册")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}

	// 等到预叙文本与工具卡片都到场，而回复还在生成中。
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		if conv == nil || len(conv.Msgs.Peek()) != before+2 {
			return false
		}
		reply := conv.Msgs.Peek()[before+1]
		return len(historyToolCards(reply)) > 0 && len(reply.Parts.Peek()) >= 2 && !reply.Done.Peek()
	})
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("我先查一下相册") })
	tt.Frame()

	preamble, okPre := tt.Find("我先查一下相册")
	panel, okPanel := tt.Find("执行过程")
	if !okPre || !okPanel {
		t.Fatalf("流进行中应显示预叙文本与工具面板：preamble=%v panel=%v", okPre, okPanel)
	}
	if preamble.Y >= panel.Y {
		t.Errorf("流进行中预叙文本应在工具面板上方：preambleY=%.1f panelY=%.1f", preamble.Y, panel.Y)
	}

	// 放开模型让这一轮结束，最终回答仍要落在工具面板下方。
	close(blocker.release)
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && len(conv.Msgs.Peek()) == before+2 && conv.Msgs.Peek()[before+1].Done.Peek()
	})
	tt.Frame()
	answer, okAnswer := tt.Find("查到了")
	if !okAnswer {
		t.Fatal("最终回答应显示")
	}
	if answer.Y <= panel.Y {
		t.Errorf("最终回答应在工具面板下方：answerY=%.1f panelY=%.1f", answer.Y, panel.Y)
	}
	uitest.CheckClean(t, tt)
}

// TestChatSegmentsKeepToolCardWithoutPreamble 锁定降级分支：
// 模型不预叙、直接调工具时，工具卡片仍然可见、排在最终回答之前。
func TestChatSegmentsKeepToolCardWithoutPreamble(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{Caption: "unused"}
	svc := app.NewService(st, fake.Start(t))
	m := newTestModel(svc, nil)
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, &noPreambleModel{}))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	reply := ask(t, m, tt, "查一下相册")
	parts := reply.Parts.Peek()
	if len(parts) != 2 || parts[0].Kind != PartTools || parts[1].Kind != PartText {
		t.Fatalf("期望「工具卡片 → 正文」两段，得到 %+v", snapshot(parts))
	}
	if _, ok := tt.Find("执行过程"); !ok {
		t.Error("模型不预叙时工具卡片仍应可见")
	}
	uitest.CheckClean(t, tt)
}

// noPreambleModel 不预叙，直接调工具再给最终回答。
type noPreambleModel struct{ calls atomic.Int64 }

func (*noPreambleModel) Name() string { return "fake-no-preamble" }

func (*noPreambleModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *noPreambleModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		var prompt strings.Builder
		for _, content := range req.Contents {
			for _, part := range content.Parts {
				if part != nil {
					prompt.WriteString(part.Text)
				}
			}
		}
		if strings.Contains(prompt.String(), "请给下面这段用户问题起一个会话标题") {
			yield(&model.LLMResponse{Content: genai.NewContentFromText("相册标题", genai.RoleModel)}, nil)
			return
		}
		if m.calls.Add(1) == 1 {
			mixed := genai.NewContentFromText("", genai.RoleModel)
			mixed.Parts = append(mixed.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{
				ID:   "call_no_preamble_1",
				Name: "search_photos",
				Args: map[string]any{"query": "相册"},
			}})
			yield(&model.LLMResponse{Content: mixed}, nil)
			return
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("查到了", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestChatUserMessageIsCopyable(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	m := newTestModel(svc, nil)
	m.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}))
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	ask(t, m, tt, titleQuery)
	box, ok := tt.Find(titleQuery)
	if !ok {
		t.Fatalf("找不到用户消息气泡 %q", titleQuery)
	}
	tt.SetClipboard("")
	tt.ClickAt(box.Center())
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("用户消息气泡应支持全选和复制")
	}
	if got := tt.Clipboard(); got != titleQuery {
		t.Fatalf("复制的用户消息应为 %q，实际 %q", titleQuery, got)
	}

	bb, ok := tt.Find("你好")
	if !ok {
		t.Fatal("找不到助手回复")
	}
	tt.SetClipboard("")
	tt.ClickAt(bb.Center())
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("助手回复应支持全选和复制")
	}
	if got := tt.Clipboard(); got != "你好" {
		t.Fatalf("复制的助手回复应为 %q，实际 %q", "你好", got)
	}
	uitest.CheckClean(t, tt)
}
