package chat

import (
	"testing"
	"time"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func runCommandToolTurn(raw string) *Turn {
	turn := NewTurn("t1", "跑一下命令")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", agenttools.ToolRunCommand)
	act.Name = toolDisplayName(agenttools.ToolRunCommand)
	act.Args.Set(`{"command":"printf ok","cwd":"/tmp/work"}`)
	act.Result.Set(raw)
	act.Detail.Set(summarizeToolResult(agenttools.ToolRunCommand, raw))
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
	for _, want := range []string{"work", "printf ok", "复制", "第一行", "第二行"} {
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

func TestRunCommandDetailWorkingDirComesFromResult(t *testing.T) {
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
	if !tt.HasExactText("2026-12-23-15-30-00") {
		t.Fatalf("目录标识应显示结果 cwd 的最后一级目录：%v", tt.Texts())
	}
	if tt.HasExactText("ark") || tt.HasExactText("…") {
		t.Fatalf("有 cwd 结果后不应显示写死目录或占位：%v", tt.Texts())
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
