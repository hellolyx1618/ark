package agent

import (
	"context"
	"os"
	"strings"
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/store"
)

// realSettingsStore 从本机 Ark 数据库读出模型 settings，复制到内存库供真实模型测试使用。
// 密钥只在测试进程内流转，不写进代码或测试输出。
func realSettingsStore(t *testing.T) *store.Store {
	t.Helper()
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	real, err := store.InitWithWorkspaceRoot(paths.DBFile(), paths.WorkspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()

	tmp, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmp.Close() })

	ctx := context.Background()
	conns, err := real.Connections.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, conn := range conns {
		if err := tmp.Connections.Upsert(ctx, conn); err != nil {
			t.Fatal(err)
		}
	}
	active, err := real.Connections.ActiveID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if active != "" {
		if err := tmp.Connections.SetActiveID(ctx, active); err != nil {
			t.Fatal(err)
		}
	}
	return tmp
}

// TestRealLLMStream 手动用真实模型跑新的事件流链路（Run）：
//
//	ARK_LLM_SMOKE=1 go test ./internal/agent -run TestRealLLMStream -v
//
// 验证：首事件是 RUN_STARTED、末事件是 RUN_FINISHED、整条序列符合 AG-UI 校验、
// 正文非空，且 ADK 会话里能查到用户提问与助手回答。
func TestRealLLMStream(t *testing.T) {
	if os.Getenv("ARK_LLM_SMOKE") != "1" {
		t.Skip("设置 ARK_LLM_SMOKE=1 后才运行真实模型 smoke test")
	}
	ctx := context.Background()
	st := realSettingsStore(t)
	r := NewRunner(newTestService(t, st, nil).runnerDeps(llm.NewRegistry(), nil))
	sessionID, err := r.createSession(ctx, "流式事件测试")
	if err != nil {
		t.Fatal(err)
	}
	const prompt = "写一个笔记吧，我今天学习了 agent 开发了，集成了记忆与上下文组装 很有收获；今天天气很冷。写完笔记后，你可以看看我上周今天干了啥，如果找到了话，再总结一下 补充到笔记中。如果找不到照片，可以在笔记里补充一句话，没有找到上周的照片。"
	var got []aguiev.Event
	var reply strings.Builder
	in := TextInput(prompt)
	in.SessionID = sessionID
	for ev, err := range r.Run(ctx, in) {
		if err != nil {
			t.Fatalf("Run 失败：%v", err)
		}
		if ev == nil {
			t.Fatal("Run 产出了 nil 事件")
		}
		got = append(got, ev)
		raw, jerr := ev.ToJSON()
		if jerr != nil {
			t.Fatalf("序列化第 %d 条事件失败：%v", len(got), jerr)
		}
		t.Logf("#%02d %s", len(got), raw)
		if content, ok := ev.(*aguiev.TextMessageContentEvent); ok {
			reply.WriteString(content.Delta)
		}
	}
	if len(got) == 0 {
		t.Fatal("Stream 没有产出任何事件")
	}
	types := make([]aguiev.EventType, len(got))
	for i, ev := range got {
		types[i] = ev.Type()
	}
	t.Logf("事件序列（%d 条）：%v", len(got), types)

	start, ok := got[0].(*aguiev.RunStartedEvent)
	if !ok {
		t.Fatalf("首事件应为 RUN_STARTED，实际 %s", got[0].Type())
	}
	if start.ThreadID() != sessionID {
		t.Fatalf("RUN_STARTED.threadId = %q，期望 %q", start.ThreadID(), sessionID)
	}
	if start.RunID() == "" {
		t.Fatal("RUN_STARTED.runId 不应为空")
	}
	if err := aguiev.ValidateSequence(got); err != nil {
		t.Fatalf("事件序列不符合 AG-UI 规范：%v", err)
	}
	last := got[len(got)-1]
	if runErr, ok := last.(*aguiev.RunErrorEvent); ok {
		t.Fatalf("真实模型返回 RUN_ERROR：%s", runErr.Message)
	}
	if last.Type() != aguiev.EventTypeRunFinished {
		t.Fatalf("末事件应为 RUN_FINISHED，实际 %s", last.Type())
	}
	terminal := 0
	for _, ev := range got {
		if ev.Type() == aguiev.EventTypeRunFinished || ev.Type() == aguiev.EventTypeRunError {
			terminal++
		}
	}
	if terminal != 1 {
		t.Fatalf("终态事件应恰有 1 个，实际 %d 个", terminal)
	}
	if strings.TrimSpace(reply.String()) == "" {
		t.Fatal("模型没有返回正文")
	}
	t.Logf("真实模型回复：%q", reply.String())

	evs, err := r.conversations.SessionEvents(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, ev := range evs {
		if ev.Content == nil {
			continue
		}
		var b strings.Builder
		for _, part := range ev.Content.Parts {
			if part != nil && !part.Thought {
				b.WriteString(part.Text)
			}
		}
		if strings.TrimSpace(b.String()) != "" {
			texts = append(texts, b.String())
		}
	}
	if len(texts) < 2 {
		t.Fatalf("会话里应有用户提问与助手回答，实际 %d 条正文", len(texts))
	}
	if strings.TrimSpace(texts[0]) != prompt {
		t.Fatalf("第一条应为用户提问，实际 %q", texts[0])
	}
	assistant := texts[len(texts)-1]
	if strings.TrimSpace(assistant) == "" {
		t.Fatalf("最后一条应为助手回答，实际 %q", assistant)
	}
	t.Logf("持久化助手回答：%q", assistant)
}
