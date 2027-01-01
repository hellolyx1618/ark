package chat

import (
	"math"
	"strings"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// withCST 固定测试时区，避免界面上按本地时间显示的参数随 CI 时区变化。
func withCST(t *testing.T) {
	t.Helper()
	old := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = old })
}

func TestToolPrimaryArg(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()

	cases := []struct {
		name, tool, raw, want string
	}{
		{"time range", domain.ToolQueryPhotosByTime, `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`, "2024-01-01 00:00 → 2024-01-31 23:59"},
		{"content", domain.ToolQueryPhotosByContent, `{"query":"海边夕阳","limit":20}`, ""},
		{"people", domain.ToolQueryPhotosByPeople, `{"name":"妈妈"}`, ""},
		{"place", domain.ToolQueryPhotosByPlace, `{"place":"西安","limit":20}`, ""},
		{"read", domain.ToolReadFile, `{"path":"/x/notes.md","offset":20}`, "notes.md"},
		{"list dir", domain.ToolListDirectory, `{}`, ""},
		{"list dir path", domain.ToolListDirectory, `{"path":"/x/docs"}`, "docs"},
		{"glob", domain.ToolGlob, `{"pattern":"*.md"}`, ""},
		{"grep", domain.ToolGrep, `{"pattern":"TODO"}`, ""},
		{"command", domain.ToolRunCommand, `{"command":"git status --short","cwd":"/x"}`, ""},
		{"command description", domain.ToolRunCommand, `{"command":"git status --short","purpose":"查看工作区改动","cwd":"/x"}`, "查看工作区改动"},
		{"command blank description", domain.ToolRunCommand, `{"command":"git status --short","purpose":"  "}`, ""},
		{"command long description", domain.ToolRunCommand, `{"command":"git status --short","purpose":"` + strings.Repeat("说明", 30) + `"}`, strings.Repeat("说明", 19) + "说…"},
		{"image", domain.ToolGenerateImage, `{"prompt":"一只橘猫"}`, ""},
		{"load skill", domain.ToolLoadSkill, `{"name":"weekly-report"}`, ""},
		{"load skill resource", domain.ToolLoadSkillResource, `{"skill_name":"weekly-report","resource_path":"references/template.md"}`, ""},
		{"path fallback", domain.ToolLoadSkillResource, `{"path":"/x/references/template.md"}`, "template.md"},
		{"empty", domain.ToolQueryPhotosByTime, ``, ``},
		{"invalid", domain.ToolQueryPhotosByTime, `{oops`, ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolPrimaryArg(tc.tool, tc.raw); got != tc.want {
				t.Errorf("toolPrimaryArg(%q) = %q, want %q", tc.tool, got, tc.want)
			}
		})
	}
}

func TestMCPToolPrimaryArgUsesDescription(t *testing.T) {
	if got, want := toolPrimaryArg("mcp__github__get_me", `{"purpose":"查看个人信息","include":"email"}`), "查看个人信息"; got != want {
		t.Errorf("MCP 主要参数 = %q，想要 %q", got, want)
	}
	if got := toolPrimaryArg("mcp__github__get_me", `{"include":"email"}`); got != "" {
		t.Errorf("没有 description 时不应显示其他参数：%q", got)
	}
}

func TestStripToolProvenance(t *testing.T) {
	raw := `{"_provenance":{"source":"tool","tool":"list_directory","trust":"untrusted"},"count":2,"id":3994437,"entries":[{"name":"a.md","_provenance":"keep nested"}]}`
	got := stripToolProvenance(raw)
	if strings.Contains(got, `"_provenance":{"source"`) {
		t.Fatalf("顶层来源标注应被移除：%s", got)
	}
	if !strings.Contains(got, `"id":3994437`) || !strings.Contains(got, `"_provenance":"keep nested"`) {
		t.Fatalf("应保留其它字段与嵌套内容：%s", got)
	}
	if plain := `{"count":1}`; stripToolProvenance(plain) != plain {
		t.Fatalf("没有来源标注时应原样返回：%q", stripToolProvenance(plain))
	}
	if bad := "not json"; stripToolProvenance(bad) != bad {
		t.Fatalf("非 JSON 应原样返回：%q", stripToolProvenance(bad))
	}
}

func TestStripToolDisplayArg(t *testing.T) {
	raw := `{"purpose":"在 md 中查 TODO","glob":"*.md","max_results":3,"pattern":"TODO"}`
	got := stripToolDisplayArg(raw)
	if strings.Contains(got, "purpose") {
		t.Fatalf("展示用 purpose 应被移除：%s", got)
	}
	for _, want := range []string{`"glob":"*.md"`, `"max_results":3`, `"pattern":"TODO"`} {
		if !strings.Contains(got, want) {
			t.Errorf("应保留真实入参 %s：%s", want, got)
		}
	}
}

func TestToolDetailHidesDisplayArg(t *testing.T) {
	turn := NewTurn("t1", "查 TODO")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", domain.ToolGrep)
	act.Name = toolDisplayName(domain.ToolGrep)
	act.Args.Set(`{"purpose":"在 md 中查 TODO","glob":"*.md","max_results":3,"pattern":"TODO"}`)
	act.Result.Set(`{"count":0,"path":"/x","_provenance":{"source":"tool","tool":"grep","trust":"untrusted"}}`)
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("按内容检索"); err != nil {
		t.Fatalf("展开工具详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{`"glob": "*.md"`, `"pattern": "TODO"`, `"count": 0`} {
		if !tt.HasText(want) {
			t.Errorf("详情面板里应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasText(`"purpose"`) || tt.HasText(`"_provenance"`) {
		t.Fatalf("详情面板不应显示宿主元数据：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestFormatToolJSON(t *testing.T) {
	if got, want := formatToolJSON(`{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`),
		"{\n  \"start\": \"2024-01-01T00:00:00+08:00\",\n  \"end\": \"2024-01-31T23:59:00+08:00\"\n}"; got != want {
		t.Errorf("formatToolJSON = %q, want %q", got, want)
	}
	if got := formatToolJSON("  "); got != "{}" {
		t.Errorf("空参数应显示 {}，实际 %q", got)
	}
	if got := formatToolJSON("not json"); got != "not json" {
		t.Errorf("不是 JSON 的返回应原样显示，实际 %q", got)
	}
}

func TestToolCallArgsAndResultAreStored(t *testing.T) {
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", domain.ToolQueryPhotosByTime))
	applyTurnEvent(turn, rt, aguiev.NewToolCallArgsEvent("call-1", `{"start":"2024-01-01T00:00:00+08:00",`))
	applyTurnEvent(turn, rt, aguiev.NewToolCallArgsEvent("call-1", `"end":"2024-01-31T23:59:00+08:00"}`))
	act := rt.actByID["call-1"]
	if act == nil {
		t.Fatal("没有按 ToolCallStart 建立活动")
	}
	if got, want := act.Args.Peek(), `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`; got != want {
		t.Fatalf("参数应逐段累加，得到 %q，期望 %q", got, want)
	}
	raw := `{"result":[]}`
	applyTurnEvent(turn, rt, aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", raw))
	if got := act.Result.Peek(); got != raw {
		t.Fatalf("工具结果原文 = %q，期望 %q", got, raw)
	}
	if got := presentToolRow(act.Action, act.Args.Peek(), act.Result.Peek()).Outcome; got != "没有找到照片" {
		t.Fatalf("结果摘要 = %q，期望 %q", got, "没有找到照片")
	}
}

func timePhotoTestTurn(args, result string, status ActivityStatus) *Turn {
	turn := NewTurn("t1", "问题")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", domain.ToolQueryPhotosByTime)
	act.Name = "按时间查照片"
	act.Args.Set(args)
	act.Result.Set(result)
	act.Status.Set(status)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(4 * time.Second)
	turn.Status.Set(TurnCompleted)
	return turn
}

func showToolDetails(t *testing.T, turn *Turn) (*ui.Tester, func()) {
	t.Helper()
	m := NewModel(Deps{Paths: testPaths(t)})
	m.Current().Turns.Set([]*Turn{turn})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	if err := tt.Click("处理过程"); err != nil {
		tt.Close()
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()
	return tt, func() { tt.Close() }
}

func TestTimePhotoToolShowsMainArgAndExpandableJSON(t *testing.T) {
	withCST(t)
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	turn := timePhotoTestTurn(args, `{"result":[],"_provenance":{"source":"tool","tool":"query_photos_by_time","trust":"untrusted"}}`, ActivityCompleted)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()

	if !tt.HasExactText("2024-01-01 00:00 → 2024-01-31 23:59 · 没有找到照片") {
		t.Fatalf("工具行应显示主要参数和结果，当前文本：%v", tt.Texts())
	}
	if tt.HasText(`"start"`) {
		t.Fatal("未展开时不应显示原始 JSON")
	}

	if err := tt.Hover("按时间查照片"); err != nil {
		t.Fatalf("悬浮工具行：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("展开工具详情图标") {
		t.Fatalf("悬浮时应显示展开箭头，当前文本：%v", tt.Texts())
	}
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatalf("展开工具详情：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("收起工具详情图标") || !tt.HasText("工具调用详情") {
		t.Fatal("展开后应显示收起的箭头和详情面板")
	}
	for _, want := range []string{"输入", "输出", `"start": "2024-01-01T00:00:00+08:00"`, `"end": "2024-01-31T23:59:00+08:00"`, `"result": []`} {
		if !tt.HasText(want) {
			t.Errorf("详情面板里应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasText("_provenance") || tt.HasText("untrusted") {
		t.Fatalf("详情面板不应显示宿主来源标注：%v", tt.Texts())
	}
	// 详情里的 JSON 也要能选中复制。
	if err := tt.Click("工具输入"); err != nil {
		t.Fatalf("点击工具输入：%v", err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); !strings.Contains(got, `"start"`) || !strings.Contains(got, `"result"`) {
		t.Fatalf("全选详情面板应能复制输入和输出，复制到 %q", got)
	}

	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatalf("收起工具详情：%v", err)
	}
	tt.Frame()
	if tt.HasText("工具调用详情") {
		t.Fatal("再次点击工具行应把详情收起")
	}
	uitest.CheckClean(t, tt)
}

func TestFailedTimePhotoToolShowsErrorBadgeAndErrorOutput(t *testing.T) {
	withCST(t)
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	raw := `{"error":{"code":"local_model_unavailable","message":"本地模型服务没有运行","hint":"启动本地服务后重试"}}`
	turn := timePhotoTestTurn(args, raw, ActivityFailed)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()

	if !tt.HasExactText("出错了") {
		t.Fatalf("失败的工具行应显示“出错了”，当前文本：%v", tt.Texts())
	}
	if !tt.HasText("2024-01-01 00:00 → 2024-01-31 23:59") {
		t.Fatal("失败时仍应显示主要参数")
	}
	if !tt.HasExactText("按时间查照片图标") {
		t.Fatal("失败时仍应显示工具自己的图标")
	}
	if tt.HasText("本地模型服务没有运行") {
		t.Fatal("未展开时不应把错误原文铺在行内")
	}

	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatalf("展开失败工具详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{`"code": "local_model_unavailable"`, `"message": "本地模型服务没有运行"`, `"hint": "启动本地服务后重试"`} {
		if !tt.HasText(want) {
			t.Errorf("错误输出里应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}

func TestLongToolJSONPanelHeightIsCapped(t *testing.T) {
	args := `{"path":"/x/notes.md"}`
	raw := `{"content":"` + strings.Repeat("line line line line\\n", 300) + `","size":100000}`
	turn := timePhotoTestTurn(args, raw, ActivityCompleted)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatalf("展开工具详情：%v", err)
	}
	tt.Frame()
	r, ok := tt.Find("工具调用详情")
	if !ok {
		t.Fatal("找不到工具详情滚动区域")
	}
	if r.H > 320.5 {
		t.Fatalf("工具详情高度应封顶在 320，实际 %.1f", r.H)
	}
	uitest.CheckClean(t, tt)
}

func TestToolRowTextDoesNotMoveWhenToggling(t *testing.T) {
	withCST(t)
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	turn := timePhotoTestTurn(args, `{"result":[]}`, ActivityCompleted)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	const line = "2024-01-01 00:00 → 2024-01-31 23:59 · 没有找到照片"
	rect, ok := tt.Find(line)
	if !ok {
		t.Fatal("找不到工具行文字")
	}
	samePlace := func(got ui.Rect) bool {
		return math.Abs(float64(got.X-rect.X)) < 0.5 && math.Abs(float64(got.Y-rect.Y)) < 0.5 &&
			math.Abs(float64(got.W-rect.W)) < 0.5 && math.Abs(float64(got.H-rect.H)) < 0.5
	}
	if err := tt.Hover("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if hoverRect, _ := tt.Find(line); !samePlace(hoverRect) {
		t.Fatalf("悬浮展开箭头后文字位置从 %+v 变为 %+v", rect, hoverRect)
	}
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if openRect, _ := tt.Find(line); !samePlace(openRect) {
		t.Fatalf("展开详情后文字位置从 %+v 变为 %+v", rect, openRect)
	}
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if closedRect, _ := tt.Find(line); !samePlace(closedRect) {
		t.Fatalf("收起详情后文字位置从 %+v 变为 %+v", rect, closedRect)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if restRect, _ := tt.Find(line); !samePlace(restRect) {
		t.Fatalf("移开指针后文字位置从 %+v 变为 %+v", rect, restRect)
	}
}

func TestActivityFileNameOpensInSidebar(t *testing.T) {
	raw := `{"content":"文件内容","path":"/tmp/note.md","size":12,"total_size":12}`
	turn := readFileToolTurn(raw)
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	sess.Turns.Set([]*Turn{turn})
	sess.Files.Set([]*GeneratedFile{
		NewGeneratedFile("file-1", "/tmp/note.md", "note.md", "text/markdown", 12, false),
	})
	m.sidebarOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()
	if err := tt.Click("note.md"); err != nil {
		t.Fatalf("点击工具行动作里的文件名：%v", err)
	}
	tt.Frame()
	if !m.sidebarOpen.Peek() || m.fileSelectedID.Peek() != "file-1" || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击文件名应在右侧栏打开对应文件：open=%v file=%q tab=%v",
			m.sidebarOpen.Peek(), m.fileSelectedID.Peek(), m.sidebarTab.Peek())
	}
	if tt.HasText("工具调用详情") {
		t.Fatal("点击文件名不应顺带展开工具详情")
	}
	uitest.CheckClean(t, tt)
}

func TestActivityFileNameNotInGeneratedFilesIsSilent(t *testing.T) {
	raw := `{"content":"人设内容","path":"/tmp/note.md","size":12,"total_size":12}`
	turn := readFileToolTurn(raw)
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	sess.Turns.Set([]*Turn{turn})
	m.sidebarOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("展开处理过程：%v", err)
	}
	tt.Frame()
	if err := tt.Click("note.md"); err != nil {
		t.Fatalf("点击人设文件名：%v", err)
	}
	tt.Frame()
	if tt.HasText("不在当前会话的生成物中") || tt.HasText("无法在右侧栏打开") {
		t.Fatalf("不在生成物索引里的文件点击后不应弹出提示：%v", tt.Texts())
	}
	if m.sidebarOpen.Peek() {
		t.Fatal("不在生成物索引里的文件不应打开右侧栏")
	}
	uitest.CheckClean(t, tt)
}

func TestFileToolRowShowsDescriptionFileNameAndOutcome(t *testing.T) {
	turn := readFileToolTurn(`{"content":"文件内容","path":"/tmp/note.md","start_line":1,"end_line":1,"total_lines":1,"size":12,"total_size":12}`)
	act := turn.Steps.Get()[0].Activities.Get()[0]
	act.Args.Set(`{"purpose":"查看人设内容","path":"/tmp/note.md"}`)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	for _, want := range []string{"查看人设内容", "note.md", "已读取 L1 / 共 1 行 · 12 字节"} {
		if !tt.HasExactText(want) {
			t.Fatalf("工具行应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if err := tt.Click("note.md"); err != nil {
		t.Fatalf("点击工具行里的文件名：%v", err)
	}
	tt.Frame()
	if tt.HasText("工具调用详情") {
		t.Fatal("点击文件名不应顺带展开工具详情")
	}
	uitest.CheckClean(t, tt)
}

func TestToolFileArgPath(t *testing.T) {
	for _, name := range []string{domain.ToolReadFile, domain.ToolEditFile, domain.ToolWriteFile} {
		if got := toolFileArgPath(name, `{"path":"/tmp/note.md"}`); got != "/tmp/note.md" {
			t.Errorf("%s 的路径解析 = %q", name, got)
		}
	}
	if got := toolFileArgPath(domain.ToolQueryPhotosByTime, `{"path":"/tmp/note.md"}`); got != "" {
		t.Errorf("非文件工具不应返回文件路径：%q", got)
	}
}

func TestRejectedApprovalShowsRejectedInsteadOfErrorBadge(t *testing.T) {
	for _, action := range []string{
		domain.ToolWriteFile,
		domain.ToolEditFile,
		domain.ToolGenerateImage,
	} {
		t.Run(action, func(t *testing.T) {
			turn := NewTurn("t1", "做个操作")
			turn.Final.Set("已拒绝")
			tool := NewActivity("call-1", action)
			tool.Name = toolDisplayName(action)
			tool.Status.Set(ActivityFailed)
			toolsStep := NewStep("tools-1", StepTools, "执行过程")
			toolsStep.Activities.Set([]*ActivityState{tool})

			approval := NewActivity("conf-1", action)
			approval.Name = toolDisplayName(action)
			approval.Detail.Set("审批说明文字")
			approval.Decision.Set(ApprovalRejected)
			approval.ToolCallID = "call-1"
			approval.Status.Set(ActivityCompleted)
			approvalStep := NewStep("approvals-1", StepApproval, "需要审批")
			approvalStep.Activities.Set([]*ActivityState{approval})

			turn.Steps.Set([]*StepState{toolsStep, approvalStep})
			turn.Status.Set(TurnCompleted)

			tt, closeTester := showToolDetails(t, turn)
			defer closeTester()
			if tt.HasExactText("出错了") {
				t.Fatalf("审批被拒后，工具行不应再显示“出错了”：%v", tt.Texts())
			}
			if !tt.HasExactText("已拒绝") {
				t.Fatalf("工具行应显示“已拒绝”：%v", tt.Texts())
			}
			if tt.HasText("审批说明文字") || tt.HasExactText("审批动作") {
				t.Fatalf("已拒绝的审批卡片应折叠进工具，不再单独显示：%v", tt.Texts())
			}
			uitest.CheckClean(t, tt)
		})
	}
}

func TestRejectedApprovalFoldsDiffIntoExpandableToolRow(t *testing.T) {
	turn := NewTurn("t1", "改一下")
	tool := NewActivity("call-1", domain.ToolEditFile)
	tool.Name = "被拒编辑行"
	tool.Args.Set(`{"path":"/tmp/note.md"}`)
	tool.Status.Set(ActivityFailed)
	toolsStep := NewStep("tools-1", StepTools, "执行过程")
	toolsStep.Activities.Set([]*ActivityState{tool})

	approval := NewActivity("conf-1", domain.ToolEditFile)
	approval.Name = "审批卡片"
	approval.Decision.Set(ApprovalRejected)
	approval.ToolCallID = "call-1"
	approval.Status.Set(ActivityCompleted)
	approval.Detail.Set("审批说明文字")
	approval.FileDiff.Set(&domain.FileDiff{
		Path: "/tmp/note.md", Added: 1, Deleted: 1,
		Lines: []domain.FileDiffLine{
			{Op: domain.DiffOpDeleted, Text: "旧内容", OldLine: 1},
			{Op: domain.DiffOpAdded, Text: "新内容", NewLine: 1},
		},
	})
	approvalStep := NewStep("approvals-1", StepApproval, "需要审批")
	approvalStep.Activities.Set([]*ActivityState{approval})

	turn.Steps.Set([]*StepState{toolsStep, approvalStep})
	turn.Final.Set("已拒绝")
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if tt.HasText("审批说明文字") {
		t.Fatal("拒绝后审批内容不应再以单独卡片的形式直接铺开")
	}
	if err := tt.Click("被拒编辑行"); err != nil {
		t.Fatalf("点击被拒绝的工具行：%v", err)
	}
	tt.Frame()
	if !tt.HasText("工具调用详情") || !tt.HasText("审批说明文字") || !accessHasLine(tt, ui.RoleInsertion, "新内容") {
		t.Fatalf("被拒工具行应可展开并折入审批说明和 diff：%v", tt.Texts())
	}
	if tt.HasText(`"path"`) {
		t.Fatalf("展开后不应再回退到原始 JSON：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestApprovedApprovalCardIsNoLongerShown(t *testing.T) {
	turn := NewTurn("t1", "改一下")
	turn.Final.Set("改好了")
	approval := NewActivity("conf-1", domain.ToolEditFile)
	approval.Name = "审批卡片"
	approval.Detail.Set("审批说明文字")
	approval.Decision.Set(ApprovalApproved)
	approval.ToolCallID = "call-1"
	approval.Status.Set(ActivityCompleted)
	step := NewStep("approvals-1", StepApproval, "需要审批")
	step.Activities.Set([]*ActivityState{approval})
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if tt.HasText("审批说明文字") || tt.HasExactText("审批动作") {
		t.Fatalf("已批准的审批卡片不应再单独显示：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestListSkillsToolShowsReadableSummaryAndDetail(t *testing.T) {
	raw := `{"result":"<available_skills>\n<skill>\n<name>\nweekly-report\n</name>\n<description>\n整理周报。当用户要求总结本周工作时使用\n</description>\n</skill>\n</available_skills>"}`
	turn := NewTurn("t1", "有什么技能")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", domain.ToolListSkills)
	act.Name = toolDisplayName(domain.ToolListSkills)
	act.Args.Set("{}")
	act.Result.Set(raw)
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if !tt.HasExactText("查看可用技能") || !tt.HasExactText("1 个技能") {
		t.Fatalf("工具行应显示技能数而不是原始 XML：%v", tt.Texts())
	}
	if tt.HasText("<available_skills>") {
		t.Fatalf("行内不应露出原始标签：%v", tt.Texts())
	}
	if err := tt.Click("查看可用技能"); err != nil {
		t.Fatalf("展开技能工具详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText("weekly-report") || !tt.HasText("整理周报。当用户要求总结本周工作时使用") {
		t.Fatalf("详情面板应列出技能名和说明：%v", tt.Texts())
	}
	if tt.HasText("<available_skills>") || tt.HasText(`\n`) {
		t.Fatalf("详情面板不应显示转义后的 XML：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestMCPToolRowHidesResultSummary(t *testing.T) {
	raw := `{"output":{"login":"hellolyx1618","id":3994437}}`
	turn := NewTurn("t1", "我是谁")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", "mcp__github__get_me")
	act.Name = toolDisplayName(act.Action)
	act.Args.Set(`{"purpose":"查看个人信息","include":"email"}`)
	act.Result.Set(raw)
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if !tt.HasExactText("MCP · github / get_me") || !tt.HasExactText("查看个人信息") {
		t.Fatalf("MCP 工具行应显示动作名和用途描述：%v", tt.Texts())
	}
	if tt.HasText("用户 hellolyx1618") {
		t.Fatalf("MCP 工具行不应显示结果摘要：%v", tt.Texts())
	}
	if err := tt.Click("MCP · github / get_me"); err != nil {
		t.Fatalf("展开 MCP 工具详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText(`"login": "hellolyx1618"`) {
		t.Fatalf("展开后仍应能看到完整结果 JSON：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}
