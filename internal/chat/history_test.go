package chat

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/service"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
	"ark/internal/uitest"
)

func TestChatHistorySurvivesRestart(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))

	m1 := newTestModel(svc, nil)
	m1.SetRunner(agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}))
	tt1 := ui.NewTesterWith(mount(m1), 1180, 760, ui.TesterOptions{})
	ask(t, m1, tt1, titleQuery)
	uitest.WaitUntil(t, tt1, func() bool {
		return m1.Threads.Peek()[0].Title == "LLM 摘要标题"
	})
	first := m1.Threads.Peek()[0]
	if !first.Msgs.Peek()[0].User {
		t.Fatal("第一条消息应是用户提问")
	}
	if first.ID == "" {
		t.Fatal("首问后会话应拿到 ADK 生成的 ID")
	}
	tt1.Close()

	m2 := newTestModel(svc, nil)
	tt2 := ui.NewTesterWith(mount(m2), 1180, 760, ui.TesterOptions{})
	defer tt2.Close()
	tt2.Frame()

	convs := m2.Threads.Peek()
	if len(convs) != 1 {
		t.Fatalf("重启后应恢复 1 个会话，实际 %d", len(convs))
	}
	if convs[0].Title != "LLM 摘要标题" {
		t.Fatalf("会话标题应是 LLM 摘要，实际 %q", convs[0].Title)
	}
	if convs[0].ID != first.ID {
		t.Fatalf("重启后应保留 ADK 会话 ID：得到 %q，应为 %q", convs[0].ID, first.ID)
	}
	msgs := convs[0].Msgs.Peek()
	if len(msgs) != 2 || !msgs[0].User || msgs[1].User {
		t.Fatalf("重启后应恢复一问一答：%+v", msgs)
	}
	if msgs[0].Prompt != titleQuery || messageText(msgs[1]) != "你好" {
		t.Fatalf("恢复的消息内容不对：%q / %q", msgs[0].Prompt, messageText(msgs[1]))
	}
	if !tt2.HasText(titleQuery) {
		t.Error("重启后侧栏或消息流应显示恢复的会话")
	}
	uitest.CheckClean(t, tt2)
}

func TestDisplayNameFromQuery(t *testing.T) {
	if got := agent.DisplayNameFromQuery("  你好  "); got != "你好" {
		t.Fatalf("短问句应直接用原句作为标题，实际 %q", got)
	}
	want := string([]rune(titleQuery)[:17]) + "..."
	if got := agent.DisplayNameFromQuery(titleQuery); got != want {
		t.Fatalf("长问句兜底标题应为 %q，实际 %q", want, got)
	}
}

func TestDeleteConversationRemovesStoredSession(t *testing.T) {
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
	uitest.WaitUntil(t, tt, func() bool {
		return m.Threads.Peek()[0].Title == "LLM 摘要标题"
	})
	ctx := context.Background()
	stored, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("删除前应有 1 个会话，实际 %d", len(stored))
	}
	id := stored[0].ID

	openThreadMenu(t, tt, "LLM 摘要标题")
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		convs := m.Threads.Peek()
		return len(convs) == 1 && convs[0].ID == draftThreadID && convs[0].Title == "新对话"
	})
	stored, err = st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 0 {
		t.Fatalf("删除后数据库不应还有会话：%+v", stored)
	}
	msgs, err := st.RecentMessages(ctx, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("删除后不应还有消息：%+v", msgs)
	}
	uitest.CheckClean(t, tt)
}

func TestDeleteNonActiveConversationKeepsSelection(t *testing.T) {
	m := newTestModel(nil, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	before := m.Threads.Peek()
	if len(before) < 2 {
		t.Fatalf("示例会话应至少有两个，实际 %d", len(before))
	}
	active := m.Thread.Peek()
	target := before[1]
	openThreadMenu(t, tt, target.Title)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(m.Threads.Peek()) == len(before)-1 })
	for _, conv := range m.Threads.Peek() {
		if conv.ID == target.ID {
			t.Fatalf("被删除的会话仍在侧栏：%+v", conv)
		}
	}
	if got := m.Thread.Peek(); got != active {
		t.Fatalf("删除非当前会话不应改变选中项：得到 %q，应为 %q", got, active)
	}
	uitest.CheckClean(t, tt)
}

func TestRecentConversationListCollapses(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	ctx := context.Background()
	total := collapsedThreadLimit + 2
	for i := 0; i < total; i++ {
		if err := st.EnsureConversation(ctx, fmt.Sprintf("conv-%d", i), fmt.Sprintf("会话 %d", i)); err != nil {
			t.Fatal(err)
		}
	}

	m := newTestModel(svc, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if got := len(m.VisibleThreads.Get()); got != collapsedThreadLimit {
		t.Fatalf("折叠时应显示 %d 条，实际 %d", collapsedThreadLimit, got)
	}
	if !tt.HasText("查看更多 (2)") {
		t.Error("折叠时应显示“查看更多 (2)”")
	}
	if !tt.HasText("⌄") {
		t.Error("折叠时应显示向下展开提示")
	}
	if tt.HasText("旧一些") {
		t.Error("不应再显示“旧一些”入口")
	}

	if err := tt.Click("切换会话列表"); err != nil {
		t.Fatal(err)
	}
	if got := len(m.VisibleThreads.Get()); got != total {
		t.Fatalf("展开后应显示 %d 条，实际 %d", total, got)
	}
	if !tt.HasText("收起") {
		t.Error("展开时应显示“收起”")
	}
	if !tt.HasText("⌃") {
		t.Error("展开时应显示向上收起提示")
	}
	toggleText, ok := tt.Find("收起")
	if !ok {
		t.Fatal("找不到“收起”文字")
	}
	rowText, ok := tt.Find("会话 1")
	if !ok {
		t.Fatal("找不到会话标题文字")
	}
	if diff := toggleText.X - rowText.X; diff > 0.5 || diff < -0.5 {
		t.Fatalf("折叠入口应与会话标题左对齐，X 差为 %.2f", diff)
	}

	if err := tt.Click("切换会话列表"); err != nil {
		t.Fatal(err)
	}
	if got := len(m.VisibleThreads.Get()); got != collapsedThreadLimit {
		t.Fatalf("收起后应显示 %d 条，实际 %d", collapsedThreadLimit, got)
	}
	uitest.CheckClean(t, tt)
}

func TestConversationRenameFromMenuPersists(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	ctx := context.Background()
	if err := st.EnsureConversation(ctx, "conv-rename", "旧标题"); err != nil {
		t.Fatal(err)
	}

	m := newTestModel(svc, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	openThreadMenu(t, tt, "旧标题")
	if !tt.HasText("重命名") || !tt.HasText("删除") {
		t.Fatal("会话菜单应同时显示“重命名”和“删除”")
	}
	if tt.HasText("删除会话：旧标题") {
		t.Fatal("会话行不应再显示常驻的删除按钮")
	}
	if err := tt.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	if got := m.RenamingThreadID.Peek(); got != "conv-rename" {
		t.Fatalf("点击重命名后应进入内联编辑，得到 %q", got)
	}
	if err := tt.Focus("重命名会话"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("新标题")
	tt.Key(0, ui.KeyEnter)
	uitest.WaitUntil(t, tt, func() bool {
		convs := m.Threads.Peek()
		return len(convs) == 1 && convs[0].Title == "新标题" && m.RenamingThreadID.Peek() == ""
	})
	if !tt.HasText("新标题") {
		t.Error("重命名后侧栏应显示新标题")
	}
	stored, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Title != "新标题" {
		t.Fatalf("重命名应写入数据库：%+v", stored)
	}
	uitest.CheckClean(t, tt)
}

func TestConversationRenameCancelKeepsTitle(t *testing.T) {
	m := newTestModel(nil, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	target := m.Threads.Peek()[1]
	cases := []struct {
		name   string
		cancel func(t *testing.T)
	}{
		{
			name: "Escape",
			cancel: func(t *testing.T) {
				t.Helper()
				tt.Key(0, ui.KeyEscape)
			},
		},
		{
			name: "按钮",
			cancel: func(t *testing.T) {
				t.Helper()
				if err := tt.Click("取消重命名"); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			openThreadMenu(t, tt, target.Title)
			if err := tt.Click("重命名"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Focus("重命名会话"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("不要保存")
			tc.cancel(t)
			if got := m.RenamingThreadID.Peek(); got != "" {
				t.Fatalf("取消后不应仍处于重命名状态，得到 %q", got)
			}
			if got := m.Threads.Peek()[1].Title; got != target.Title {
				t.Fatalf("取消后标题应保持不变：得到 %q，应为 %q", got, target.Title)
			}
			if !tt.HasText(target.Title) {
				t.Error("取消后侧栏应继续显示原标题")
			}
		})
	}
	uitest.CheckClean(t, tt)
}

func TestDraftConversationHasNoRename(t *testing.T) {
	m := newTestModel(nil, nil)
	m.startNewChat()
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if got := m.Threads.Peek()[0].ID; got != draftThreadID {
		t.Fatalf("首行应是草稿会话，得到 %q", got)
	}
	openThreadMenu(t, tt, "新对话")
	if tt.HasText("重命名") {
		t.Error("草稿会话的菜单不应提供重命名")
	}
	if !tt.HasText("删除") {
		t.Error("草稿会话的菜单仍应提供删除")
	}
	m.beginThreadRename(draftThreadID, "新对话")
	if got := m.RenamingThreadID.Peek(); got != "" {
		t.Fatalf("草稿会话不应进入重命名状态，得到 %q", got)
	}
	if tt.HasText("重命名会话") {
		t.Error("草稿会话不应显示重命名输入框")
	}
	uitest.CheckClean(t, tt)
}

func TestConversationTitlesLeftAligned(t *testing.T) {
	m := newTestModel(nil, nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	shortTitle, ok := tt.Find("妈妈的合照")
	if !ok {
		t.Fatal("找不到短标题")
	}
	longTitle, ok := tt.Find("旧电脑里的照片")
	if !ok {
		t.Fatal("找不到长标题")
	}
	if diff := longTitle.X - shortTitle.X; diff > 0.5 || diff < -0.5 {
		t.Fatalf("会话标题应左对齐，X 差为 %.2f：短标题 %.2f，长标题 %.2f", diff, shortTitle.X, longTitle.X)
	}
	uitest.CheckClean(t, tt)
}

func TestConversationStepsRestoreOnStartupAndReopen(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := app.NewService(st, (&sidecartest.Fake{}).Start(t))
	ctx := context.Background()

	makeConversation := func(title, answer string) (string, string) {
		t.Helper()
		created, err := st.SessionService().Create(ctx, &session.CreateRequest{
			AppName: store.AgentAppName, UserID: store.AgentUserID,
		})
		if err != nil {
			t.Fatal(err)
		}
		id := created.Session.ID()
		if err := svc.RenameConversation(ctx, id, title); err != nil {
			t.Fatal(err)
		}
		invocationID := "inv-" + title
		call := &session.Event{
			InvocationID: invocationID,
			Timestamp:    time.Unix(1000, 0),
			Content: &genai.Content{Parts: []*genai.Part{
				{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "search_photos", Args: map[string]any{"query": answer}}},
			}},
		}
		response := &session.Event{
			InvocationID: invocationID,
			Timestamp:    time.Unix(1001, 0),
			Content: &genai.Content{Parts: []*genai.Part{
				{FunctionResponse: &genai.FunctionResponse{
					ID: "c1", Name: "search_photos",
					Response: map[string]any{"result": []any{
						map[string]any{"id": float64(7), "caption": answer, "originPath": "/photos/a.jpg"},
					}},
				}},
			}},
		}
		msg := &session.Event{
			InvocationID: invocationID,
			Timestamp:    time.Unix(1002, 0),
			Content:      genai.NewContentFromText(answer, genai.RoleModel),
			ModelVersion: "history-model",
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 30, CandidatesTokenCount: 12, TotalTokenCount: 42,
			},
		}
		for _, ev := range []*session.Event{call, response, msg} {
			if err := st.SessionService().AppendEvent(ctx, created.Session, ev); err != nil {
				t.Fatal(err)
			}
		}
		return id, msg.ID
	}

	answerByID := map[string]string{}
	textByID := map[string]string{}
	titleByID := map[string]string{}
	idA, answerA := makeConversation("甲会话", "甲的回答")
	answerByID[idA], textByID[idA], titleByID[idA] = answerA, "甲的回答", "甲会话"
	idB, answerB := makeConversation("乙会话", "乙的回答")
	answerByID[idB], textByID[idB], titleByID[idB] = answerB, "乙的回答", "乙会话"

	m := newTestModel(svc, nil)
	loaded := func(convID string) bool {
		for _, conv := range m.Threads.Peek() {
			if conv.ID != convID {
				continue
			}
			for _, m := range conv.Msgs.Peek() {
				cards := historyToolCards(m)
				if m.ID == answerByID[convID] && len(m.Parts.Peek()) == 2 &&
					messageText(m) == textByID[convID] && len(cards) == 1 && cards[0].Status == "ok" &&
					len(stepEvidenceAll(m)) == 1 && len(m.Usage.Peek()) == 0 {
					return true
				}
			}
		}
		return false
	}

	initialID := m.initialThreadID
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	uitest.WaitUntil(t, tt, func() bool { return loaded(initialID) })

	targetID := idA
	if initialID == idA {
		targetID = idB
	}
	if err := tt.Click(titleByID[targetID]); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return m.Thread.Peek() == targetID && loaded(targetID)
	})

	// 再次点击当前会话也要恢复：先清空已加载的过程数据，再点同一个会话。
	for _, m := range m.Current().Msgs.Peek() {
		if m.ID == answerByID[targetID] {
			m.Parts.Set(nil)
			m.Usage.Set(nil)
		}
	}
	if loaded(targetID) {
		t.Fatal("清理后应先失去历史过程数据")
	}
	if err := tt.Click(titleByID[targetID]); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return m.Thread.Peek() == targetID && loaded(targetID)
	})
	uitest.CheckClean(t, tt)
}

func TestConversationRowClickOutsideTitle(t *testing.T) {
	m := newTestModel(nil, nil)
	convs := m.Threads.Peek()
	target := convs[1]
	m.Thread.Set(convs[0].ID)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	row, ok := tt.Find("会话行：" + target.Title)
	if !ok {
		t.Fatalf("找不到会话行 %q", target.Title)
	}
	menu, ok := tt.Find("会话操作：" + target.Title)
	if !ok {
		t.Fatalf("找不到会话菜单 %q", target.Title)
	}
	if menu.X <= row.X || menu.X >= row.X+row.W {
		t.Fatalf("菜单应在会话行内：行 %.1f..%.1f，菜单左缘 %.1f", row.X, row.X+row.W, menu.X)
	}
	p := ui.Point{X: menu.X - 4, Y: row.Y + row.H/2}
	tt.ClickAt(p)
	if m.Thread.Peek() != target.ID {
		t.Fatalf("点击会话行空白处应切换会话，当前 %q，目标 %q", m.Thread.Peek(), target.ID)
	}

	active := m.Thread.Peek()
	openThreadMenu(t, tt, convs[0].Title)
	if m.Thread.Peek() != active {
		t.Fatalf("打开会话菜单不应切换会话，当前 %q，原为 %q", m.Thread.Peek(), active)
	}
	uitest.CheckClean(t, tt)
}
