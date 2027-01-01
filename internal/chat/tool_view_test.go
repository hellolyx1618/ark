package chat

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func commandApprovalText(command, cwd string, seconds int) string {
	return fmt.Sprintf("运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n%s\n\n工作目录：%s\n超时：%d 秒",
		command, cwd, seconds)
}

func runCommandToolTurn(raw string) *Turn {
	turn := NewTurn("t1", "跑一下命令")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", domain.ToolRunCommand)
	act.Name = toolDisplayName(domain.ToolRunCommand)
	act.Args.Set(`{"command":"printf ok","cwd":"/tmp/work"}`)
	act.Result.Set(raw)
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(time.Second)
	turn.Status.Set(TurnCompleted)
	return turn
}

func TestRunCommandDetailShowsTerminalStyle(t *testing.T) {
	raw := `{"_provenance":{"source":"tool","tool":"run_command","trust":"untrusted"},"cwd":"/tmp/work","exit_code":0,"stdout":"第一行\n第二行\n","stderr":"","stdout_bytes":20,"stderr_bytes":0,"duration_ms":12}`
	tt, closeTester := showToolDetails(t, runCommandToolTurn(raw))
	defer closeTester()
	if !tt.HasText("退出码 0") {
		t.Fatalf("工具行应显示退出码摘要，当前文本：%v", tt.Texts())
	}
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"printf ok", "复制", "第一行", "第二行"} {
		if !tt.HasText(want) {
			t.Errorf("展开详情应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasExactText("ark") {
		t.Fatalf("目录标识应来自命令的 cwd，而不是写死的 ark：%v", tt.Texts())
	}
	if tt.HasExactText("标准输出") || tt.HasExactText("输入") {
		t.Fatalf("终端式详情不应再显示旧的输入 / 标准输出分区：%v", tt.Texts())
	}
	if tt.HasText(`"stdout"`) || tt.HasText("_provenance") {
		t.Fatalf("命令输出不应显示成带转义的 JSON：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailShowsExplicitWorkingDir(t *testing.T) {
	raw := `{"cwd":"/tmp/work","exit_code":0,"stdout":"ok","stdout_bytes":2,"stderr_bytes":0,"duration_ms":12}`
	tt, closeTester := showToolDetails(t, runCommandToolTurn(raw))
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"printf ok", "/tmp/work"} {
		if !tt.HasExactText(want) {
			t.Errorf("显式传入 cwd 的命令卡片应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasExactText("工作目录图标") {
		t.Fatalf("工作目录直接以状态点加路径展示，不再显示文件夹图标：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailOmitsWorkingDir(t *testing.T) {
	raw := `{"cwd":"/Users/example/MyArk/2026-12-23-15-30-00","exit_code":0,"stdout":"ok","stdout_bytes":2,"stderr_bytes":0,"duration_ms":12}`
	turn := runCommandToolTurn(raw)
	act := turn.Steps.Get()[0].Activities.Get()[0]
	act.Args.Set(`{"command":"pwd"}`)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("pwd") {
		t.Fatalf("展开详情应显示命令内容：%v", tt.Texts())
	}
	if tt.HasText("工作目录") || tt.HasExactText("2026-12-23-15-30-00") {
		t.Fatalf("命令卡片不应显示工作目录：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailAbsoluteTargetOmitsWorkingDir(t *testing.T) {
	raw := `{"cwd":"/Users/example/MyArk/2026-12-30-15-03-08","exit_code":0,"stdout":"","stdout_bytes":0,"duration_ms":4}`
	turn := runCommandToolTurn(raw)
	act := turn.Steps.Get()[0].Activities.Get()[0]
	command := "rm /Users/flyme/笔记10.md"
	act.Args.Set(`{"command":"rm /Users/flyme/笔记10.md"}`)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText(command) {
		t.Fatalf("展开详情应显示完整命令：%v", tt.Texts())
	}
	if tt.HasText("工作目录") || tt.HasExactText("2026-12-30-15-03-08") {
		t.Fatalf("绝对路径命令不应显示无关的工作目录：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailRemoteCommandOmitsWorkingDir(t *testing.T) {
	raw := `{"cwd":"/Users/example/MyArk/2027-01-01-00-08-17","exit_code":0,"stdout":"","stdout_bytes":0,"duration_ms":4}`
	turn := runCommandToolTurn(raw)
	act := turn.Steps.Get()[0].Activities.Get()[0]
	command := `git ls-remote --tags https://github.com/hellolyx1618/ark.git; echo "---issue labels---"; gh label list -R hellolyx1618/ark --limit 100`
	act.Args.Set(`{"command":` + strconv.Quote(command) + `}`)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText(command) {
		t.Fatalf("展开详情应显示完整命令：%v", tt.Texts())
	}
	if tt.HasText("工作目录") || tt.HasExactText("2027-01-01-00-08-17") {
		t.Fatalf("远程命令不应显示无关的工作目录：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailRelativeTargetOmitsWorkingDir(t *testing.T) {
	raw := `{"cwd":"/Users/example/MyArk/2026-12-30-15-03-08","exit_code":0,"stdout":"ok","stdout_bytes":2,"duration_ms":4}`
	turn := runCommandToolTurn(raw)
	act := turn.Steps.Get()[0].Activities.Get()[0]
	act.Args.Set(`{"command":"rm -f note.md"}`)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	if !tt.HasExactText("rm -f note.md") {
		t.Fatalf("展开详情应显示命令内容：%v", tt.Texts())
	}
	if tt.HasText("工作目录") || tt.HasExactText("2026-12-30-15-03-08") {
		t.Fatalf("命令卡片不应显示工作目录：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailCopyButtonCopiesCommand(t *testing.T) {
	raw := `{"cwd":"/tmp/work","exit_code":0,"stdout":"ok","stdout_bytes":2,"stderr_bytes":0,"duration_ms":12}`
	tt, closeTester := showToolDetails(t, runCommandToolTurn(raw))
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	tt.SetClipboard("")
	if err := tt.Click("复制命令"); err != nil {
		t.Fatalf("点击复制命令：%v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "printf ok" {
		t.Fatalf("复制按钮应写入完整命令，得到 %q", got)
	}
	if !tt.HasText("已复制") {
		t.Fatalf("复制成功应短暂显示“已复制”：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailShowsTimeoutAndTruncation(t *testing.T) {
	raw := `{"cwd":"/tmp/work","exit_code":-1,"stdout":"开头\n…[中间省略 40000 字节]…\n结尾","stdout_bytes":40000,"stderr_bytes":0,"stdout_truncated":true,"timed_out":true,"duration_ms":120004}`
	tt, closeTester := showToolDetails(t, runCommandToolTurn(raw))
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"运行超时，进程已终止", "已截断", "40000 字节", "开头", "结尾"} {
		if !tt.HasText(want) {
			t.Errorf("展开详情应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}

func TestRunCommandDetailShowsCombinedStderr(t *testing.T) {
	raw := `{"cwd":"/tmp/work","exit_code":1,"stdout":"out line","stderr":"err line","stdout_bytes":8,"stderr_bytes":8,"duration_ms":12}`
	tt, closeTester := showToolDetails(t, runCommandToolTurn(raw))
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开运行命令详情：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"out line", "err line"} {
		if !tt.HasText(want) {
			t.Errorf("stdout 与 stderr 都应直接显示：缺 %q，当前文本：%v", want, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}

func TestRejectedCommandApprovalShowsStructuredDetail(t *testing.T) {
	cwd := "/Users/example/MyArk/2026-12-23-15-30-06"
	turn := NewTurn("t1", "跑一下命令")
	turn.Final.Set("已取消")

	tool := NewActivity("call-1", domain.ToolRunCommand)
	tool.Name = toolDisplayName(domain.ToolRunCommand)
	tool.Args.Set(`{"command":"sleep 5","timeout_seconds":1}`)
	tool.Status.Set(ActivityFailed)
	toolsStep := NewStep("tools-1", StepTools, "执行过程")
	toolsStep.Activities.Set([]*ActivityState{tool})

	approval := NewActivity("conf-1", domain.ToolRunCommand)
	approval.Name = toolDisplayName(domain.ToolRunCommand)
	approval.Detail.Set(commandApprovalText("sleep 5", cwd, 1))
	approval.Decision.Set(ApprovalRejected)
	approval.ToolCallID = "call-1"
	approval.Status.Set(ActivityCompleted)
	approvalStep := NewStep("approvals-1", StepApproval, "需要审批")
	approvalStep.Activities.Set([]*ActivityState{approval})

	turn.Steps.Set([]*StepState{toolsStep, approvalStep})
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(time.Second)
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("运行命令"); err != nil {
		t.Fatalf("展开被拒绝的运行命令：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"已拒绝", "sleep 5", "工作目录", cwd, "超时", "1 秒"} {
		if !tt.HasText(want) {
			t.Errorf("拒绝详情应分级显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if tt.HasText("已拒绝，命令未执行") {
		t.Fatalf("拒绝详情应只保留简短状态，不应再显示旧的长状态文案：%v", tt.Texts())
	}
	if tt.HasText("运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：") {
		t.Fatalf("结构化详情不应继续展示整段原始审批文案：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestParseCommandApprovalDetailIncludesReasons(t *testing.T) {
	detail := "运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n" +
		"rm -f /tmp/a\n\n审批原因：\n- 命令包含高危删除操作（rm）\n- 命令涉及会话目录之外的路径：/tmp/a\n\n" +
		"工作目录：/tmp/MyArk/session\n超时：120 秒"
	info, ok := parseCommandApprovalDetail(detail)
	if !ok {
		t.Fatal("应能解析带审批原因的命令审批说明")
	}
	if info.Command != "rm -f /tmp/a" || info.Cwd != "/tmp/MyArk/session" || info.TimeoutSeconds != 120 {
		t.Fatalf("解析命令审批说明不正确：%+v", info)
	}
	if len(info.Reasons) != 2 || info.Reasons[0] != "命令包含高危删除操作（rm）" ||
		info.Reasons[1] != "命令涉及会话目录之外的路径：/tmp/a" {
		t.Fatalf("审批原因解析不正确：%v", info.Reasons)
	}
}

func TestPendingCommandApprovalShowsStructuredDetail(t *testing.T) {
	approval := NewActivity("conf-1", domain.ToolRunCommand)
	approval.Name = toolDisplayName(domain.ToolRunCommand)
	approval.Detail.Set(commandApprovalText("sleep 5", "/Users/example/MyArk/session", 1))
	approval.Decision.Set(ApprovalPending)
	approval.ToolCallID = "call-1"

	step := NewStep("approvals-1", StepApproval, "需要审批")
	step.Activities.Set([]*ActivityState{approval})
	turn := NewTurn("t1", "跑一下命令")
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnWaitingApproval)

	m := NewModel(Deps{Paths: testPaths(t)})
	m.Current().Turns.Set([]*Turn{turn})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.Advance(time.Second)

	for _, want := range []string{"需要你确认", "sleep 5", "批准", "拒绝"} {
		if !tt.HasText(want) {
			t.Errorf("待审批的命令卡片应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"工作目录", "/Users/example/MyArk/session", "超时",
		"运行本地命令（以当前用户身份在本机执行，不受沙箱限制）："} {
		if tt.HasText(unwanted) {
			t.Errorf("待审批卡片只保留一行确认内容，不应显示 %q：%v", unwanted, tt.Texts())
		}
	}
	if tt.HasExactText("1 秒") {
		t.Errorf("待审批卡片不应显示超时元信息：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestPendingCommandApprovalWithoutCwdOmitsWorkDir(t *testing.T) {
	command := `rm -f "/Users/flyme/笔记10.md"`
	detail := fmt.Sprintf(
		"运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n%s\n超时：120 秒",
		command,
	)
	info, ok := parseCommandApprovalDetail(detail)
	if !ok || info.Command != command || info.Cwd != "" || info.TimeoutSeconds != 120 {
		t.Fatalf("解析无工作目录的审批说明失败：%+v, ok=%v", info, ok)
	}

	approval := NewActivity("conf-1", domain.ToolRunCommand)
	approval.Name = toolDisplayName(domain.ToolRunCommand)
	approval.Detail.Set(detail)
	approval.Decision.Set(ApprovalPending)
	approval.ToolCallID = "call-1"

	step := NewStep("approvals-1", StepApproval, "需要审批")
	step.Activities.Set([]*ActivityState{approval})
	turn := NewTurn("t1", "跑一下命令")
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnWaitingApproval)

	m := NewModel(Deps{Paths: testPaths(t)})
	m.Current().Turns.Set([]*Turn{turn})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.Advance(time.Second)

	for _, want := range []string{"需要你确认", command, "批准", "拒绝"} {
		if !tt.HasText(want) {
			t.Errorf("待审批卡片应显示 %q，当前文本：%v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"工作目录", "超时", "120 秒"} {
		if tt.HasText(unwanted) {
			t.Errorf("待审批卡片只保留一行确认内容，不应显示 %q：%v", unwanted, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}

func readFileToolTurn(raw string) *Turn {
	turn := NewTurn("t1", "看看这个文件")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", domain.ToolReadFile)
	act.Name = toolDisplayName(domain.ToolReadFile)
	act.Args.Set(`{"path":"/tmp/note.md"}`)
	act.Result.Set(raw)
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(time.Second)
	turn.Status.Set(TurnCompleted)
	return turn
}

func TestReadFileDetailShowsContentInsteadOfJSON(t *testing.T) {
	raw := `{"_provenance":{"source":"tool","tool":"read_file","trust":"untrusted"},"content":"# 标题\n第一行\n第二行\n","path":"/tmp/note.md","start_line":1,"end_line":3,"total_lines":3,"size":20,"total_size":20}`
	tt, closeTester := showToolDetails(t, readFileToolTurn(raw))
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	if tt.HasExactText("文件内容") {
		t.Fatalf("展开后的读文件详情不应再显示“文件内容”标题：%v", tt.Texts())
	}
	if !tt.HasExactText("L1-3 / 共 3 行 · 20 字节") {
		t.Fatalf("读文件详情应显示读取范围与字节数：%v", tt.Texts())
	}
	info, ok := tt.AccessNamed("工具读取的文件内容")
	if !ok || !strings.Contains(info.Value, "# 标题") || !strings.Contains(info.Value, "第一行") {
		t.Fatalf("展开详情应直接显示文件正文，当前无障碍文本：%q", info.Value)
	}
	if tt.HasText(`"content"`) || tt.HasText("_provenance") {
		t.Fatalf("读文件正文不应再显示成带转义的 JSON：%v", tt.Texts())
	}
	if tt.HasText("/tmp/note.md") {
		t.Fatal("展开后的读文件详情不应再显示完整文件路径")
	}
}

func TestReadFileDetailRendersCodeWithEditor(t *testing.T) {
	raw := `{"content":"package main\n\nfunc main() {}\n","path":"/tmp/main.go","start_line":1,"end_line":3,"total_lines":3,"size":27,"total_size":27}`
	turn := readFileToolTurn(raw)
	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	act := turn.Steps.Get()[0].Activities.Get()[0]
	if act.readFileEditor == nil || !act.readFileEditor.ReadOnly {
		t.Fatal("代码文件的读文件详情应创建只读编辑器")
	}
	if lang := act.readFileEditor.Buffer.Language(); lang == nil || lang.Name != "Go" {
		t.Fatalf("编辑器应按文件路径识别 Go 语言：got %v", lang)
	}
	info, ok := tt.AccessNamed("工具读取的文件内容")
	if !ok || !strings.Contains(info.Value, "func main() {}") {
		t.Fatalf("代码编辑器应暴露读到的代码正文，当前无障碍文本：%q", info.Value)
	}
	uitest.CheckClean(t, tt)
}

func TestReadFileDetailShowsTruncatedNotice(t *testing.T) {
	raw := `{"content":"abc","path":"/tmp/big.txt","start_line":1,"end_line":3,"total_lines":10,"size":3,"total_size":100,"truncated":true,"next_start_line":4}`
	tt, closeTester := showToolDetails(t, readFileToolTurn(raw))
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText("已截断") || !tt.HasText("start_line 4") || !tt.HasText("L1-3 / 共 10 行") ||
		!tt.HasText("3 字节 / 共 100 字节") {
		t.Fatalf("被截断的读文件结果应提示读取范围、字节数及如何继续读取：%v", tt.Texts())
	}
}

func TestReadFileErrorKeepsJSONDetail(t *testing.T) {
	raw := `{"error":{"code":"not_found","message":"找不到文件","hint":"确认路径"}}`
	tt, closeTester := showToolDetails(t, readFileToolTurn(raw))
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText(`"error"`) || !tt.HasText("找不到文件") {
		t.Fatalf("读文件失败时应回退到原来的结构化错误 JSON：%v", tt.Texts())
	}
}
