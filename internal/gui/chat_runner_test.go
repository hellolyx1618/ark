package gui

import (
	"context"
	"iter"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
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
	runner := agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl, nil)

	sh := New(svc)
	sh.Runner = runner
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	reply := ask(t, sh, tt, titleQuery)
	if reply.Text.Peek() != "你好" {
		t.Fatalf("流式回复应为“你好”，实际 %q", reply.Text.Peek())
	}
	if !reply.Real || !reply.Done.Peek() || !reply.Complete.Peek() {
		t.Errorf("真实回复应标记为完成：%+v", reply)
	}
	waitUntil(t, tt, func() bool {
		conv := current(sh)
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	conv := current(sh)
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
	checkClean(t, tt)
}

func TestNewChatCreatesSessionOnFirstMessage(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	runner := agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}, nil)

	sh := New(svc)
	sh.Runner = runner
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if conv := current(sh); conv == nil || conv.ID != draftConvID {
		t.Fatalf("点击新对话应只重置 UI，保留草稿 ID，实际 %+v", conv)
	}
	stored, err := st.ListConversations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 0 {
		t.Fatalf("点击新对话不应提前落库，实际 %+v", stored)
	}

	ask(t, sh, tt, titleQuery)
	waitUntil(t, tt, func() bool {
		conv := current(sh)
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	conv := current(sh)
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
	checkClean(t, tt)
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
	sh := New(svc)
	sh.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl, nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	const shortQuery = "你好"
	ask(t, sh, tt, shortQuery)
	conv := current(sh)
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
	checkClean(t, tt)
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
	sh := New(svc)
	sh.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, mdl, nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	if conv := current(sh); conv == nil || conv.Title != "新对话" {
		t.Fatalf("标题总结完成前应保持“新对话”，实际 %+v", conv)
	}
	select {
	case <-answerStarted:
		t.Fatal("标题总结完成前不应开始 LLM 回答")
	default:
	}
	close(release)

	waitUntil(t, tt, func() bool {
		conv := current(sh)
		return conv != nil && conv.Title == "LLM 摘要标题"
	})
	waitUntil(t, tt, func() bool {
		select {
		case <-answerStarted:
			return true
		default:
			return false
		}
	})
	waitUntil(t, tt, func() bool {
		conv := current(sh)
		return conv != nil && len(conv.Msgs.Peek()) == 2 && conv.Msgs.Peek()[1].Done.Peek()
	})
	checkClean(t, tt)
}

func TestChatUserMessageIsCopyable(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	sh := New(svc)
	sh.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}, nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	ask(t, sh, tt, titleQuery)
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
	checkClean(t, tt)
}
