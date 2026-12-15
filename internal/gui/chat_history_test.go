package gui

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

func openConversationMenu(t *testing.T, tt *ui.Tester, title string) {
	t.Helper()
	if err := tt.Click("会话操作：" + title); err != nil {
		t.Fatal(err)
	}
}

func TestChatHistorySurvivesRestart(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))

	sh1 := New(svc)
	sh1.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{})
	tt1 := ui.NewTesterWith(mount(sh1), 1180, 760, ui.TesterOptions{})
	ask(t, sh1, tt1, titleQuery)
	waitUntil(t, tt1, func() bool {
		return sh1.Convs.Peek()[0].Title == "LLM 摘要标题"
	})
	first := sh1.Convs.Peek()[0]
	if !first.Msgs.Peek()[0].User {
		t.Fatal("第一条消息应是用户提问")
	}
	if first.ID == "" {
		t.Fatal("首问后会话应拿到 ADK 生成的 ID")
	}
	tt1.Close()

	sh2 := New(svc)
	tt2 := ui.NewTesterWith(mount(sh2), 1180, 760, ui.TesterOptions{})
	defer tt2.Close()
	tt2.Frame()

	convs := sh2.Convs.Peek()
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
	if msgs[0].Text.Peek() != titleQuery || msgs[1].Text.Peek() != "你好" {
		t.Fatalf("恢复的消息内容不对：%q / %q", msgs[0].Text.Peek(), msgs[1].Text.Peek())
	}
	if !tt2.HasText(titleQuery) {
		t.Error("重启后侧栏或消息流应显示恢复的会话")
	}
	checkClean(t, tt2)
}

func TestDisplayNameFromQuery(t *testing.T) {
	if got := displayNameFromQuery("  你好  "); got != "你好" {
		t.Fatalf("短问句应直接用原句作为标题，实际 %q", got)
	}
	want := string([]rune(titleQuery)[:17]) + "..."
	if got := displayNameFromQuery(titleQuery); got != want {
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
	sh := New(svc)
	sh.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{})
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	ask(t, sh, tt, titleQuery)
	waitUntil(t, tt, func() bool {
		return sh.Convs.Peek()[0].Title == "LLM 摘要标题"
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

	openConversationMenu(t, tt, "LLM 摘要标题")
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		convs := sh.Convs.Peek()
		return len(convs) == 1 && convs[0].ID == draftConvID && convs[0].Title == "新对话"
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
	checkClean(t, tt)
}

func TestDeleteNonActiveConversationKeepsSelection(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	before := sh.Convs.Peek()
	if len(before) < 2 {
		t.Fatalf("示例会话应至少有两个，实际 %d", len(before))
	}
	active := sh.Conv.Peek()
	target := before[1]
	openConversationMenu(t, tt, target.Title)
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return len(sh.Convs.Peek()) == len(before)-1 })
	for _, conv := range sh.Convs.Peek() {
		if conv.ID == target.ID {
			t.Fatalf("被删除的会话仍在侧栏：%+v", conv)
		}
	}
	if got := sh.Conv.Peek(); got != active {
		t.Fatalf("删除非当前会话不应改变选中项：得到 %q，应为 %q", got, active)
	}
	checkClean(t, tt)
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
	total := collapsedConversationLimit + 2
	for i := 0; i < total; i++ {
		if err := st.EnsureConversation(ctx, fmt.Sprintf("conv-%d", i), fmt.Sprintf("会话 %d", i)); err != nil {
			t.Fatal(err)
		}
	}

	sh := New(svc)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if got := len(sh.VisibleConvs.Get()); got != collapsedConversationLimit {
		t.Fatalf("折叠时应显示 %d 条，实际 %d", collapsedConversationLimit, got)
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
	if got := len(sh.VisibleConvs.Get()); got != total {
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
	if got := len(sh.VisibleConvs.Get()); got != collapsedConversationLimit {
		t.Fatalf("收起后应显示 %d 条，实际 %d", collapsedConversationLimit, got)
	}
	checkClean(t, tt)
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

	sh := New(svc)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	openConversationMenu(t, tt, "旧标题")
	if !tt.HasText("重命名") || !tt.HasText("删除") {
		t.Fatal("会话菜单应同时显示“重命名”和“删除”")
	}
	if tt.HasText("删除会话：旧标题") {
		t.Fatal("会话行不应再显示常驻的删除按钮")
	}
	if err := tt.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	if got := sh.RenamingConvID.Peek(); got != "conv-rename" {
		t.Fatalf("点击重命名后应进入内联编辑，得到 %q", got)
	}
	if err := tt.Focus("重命名会话"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("新标题")
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, tt, func() bool {
		convs := sh.Convs.Peek()
		return len(convs) == 1 && convs[0].Title == "新标题" && sh.RenamingConvID.Peek() == ""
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
	checkClean(t, tt)
}

func TestConversationRenameCancelKeepsTitle(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	target := sh.Convs.Peek()[1]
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
			openConversationMenu(t, tt, target.Title)
			if err := tt.Click("重命名"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Focus("重命名会话"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("不要保存")
			tc.cancel(t)
			if got := sh.RenamingConvID.Peek(); got != "" {
				t.Fatalf("取消后不应仍处于重命名状态，得到 %q", got)
			}
			if got := sh.Convs.Peek()[1].Title; got != target.Title {
				t.Fatalf("取消后标题应保持不变：得到 %q，应为 %q", got, target.Title)
			}
			if !tt.HasText(target.Title) {
				t.Error("取消后侧栏应继续显示原标题")
			}
		})
	}
	checkClean(t, tt)
}

func TestDraftConversationHasNoRename(t *testing.T) {
	sh := New(nil)
	sh.startNewChat()
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if got := sh.Convs.Peek()[0].ID; got != draftConvID {
		t.Fatalf("首行应是草稿会话，得到 %q", got)
	}
	openConversationMenu(t, tt, "新对话")
	if tt.HasText("重命名") {
		t.Error("草稿会话的菜单不应提供重命名")
	}
	if !tt.HasText("删除") {
		t.Error("草稿会话的菜单仍应提供删除")
	}
	sh.beginConversationRename(draftConvID, "新对话")
	if got := sh.RenamingConvID.Peek(); got != "" {
		t.Fatalf("草稿会话不应进入重命名状态，得到 %q", got)
	}
	if tt.HasText("重命名会话") {
		t.Error("草稿会话不应显示重命名输入框")
	}
	checkClean(t, tt)
}

func TestConversationTitlesLeftAligned(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	checkClean(t, tt)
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
	titleByID := map[string]string{}
	idA, answerA := makeConversation("甲会话", "甲的回答")
	answerByID[idA], titleByID[idA] = answerA, "甲会话"
	idB, answerB := makeConversation("乙会话", "乙的回答")
	answerByID[idB], titleByID[idB] = answerB, "乙会话"

	sh := New(svc)
	loaded := func(convID, answerID string) bool {
		for _, conv := range sh.Convs.Peek() {
			if conv.ID != convID {
				continue
			}
			for _, m := range conv.Msgs.Peek() {
				usage := m.Usage.Peek()
				if m.ID == answerID && len(m.Steps.Peek()) == 1 && m.EvidenceSig.Peek() == 1 &&
					len(m.StepEvidence.Peek()) == 1 && usage.Total == 42 && usage.Model == sh.LLMModel.Peek() {
					return true
				}
			}
		}
		return false
	}

	initialID := sh.initialConvID
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	waitUntil(t, tt, func() bool { return loaded(initialID, answerByID[initialID]) })

	targetID := idA
	if initialID == idA {
		targetID = idB
	}
	if err := tt.Click(titleByID[targetID]); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		return sh.Conv.Peek() == targetID && loaded(targetID, answerByID[targetID])
	})

	// 再次点击当前会话也要恢复：先清空已加载的过程数据，再点同一个会话。
	for _, m := range current(sh).Msgs.Peek() {
		if m.ID == answerByID[targetID] {
			m.Steps.Set(nil)
			m.EvidenceItems.Set(nil)
			m.StepEvidence.Set(nil)
			m.EvidenceSig.Set(0)
		}
	}
	if loaded(targetID, answerByID[targetID]) {
		t.Fatal("清理后应先失去历史过程数据")
	}
	if err := tt.Click(titleByID[targetID]); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		return sh.Conv.Peek() == targetID && loaded(targetID, answerByID[targetID])
	})
	checkClean(t, tt)
}

func TestConversationRowClickOutsideTitle(t *testing.T) {
	sh := New(nil)
	convs := sh.Convs.Peek()
	target := convs[1]
	sh.Conv.Set(convs[0].ID)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	if sh.Conv.Peek() != target.ID {
		t.Fatalf("点击会话行空白处应切换会话，当前 %q，目标 %q", sh.Conv.Peek(), target.ID)
	}

	active := sh.Conv.Peek()
	openConversationMenu(t, tt, convs[0].Title)
	if sh.Conv.Peek() != active {
		t.Fatalf("打开会话菜单不应切换会话，当前 %q，原为 %q", sh.Conv.Peek(), active)
	}
	checkClean(t, tt)
}

// TestApplyTurnSegmentsMergesAdjacentToolPanels 锁住历史恢复的切段规则：
// 工具段之间没有正文隔开就并成同一段，与实时流 appendSegmentStep 一致。
// 同一轮的步骤不该被拆成多个「执行过程」面板。
func TestApplyTurnSegmentsMergesAdjacentToolPanels(t *testing.T) {
	m := Msg{
		Segments: ui.NewSignalFunc([]MsgSegment(nil), sameSegments),
		Body:     newMsgBody(),
	}
	turn := app.TurnSteps{
		InvocationID:   "inv-1",
		AnchorEventIDs: []string{"e1", "e2", "e3"},
		Texts: []app.TurnText{
			{EventID: "e1", Text: "我先查一下相册"},
			{EventID: "e3", Text: "查到了"},
		},
		Steps: []app.AgentStep{
			{ID: "e1#0", EventID: "e1", Name: "search_photos", Status: "ok"},
			{ID: "e2#0", EventID: "e2", Name: "search_photos", Status: "error"},
			{ID: "e3#0", EventID: "e3", Name: "write_file", Status: "ok"},
		},
	}

	applyTurnSegments(m, turn)
	segs := m.Segments.Peek()
	if len(segs) != 4 {
		t.Fatalf("期望 4 段（正文 → 工具 → 正文 → 工具），得到 %d：%+v", len(segs), segs)
	}
	if segs[0].Kind != SegmentText || segs[1].Kind != SegmentSteps ||
		segs[2].Kind != SegmentText || segs[3].Kind != SegmentSteps {
		t.Fatalf("分段顺序不正确：%+v", segs)
	}
	if got := m.Body.text(segs[0].Index); got != "我先查一下相册" {
		t.Fatalf("第一段应是预叙文本，实际 %q", got)
	}
	if got := m.Body.text(segs[2].Index); got != "查到了" {
		t.Fatalf("第三段应是最终回答，实际 %q", got)
	}
	// e1 与 e2 的步骤之间没有正文，应并成同一段。
	merged := m.Body.steps(turn.Steps, segs[1].Index)
	if len(merged) != 2 {
		t.Fatalf("相邻工具段应合并，实际 %d 个步骤", len(merged))
	}
	if got := m.Body.steps(turn.Steps, segs[3].Index); len(got) != 1 {
		t.Fatalf("正文之后的工具段应独立，实际 %d 个步骤", len(got))
	}
}
