package chat

import (
	"testing"
	"time"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
)

func readFileToolTurn(raw string) *Turn {
	turn := NewTurn("t1", "看看这个文件")
	turn.Final.Set("最终回答")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", agenttools.ToolReadFile)
	act.Name = toolDisplayName(agenttools.ToolReadFile)
	act.Args.Set(`{"path":"/tmp/note.md"}`)
	act.Result.Set(raw)
	act.Detail.Set(summarizeToolResult(agenttools.ToolReadFile, raw))
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Ended = turn.Started.Add(time.Second)
	turn.Status.Set(TurnCompleted)
	return turn
}

func TestReadFileDetailShowsContentInsteadOfJSON(t *testing.T) {
	raw := `{"_provenance":{"source":"tool","tool":"read_file","trust":"untrusted"},"content":"# 标题\n第一行\n第二行\n","path":"/tmp/note.md","size":20,"total_size":20}`
	tt, closeTester := showToolDetails(t, readFileToolTurn(raw))
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	if tt.HasExactText("文件内容") {
		t.Fatalf("展开后的读文件详情不应再显示“文件内容”标题：%v", tt.Texts())
	}
	if !tt.HasText("# 标题") || !tt.HasText("第一行") {
		t.Fatalf("展开详情应直接显示文件正文，当前文本：%v", tt.Texts())
	}
	if tt.HasText(`"content"`) || tt.HasText("_provenance") {
		t.Fatalf("读文件正文不应再显示成带转义的 JSON：%v", tt.Texts())
	}
	if tt.HasText("/tmp/note.md") {
		t.Fatal("展开后的读文件详情不应再显示完整文件路径")
	}
}

func TestReadFileDetailShowsTruncatedNotice(t *testing.T) {
	raw := `{"content":"abc","path":"/tmp/big.txt","size":3,"total_size":100,"truncated":true,"next_offset":3}`
	tt, closeTester := showToolDetails(t, readFileToolTurn(raw))
	defer closeTester()
	if err := tt.Click("读文件"); err != nil {
		t.Fatalf("展开读文件详情：%v", err)
	}
	tt.Frame()
	if !tt.HasText("已截断") || !tt.HasText("offset 3") {
		t.Fatalf("被截断的读文件结果应提示如何继续读取：%v", tt.Texts())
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
