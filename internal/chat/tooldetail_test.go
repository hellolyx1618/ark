package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestToolPrimaryArg(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()

	cases := []struct {
		name, tool, raw, want string
	}{
		{"time range", agenttools.ToolQueryPhotosByTime, `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`, "2024-01-01 00:00 → 2024-01-31 23:59"},
		{"content", agenttools.ToolQueryPhotosByContent, `{"query":"海边夕阳","limit":20}`, "“海边夕阳”"},
		{"people", agenttools.ToolQueryPhotosByPeople, `{"name":"妈妈"}`, "妈妈"},
		{"place", agenttools.ToolQueryPhotosByPlace, `{"place":"西安","limit":20}`, "西安"},
		{"read", agenttools.ToolReadFile, `{"path":"/x/notes.md","offset":20}`, "notes.md"},
		{"image", agenttools.ToolGenerateImage, `{"prompt":"一只橘猫"}`, "“一只橘猫”"},
		{"empty", agenttools.ToolQueryPhotosByTime, ``, ``},
		{"invalid", agenttools.ToolQueryPhotosByTime, `{oops`, ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolPrimaryArg(tc.tool, tc.raw); got != tc.want {
				t.Errorf("toolPrimaryArg(%q) = %q, want %q", tc.tool, got, tc.want)
			}
		})
	}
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
	applyTurnEvent(turn, rt, events.NewToolCallStartEvent("call-1", agenttools.ToolQueryPhotosByTime))
	applyTurnEvent(turn, rt, events.NewToolCallArgsEvent("call-1", `{"start":"2024-01-01T00:00:00+08:00",`))
	applyTurnEvent(turn, rt, events.NewToolCallArgsEvent("call-1", `"end":"2024-01-31T23:59:00+08:00"}`))
	act := rt.actByID["call-1"]
	if act == nil {
		t.Fatal("没有按 ToolCallStart 建立活动")
	}
	if got, want := act.Args.Peek(), `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`; got != want {
		t.Fatalf("参数应逐段累加，得到 %q，期望 %q", got, want)
	}
	raw := `{"result":[]}`
	applyTurnEvent(turn, rt, events.NewToolCallResultEvent("tool-msg-1", "call-1", raw))
	if got := act.Result.Peek(); got != raw {
		t.Fatalf("工具结果原文 = %q，期望 %q", got, raw)
	}
	if got := act.Detail.Peek(); got != "没有找到照片" {
		t.Fatalf("结果摘要 = %q，期望 %q", got, "没有找到照片")
	}
}

func timePhotoTestTurn(args, result, detail string, status ActivityStatus) *Turn {
	turn := NewTurn("t1", "问题")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", agenttools.ToolQueryPhotosByTime)
	act.Name = "按时间查照片"
	act.Args.Set(args)
	act.Result.Set(result)
	act.Detail.Set(detail)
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
	m := NewModel(nil, nil, nil, nil, testPaths(t))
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
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	turn := timePhotoTestTurn(args, `{"result":[]}`, "没有找到照片", ActivityCompleted)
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
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	raw := `{"error":{"code":"local_model_unavailable","message":"本地模型服务没有运行","hint":"启动本地服务后重试"}}`
	turn := timePhotoTestTurn(args, raw, summarizeToolResult(agenttools.ToolQueryPhotosByTime, raw), ActivityFailed)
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
	turn := timePhotoTestTurn(args, raw, "notes.md · 已读取 100000 字符", ActivityCompleted)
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
	args := `{"start":"2024-01-01T00:00:00+08:00","end":"2024-01-31T23:59:00+08:00"}`
	turn := timePhotoTestTurn(args, `{"result":[]}`, "没有找到照片", ActivityCompleted)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	const line = "2024-01-01 00:00 → 2024-01-31 23:59 · 没有找到照片"
	rect, ok := tt.Find(line)
	if !ok {
		t.Fatal("找不到工具行文字")
	}
	if err := tt.Hover("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if hoverRect, _ := tt.Find(line); hoverRect != rect {
		t.Fatalf("悬浮展开箭头后文字位置从 %+v 变为 %+v", rect, hoverRect)
	}
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if openRect, _ := tt.Find(line); openRect != rect {
		t.Fatalf("展开详情后文字位置从 %+v 变为 %+v", rect, openRect)
	}
	if err := tt.Click("按时间查照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if closedRect, _ := tt.Find(line); closedRect != rect {
		t.Fatalf("收起详情后文字位置从 %+v 变为 %+v", rect, closedRect)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if restRect, _ := tt.Find(line); restRect != rect {
		t.Fatalf("移开指针后文字位置从 %+v 变为 %+v", rect, restRect)
	}
}
