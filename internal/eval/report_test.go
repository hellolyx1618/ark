package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummarizeAndWriteReport(t *testing.T) {
	exitThree := 3
	results := []CaseResult{
		{
			ID: "case/a", Suite: "photos", Prompt: "q1", Pass: true, Tokens: 10, ToolCalls: 2, DurationMS: 1200,
			Checks: []CheckResult{{Name: "run.status", Pass: true}},
			Judge:  &JudgeResult{Pass: true, Score: 5, Grounded: true, Reason: "有证据"},
			Trace: &Trace{Status: "completed", Answer: "ok", Tools: []ToolCallTrace{
				{Name: "query_photos_by_content", HasResult: true, DurationMS: 100},
				{Name: "run_command", HasResult: true, ExitCode: &exitThree, DurationMS: 50},
			}},
		},
		{
			ID: "case-b", Suite: "commands", Prompt: "q2", Pass: false, Tokens: 4, ToolCalls: 1,
			Checks: []CheckResult{{Name: "run.status", Pass: false, Detail: "boom"}},
			Trace: &Trace{Status: "error", Answer: "", Tools: []ToolCallTrace{
				{Name: "run_command", HasResult: true, Failed: true, DurationMS: 30},
			}},
		},
	}
	report := Report{
		GeneratedAt: time.Date(2026, 12, 23, 17, 0, 0, 0, time.UTC),
		Provider:    "deepseek", Model: "test",
		Cases: results,
	}
	report.Summary = Summarize(results)
	if report.Summary.Cases != 2 || report.Summary.Passed != 1 || report.Summary.Failed != 1 || report.Summary.TotalTokens != 14 {
		t.Fatalf("summary 不正确：%+v", report.Summary)
	}
	cmd := report.Summary.ToolStats["run_command"]
	if cmd.Calls != 2 || cmd.Failed != 1 || cmd.NonZeroExit != 1 || cmd.TotalMS != 80 {
		t.Fatalf("工具统计不正确：%+v", cmd)
	}

	dir := t.TempDir()
	if err := WriteReport(dir, report); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report.json", "report.md", filepath.Join("traces", "case_a.json"), filepath.Join("traces", "case-b.json")} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("缺少报告文件 %s：%v", name, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"通过：1 / 2", "run_command", "case/a", "失败用例", "boom"} {
		if !strings.Contains(text, want) {
			t.Errorf("report.md 缺少 %q：\n%s", want, text)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var loaded Report
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("report.json 不是有效 JSON：%v", err)
	}
	if loaded.Cases[0].TraceFile == "" {
		t.Fatal("report.json 应记录 trace_file")
	}
	var trace Trace
	traceRaw, err := os.ReadFile(filepath.Join(dir, loaded.Cases[0].TraceFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(traceRaw, &trace); err != nil || trace.Status != "completed" {
		t.Fatalf("trace 文件不正确：%v / %+v", err, trace)
	}
}

func TestSummarizeRepeatsPassAtKAndPassPowK(t *testing.T) {
	results := []CaseResult{
		{ID: "a#1", BaseID: "a", Suite: "photos", Pass: true},
		{ID: "a#2", BaseID: "a", Suite: "photos", Pass: false},
		{ID: "b#1", BaseID: "b", Suite: "commands", Pass: true},
		{ID: "b#2", BaseID: "b", Suite: "commands", Pass: true},
	}
	summary := Summarize(results)
	if len(summary.KSummaries) != 2 {
		t.Fatalf("KSummaries = %+v，期望 k=1、k=2 两项", summary.KSummaries)
	}
	k1 := summary.KSummaries[0]
	if k1.K != 1 || k1.Cases != 2 || !approx(k1.PassAtK, 0.75) || !approx(k1.PassPowK, 0.75) {
		t.Errorf("k=1 汇总不正确：%+v", k1)
	}
	k2 := summary.KSummaries[1]
	if k2.K != 2 || k2.Cases != 2 || !approx(k2.PassAtK, 1) || !approx(k2.PassPowK, 0.5) {
		t.Errorf("k=2 汇总不正确：%+v", k2)
	}
	if len(summary.SuiteKSummaries) != 2 {
		t.Fatalf("SuiteKSummaries = %+v，期望按 suite 拆成两项", summary.SuiteKSummaries)
	}
	commands, photos := summary.SuiteKSummaries[0], summary.SuiteKSummaries[1]
	if commands.Suite != "commands" || len(commands.KSummaries) != 2 || !approx(commands.KSummaries[1].PassPowK, 1) {
		t.Errorf("commands suite 汇总不正确：%+v", commands)
	}
	if photos.Suite != "photos" || len(photos.KSummaries) != 2 || !approx(photos.KSummaries[1].PassPowK, 0) {
		t.Errorf("photos suite 汇总不正确：%+v", photos)
	}
}

func TestPassMetricsEdges(t *testing.T) {
	if got := passAtK(0, 3, 1); !approx(got, 0) {
		t.Errorf("全失败时 pass@1 = %v，期望 0", got)
	}
	if got := passAtK(1, 3, 3); !approx(got, 1) {
		t.Errorf("至少一次成功时 pass@3 = %v，期望 1", got)
	}
	if got := passPowK(1, 3, 3); !approx(got, 0) {
		t.Errorf("不是全部成功时 pass^3 = %v，期望 0", got)
	}
	if got := passPowK(3, 3, 3); !approx(got, 1) {
		t.Errorf("全部成功时 pass^3 = %v，期望 1", got)
	}
}

func approx(got, want float64) bool {
	const epsilon = 1e-9
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	return diff < epsilon
}
