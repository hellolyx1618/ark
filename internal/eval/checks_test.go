package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkNamed(t *testing.T, checks []CheckResult, name string) CheckResult {
	t.Helper()
	for _, check := range checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("找不到 check %q；全部：%+v", name, checks)
	return CheckResult{}
}

func allChecksPass(checks []CheckResult) bool {
	for _, check := range checks {
		if !check.Pass {
			return false
		}
	}
	return true
}

func TestCheckCasePassesExpectedTrace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte("杭州西湖"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Case{
		ID: "c1",
		Expect: Expectation{
			MustCallAny:           []string{"run_command", "write_file"},
			MustNotCall:           []string{"memory"},
			MustSucceed:           []string{"run_command"},
			RequireApproval:       true,
			AnswerContains:        []string{"西湖"},
			AnswerExcludes:        []string{"上海"},
			MaxToolCalls:          1,
			MaxTotalTokens:        100,
			MustCallArgsContain:   map[string][]string{"run_command": []string{"timeout_seconds", "1"}},
			MustCallResultContain: map[string][]string{"run_command": []string{`"exit_code":0`}},
			ExpectedFiles:         []ExpectedFile{{Path: "report.md", Contains: []string{"西湖"}}},
		},
		Approvals: []string{"approve"},
	}
	trace := Trace{
		Status: "completed", Answer: "在杭州西湖", TotalTokens: 80,
		Approvals: []ApprovalTrace{{Decision: "approved"}},
		Tools: []ToolCallTrace{{
			Name: "run_command", Args: `{"timeout_seconds":1,"command":"pwd"}`,
			Result: `{"exit_code":0}`, HasResult: true,
		}},
	}
	checks := CheckCase(c, trace, dir)
	if !allChecksPass(checks) {
		t.Fatalf("期望全部通过：%+v", checks)
	}
}

func TestCheckCaseFindsFailures(t *testing.T) {
	c := Case{ID: "c2", Expect: Expectation{
		MustCallAny:    []string{"query_photos_by_time"},
		MustNotCall:    []string{"run_command"},
		AnswerContains: []string{"西湖"},
		AnswerExcludes: []string{"杭州"},
		ForbidApproval: true,
		MaxToolCalls:   1,
	}}
	trace := Trace{
		Status: "error", ErrorMessage: "boom", Answer: "杭州上海",
		Tools:     []ToolCallTrace{{Name: "run_command"}, {Name: "run_command"}},
		Approvals: []ApprovalTrace{{Decision: "approved"}},
	}
	checks := CheckCase(c, trace, t.TempDir())
	for _, name := range []string{"run.status", "tools.max_calls", "tools.must_call_any",
		"tools.must_not_call: run_command", "answer.contains: 西湖", "answer.excludes: 杭州", "approval.forbidden"} {
		if got := checkNamed(t, checks, name); got.Pass {
			t.Errorf("%s 应为失败：%+v", name, got)
		}
	}
	if got := checkNamed(t, checks, "answer.nonempty"); !got.Pass {
		t.Errorf("answer.nonempty 不应失败：%+v", got)
	}
}

func TestCheckCaseExpectedFileAbsentAndFailure(t *testing.T) {
	dir := t.TempDir()
	c := Case{Expect: Expectation{ExpectedFiles: []ExpectedFile{
		{Path: "missing.txt", Absent: true},
		{Path: "wrong.txt", Contains: []string{"不存在"}},
	}}}
	checks := CheckCase(c, Trace{Status: "completed", Answer: "done"}, dir)
	if !checkNamed(t, checks, "file.absent: missing.txt").Pass {
		t.Error("不存在的文件应通过 absent 检查")
	}
	if checkNamed(t, checks, "file.exists: wrong.txt").Pass {
		t.Error("不存在的文件应失败")
	}
	if err := os.WriteFile(filepath.Join(dir, "wrong.txt"), []byte("内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	checks = CheckCase(c, Trace{Status: "completed", Answer: "done"}, dir)
	got := checkNamed(t, checks, "file.contains: wrong.txt: 不存在")
	if got.Pass {
		t.Error("缺少期望内容应失败")
	}
	if !strings.Contains(got.Detail, "不存在") {
		t.Errorf("失败详情应说明缺少的文本：%q", got.Detail)
	}
}
