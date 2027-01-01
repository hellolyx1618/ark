package chat

import (
	"math"
	"strings"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func newProcessTestTurn() *Turn {
	turn := NewTurn("t1", "问题")
	turn.Final.Set("最终回答")

	thinkStep := NewStep("think-1", StepThink, "思考")
	think := NewActivity("think-act-1", "Think")
	think.Detail.Set("先想一想")
	think.Status.Set(ActivityCompleted)
	thinkStep.Activities.Set([]*ActivityState{think})

	messageStep := NewStep("msg-1", StepMessage, "")
	messageStep.Message.Set("先查一下")

	toolsStep := NewStep("tools-1", StepTools, "执行过程")
	tool := NewActivity("call-1", "query_photos_by_content")
	tool.Name = "照片检索"
	tool.Result.Set(`{"result":[{"id":1}]}`)
	tool.Status.Set(ActivityCompleted)
	toolsStep.Activities.Set([]*ActivityState{tool})

	turn.Steps.Set([]*StepState{thinkStep, messageStep, toolsStep})
	return turn
}

func TestThinkActivityUsesShortTitle(t *testing.T) {
	turn := NewTurn("t1", "问题")
	thinkActivity(turn, newTurnRuntime(turn), "msg-1")
	steps := turn.Steps.Peek()
	if len(steps) != 1 || steps[0].Kind != StepThink {
		t.Fatalf("应创建一个思考步骤，实际 %+v", steps)
	}
	if got := steps[0].Title.Peek(); got != "思考" {
		t.Fatalf("思考步骤标题 = %q，期望 %q", got, "思考")
	}
}

func TestProcessSummaryIncludesCountsAndElapsed(t *testing.T) {
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Status.Set(TurnRunning)
	if got, want := processSummary(turn, turn.Started.Add(12*time.Second)),
		"处理过程 · 进行中 · 思考 1 次 · 工具 1 步 · 已用 12 秒"; got != want {
		t.Errorf("running summary = %q, want %q", got, want)
	}

	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	if got, want := processSummary(turn, turn.Started.Add(time.Minute)),
		"处理过程 · 思考 1 次 · 工具 1 步 · 用时 18 秒"; got != want {
		t.Errorf("finished summary = %q, want %q", got, want)
	}
}

func TestFormatElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                     "<1 秒",
		18 * time.Second:                      "18 秒",
		65 * time.Second:                      "1 分 05 秒",
		3660 * time.Second:                    "1 小时 1 分",
		2*time.Hour + 3*time.Minute:           "2 小时 3 分",
		59*time.Second + 900*time.Millisecond: "59 秒",
	} {
		if got := formatElapsed(d); got != want {
			t.Errorf("formatElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestProcessStaysOpenWhileRunningAndCollapsesAfterCompletion(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	turn := newProcessTestTurn()
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("处理过程") || !tt.HasText("进行中") {
		t.Fatalf("生成中应显示一个展开的处理过程入口，当前文本：%v", tt.Texts())
	}
	if !tt.HasText("先查一下") || !tt.HasText("照片检索") {
		t.Fatal("生成中应显示已完成的中间说明和工具步骤")
	}

	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	tt.Frame()

	if !tt.HasText("用时 18 秒") {
		t.Fatalf("完成后摘要应显示用时，当前文本：%v", tt.Texts())
	}
	if tt.HasText("先查一下") || tt.HasText("照片检索") {
		t.Fatal("完成后处理过程默认应收起")
	}
	if !tt.HasText("最终回答") {
		t.Fatal("最终回答不应随过程收起")
	}

	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("点击处理过程：%v", err)
	}
	tt.Frame()
	if !tt.HasText("先查一下") || !tt.HasText("照片检索") {
		t.Fatal("展开后应能看到已完成的中间说明和工具步骤")
	}
	if !tt.HasExactText("思考") {
		t.Fatalf("思考步骤应使用新的标题“思考”，当前文本：%v", tt.Texts())
	}
	if tt.HasText("执行过程") {
		t.Fatal("不应再出现独立的顶层“执行过程”入口")
	}
	uitest.CheckClean(t, tt)
}

// 流式文本收进处理过程时使用处理过程字号，高度只随字号小幅变化，
// 位置不应大幅跳动。
func TestStreamingTextFlushKeepsHeight(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	sess.Turns.Set([]*Turn{turn})
	applyTurnEvent(turn, rt, aguiev.NewRunStartedEvent("s1", "r1"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageStartEvent("reason-1", "assistant"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageContentEvent("reason-1", "想一下"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageEndEvent("reason-1"))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "阶段1：查看当前会话目录"))

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	// 正文流式显示，逐帧推进直到文字出现。
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("阶段1：查看当前会话目录") })
	before, ok := tt.Find("阶段1：查看当前会话目录")
	if !ok {
		t.Fatalf("找不到流式文本，当前文本：%v", tt.Texts())
	}
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", "list_directory"))
	tt.Frame()
	after, ok := tt.Find("阶段1：查看当前会话目录")
	if !ok {
		t.Fatalf("文本收进处理过程后应仍可见，当前文本：%v", tt.Texts())
	}
	if math.Abs(float64(after.H-before.H)) > 4.5 {
		t.Fatalf("收进处理过程前后文本高度变化过大：%v -> %v", before.H, after.H)
	}
	// 收进处理过程后整体左移一个面板缩进（边框 1 + 内边距 12），宽度同步变化。
	if math.Abs(float64(after.W-before.W)) > 16 {
		t.Fatalf("收进处理过程前后文本宽度变化过大：%v -> %v", before.W, after.W)
	}
	if math.Abs(float64(after.Y-before.Y)) > 20 {
		t.Fatalf("收进处理过程前后文本位置不应大幅跳动：%v -> %v", before.Y, after.Y)
	}
	uitest.CheckClean(t, tt)
}

// 工具之间的模型说明用正文色显示，与弱化的「思考」内容区分开。
func TestProcessMessageUsesBodyTextColor(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			m := NewModel(Deps{Paths: testPaths(t)})
			turn := newProcessTestTurn()
			turn.Started = time.Unix(1_700_000_000, 0)
			turn.Ended = turn.Started.Add(18 * time.Second)
			turn.Status.Set(TurnCompleted)
			m.Current().Turns.Set([]*Turn{turn})

			tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{Dark: dark})
			defer tt.Close()
			tt.Frame()
			if err := tt.Click("处理过程"); err != nil {
				t.Fatalf("展开处理过程：%v", err)
			}
			tt.Frame()

			msg, ok := tt.Find("先查一下")
			if !ok {
				t.Fatalf("找不到中间说明，当前文本：%v", tt.Texts())
			}
			want := uitest.RGBOf(uikit.Theme(dark).Text, dark)
			img := tt.Image()
			found := false
			for y := int(msg.Y); y < int(msg.Y+msg.H) && !found; y++ {
				for x := int(msg.X); x < int(msg.X+msg.W); x++ {
					if nearChatRGB(uitest.ColorAt(img, x, y), want) {
						found = true
						break
					}
				}
			}
			if !found {
				t.Fatalf("中间说明应使用正文色 %v", want)
			}
			uitest.CheckClean(t, tt)
		})
	}
}

func TestThinkingRowRevealsChevronOnHover(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("思考图标") || tt.HasExactText("展开思考图标") {
		t.Fatalf("未悬浮时只显示思考图标、不显示下拉箭头，当前文本：%v", tt.Texts())
	}

	if err := tt.Hover("思考"); err != nil {
		t.Fatalf("悬浮思考行：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("展开思考图标") {
		t.Fatalf("悬浮思考行后才显示下拉箭头，当前文本：%v", tt.Texts())
	}

	tt.MoveTo(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if !tt.HasExactText("思考图标") || tt.HasExactText("展开思考图标") {
		t.Fatalf("移开指针后应恢复思考图标，当前文本：%v", tt.Texts())
	}

	if err := tt.Hover("思考"); err != nil {
		t.Fatalf("再次悬浮思考行：%v", err)
	}
	tt.Frame()
	if err := tt.Click("思考"); err != nil {
		t.Fatalf("展开思考：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("收起思考图标") || !tt.HasText("先想一想") {
		t.Fatalf("展开后应显示思考内容和收起箭头，当前文本：%v", tt.Texts())
	}

	if err := tt.Click("思考"); err != nil {
		t.Fatalf("收起思考：%v", err)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if !tt.HasExactText("思考图标") || tt.HasExactText("展开思考图标") {
		t.Fatalf("折叠后移开指针应自动恢复思考图标，当前文本：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestThinkingRowOpensWhileRunning(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Status.Set(TurnRunning)
	think := turn.Steps.Peek()[0].Activities.Peek()[0]
	think.Status.Set(ActivityRunning)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasText("先想一想") {
		t.Fatalf("思考行应默认折叠，不应自动展开，当前文本：%v", tt.Texts())
	}
	if err := tt.Click("思考"); err != nil {
		t.Fatalf("展开思考：%v", err)
	}
	tt.Frame()
	if !tt.HasText("先想一想") {
		t.Fatal("思考进行中应允许展开查看内容")
	}
	if !tt.HasExactText("收起思考图标") {
		t.Fatalf("正在输出的思考应显示已展开状态，当前文本：%v", tt.Texts())
	}
	think.Detail.Set("先想一想，然后更新")
	tt.Frame()
	if !tt.HasText("先想一想，然后更新") {
		t.Fatal("思考展开后应继续显示后续流式输出")
	}
	uitest.CheckClean(t, tt)
}

func TestThinkingDetailShowsMarkdownAsPlainText(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	think := turn.Steps.Peek()[0].Activities.Peek()[0]
	think.Detail.Set("## 计划\n**重点**：先检索")
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()
	if err := tt.Click("思考"); err != nil {
		t.Fatalf("展开思考：%v", err)
	}
	tt.Frame()

	if !tt.HasText("## 计划") || !tt.HasText("**重点**") {
		t.Fatalf("思考内容应按纯文本显示 Markdown 源码，当前文本：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestActivityRowsShowActionFileNameAndOutcome(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := NewTurn("t1", "帮我改一下笔记")
	read := NewActivity("read-1", "read_file")
	read.Name = "读文件"
	read.Args.Set(`{"path":"/Users/example/MyArk/2026-12-21-notes.md"}`)
	read.Result.Set(`{"path":"/Users/example/MyArk/2026-12-21-notes.md","content":"abc","start_line":1,"end_line":1,"total_lines":1,"size":3,"total_size":3}`)
	read.Status.Set(ActivityCompleted)
	edit := NewActivity("edit-1", "edit_file")
	edit.Name = "编辑文件"
	edit.Args.Set(`{"path":"/Users/example/MyArk/2026-12-21-notes.md"}`)
	edit.Result.Set(`{"path":"/Users/example/MyArk/2026-12-21-notes.md","replacements":1,"size":8}`)
	edit.Status.Set(ActivityCompleted)
	toolsStep := NewStep("tools-1", StepTools, "执行过程")
	toolsStep.Activities.Set([]*ActivityState{read, edit})
	turn.Steps.Set([]*StepState{toolsStep})
	turn.Final.Set("已经改好了。")
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()

	for _, want := range []string{
		"读文件图标",
		"读文件",
		"2026-12-21-notes.md",
		"已读取 L1 / 共 1 行 · 3 字节",
		"编辑文件图标",
		"编辑文件",
		"已编辑 1 处",
	} {
		if !tt.HasExactText(want) {
			t.Fatalf("工具行应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasText("/Users/example/MyArk") {
		t.Fatalf("工具行不应再被完整路径占满，当前文本：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestActivityIconsAreDistinctByTool(t *testing.T) {
	cases := []struct {
		action, label string
	}{
		{"query_photos_by_content", "照片检索图标"},
		{"query_photos_by_time", "按时间查照片图标"},
		{"query_photos_by_people", "按人物找照片图标"},
		{"query_photos_by_place", "按地点找照片图标"},
		{"read_file", "读文件图标"},
		{"edit_file", "编辑文件图标"},
		{"write_file", "写文件图标"},
		{"list_directory", "目录图标"},
		{"glob", "文件检索图标"},
		{"grep", "内容检索图标"},
		{"generate_image", "生成图片图标"},
		{"create_import_task", "创建导入任务图标"},
		{"get_import_task", "查询导入任务图标"},
		{"list_import_tasks", "导入任务列表图标"},
		{"cancel_import_task", "取消导入任务图标"},
		{"retry_import_task", "重试导入任务图标"},
		{"run_command", "命令图标"},
	}
	seen := make(map[*ui.SVG]string, len(cases))
	for _, tc := range cases {
		icon, label := activityIcon(ActivityCompleted, tc.action)
		if label != tc.label {
			t.Errorf("%s 的图标说明 = %q，期望 %q", tc.action, label, tc.label)
		}
		if previous, exists := seen[icon]; exists {
			t.Errorf("%s 和 %s 使用了相同图标", tc.action, previous)
		}
		seen[icon] = tc.action
	}
	if icon, _ := activityIcon(ActivityFailed, "read_file"); icon != icons.FileText() {
		t.Error("失败状态仍应显示工具图标，由行内的“出错了”标志说明失败")
	}
}

// selectAndCopyText 拖过整段文字，再用 Cmd+C 复制出选区。
func selectAndCopyText(t *testing.T, tt *ui.Tester, text string) string {
	t.Helper()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("找不到文字 %q，当前文本：%v", text, tt.Texts())
	}
	tt.Drag(ui.Point{X: r.X + 1, Y: r.Y + r.H/2}, ui.Point{X: r.X + r.W - 1, Y: r.Y + r.H/2})
	tt.Frame()
	tt.SetClipboard("")
	tt.Key(ui.Cmd, ui.KeyC)
	return tt.Clipboard()
}

func TestProcessSummaryTextCanBeSelectedAndCopied(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	summary := processSummary(turn, turn.Ended)
	if got := selectAndCopyText(t, tt, summary); got != summary {
		t.Fatalf("复制处理过程摘要 = %q，期望 %q", got, summary)
	}
	if tt.HasText("照片检索") {
		t.Fatal("拖选摘要不应被当成点击，把处理过程展开")
	}
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("拖选后点击处理过程：%v", err)
	}
	tt.Frame()
	if !tt.HasText("照片检索") {
		t.Fatal("拖选摘要后仍应能点击展开处理过程")
	}
	uitest.CheckClean(t, tt)
}

func TestProcessStepTextCanBeSelectedAndCopied(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()

	for _, want := range []string{"照片检索", "找到 1 张照片", "思考"} {
		if got := selectAndCopyText(t, tt, want); got != want {
			t.Errorf("复制处理过程里的 %q = %q", want, got)
		}
	}
	if !tt.HasText("照片检索") || !tt.HasText("找到 1 张照片") {
		t.Fatal("拖选文字不应把处理过程收起")
	}
	if tt.HasText("先想一想") {
		t.Fatal("拖选“思考”不应把它展开")
	}

	// 拖选后焦点在文字上，回车或空格仍要像点击入口一样切换。
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("先想一想") {
		t.Fatal("拖选“思考”后按回车应展开思考内容")
	}
	if got := selectAndCopyText(t, tt, "思考"); got != "思考" {
		t.Fatalf("展开思考后再次拖选 = %q", got)
	}
	if err := tt.Click("思考"); err != nil {
		t.Fatalf("拖选后点击思考：%v", err)
	}
	tt.Frame()
	if tt.HasText("先想一想") {
		t.Fatal("拖选后点击“思考”仍应把它收起")
	}
	uitest.CheckClean(t, tt)
}

// runningProcessSummary 返回当前帧里带用时的处理过程摘要。
func runningProcessSummary(tt *ui.Tester) string {
	for _, text := range tt.Texts() {
		if strings.Contains(text, "处理过程 · ") && strings.Contains(text, "已用 ") {
			return text
		}
	}
	return ""
}

func TestRunningProcessSummarySelectionSurvivesClockTick(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := newProcessTestTurn()
	turn.Started = base.Add(-12 * time.Second)
	turn.Status.Set(TurnRunning)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{Now: base})
	defer tt.Close()
	tt.Frame()

	summary := runningProcessSummary(tt)
	if summary == "" {
		t.Fatalf("生成中没有带用时的处理过程摘要：%v", tt.Texts())
	}
	if got := selectAndCopyText(t, tt, summary); got != summary {
		t.Fatalf("复制进行中的处理过程摘要 = %q，期望 %q", got, summary)
	}

	// 摘要每秒都会刷新用时，正在拖选的文字不能因此被清掉。
	tt.Advance(2 * time.Second)
	tt.Frame()
	tt.SetClipboard("")
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); got != summary {
		t.Fatalf("选区在计时刷新后丢失：复制到 %q，期望 %q", got, summary)
	}

	// 焦点离开选区后，摘要要恢复计时，不能一直停住。
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if got := runningProcessSummary(tt); got == "" || got == summary {
		t.Fatalf("焦点离开选区后摘要没有继续计时：%q", got)
	}
	uitest.CheckClean(t, tt)
}
