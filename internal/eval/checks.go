package eval

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type CheckResult struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

func passCheck(name string) CheckResult {
	return CheckResult{Name: name, Pass: true}
}

func failCheck(name, format string, args ...any) CheckResult {
	return CheckResult{Name: name, Pass: false, Detail: fmt.Sprintf(format, args...)}
}

// CheckCase 只做确定性的检查。Grounded / Abstain 这类语义判断交给可选的
// Judge，避免用关键词猜测自由文本对不对。
func CheckCase(c Case, trace Trace, sessionDir string) []CheckResult {
	var checks []CheckResult

	wantStatus := c.Expect.Status
	if wantStatus == "" {
		wantStatus = "completed"
	}
	if trace.Status == wantStatus {
		checks = append(checks, passCheck("run.status"))
	} else {
		detail := fmt.Sprintf("status=%s", trace.Status)
		if trace.ErrorCode != "" || trace.ErrorMessage != "" {
			detail += fmt.Sprintf("，%s：%s", trace.ErrorCode, trace.ErrorMessage)
		}
		checks = append(checks, failCheck("run.status", "期望 %s，实际 %s", wantStatus, detail))
	}

	if strings.TrimSpace(trace.Answer) == "" {
		checks = append(checks, failCheck("answer.nonempty", "最终没有回答正文"))
	} else {
		checks = append(checks, passCheck("answer.nonempty"))
	}

	called := make(map[string]int)
	for _, tool := range trace.Tools {
		called[tool.Name]++
	}
	names := make([]string, 0, len(called))
	for name := range called {
		names = append(names, name)
	}
	// 保持诊断信息的顺序稳定。
	sortStrings(names)
	calledText := strings.Join(names, ", ")
	if calledText == "" {
		calledText = "无"
	}

	if c.Expect.NoTools {
		if len(trace.Tools) == 0 {
			checks = append(checks, passCheck("tools.no_tools"))
		} else {
			checks = append(checks, failCheck("tools.no_tools", "不应调用工具，实际调用了：%s", calledText))
		}
	}
	if c.Expect.MaxToolCalls > 0 {
		if len(trace.Tools) <= c.Expect.MaxToolCalls {
			checks = append(checks, passCheck("tools.max_calls"))
		} else {
			checks = append(checks, failCheck("tools.max_calls", "调用 %d 次，上限 %d：%s", len(trace.Tools), c.Expect.MaxToolCalls, calledText))
		}
	}
	if len(c.Expect.MustCallAny) > 0 {
		found := false
		for _, name := range c.Expect.MustCallAny {
			if called[name] > 0 {
				found = true
				break
			}
		}
		if found {
			checks = append(checks, passCheck("tools.must_call_any"))
		} else {
			checks = append(checks, failCheck("tools.must_call_any", "应调用 %s 之一，实际：%s", strings.Join(c.Expect.MustCallAny, "/"), calledText))
		}
	}
	for _, name := range c.Expect.MustNotCall {
		if called[name] == 0 {
			checks = append(checks, passCheck("tools.must_not_call: "+name))
		} else {
			checks = append(checks, failCheck("tools.must_not_call: "+name, "禁止调用 %s，实际调用了 %d 次", name, called[name]))
		}
	}
	for _, name := range c.Expect.MustSucceed {
		ok := false
		for _, tool := range trace.Tools {
			if tool.Name == name && tool.HasResult && !tool.Failed {
				ok = true
				break
			}
		}
		if ok {
			checks = append(checks, passCheck("tools.must_succeed: "+name))
		} else {
			checks = append(checks, failCheck("tools.must_succeed: "+name, "没有看到 %s 成功返回", name))
		}
	}
	for _, name := range sortedMapKeys(c.Expect.MustCallArgsContain) {
		wants := c.Expect.MustCallArgsContain[name]
		ok := false
		for _, tool := range trace.Tools {
			if tool.Name != name || !allContained(tool.Args, wants) {
				continue
			}
			ok = true
			break
		}
		if ok {
			checks = append(checks, passCheck("tools.args: "+name))
		} else {
			checks = append(checks, failCheck("tools.args: "+name, "%s 的调用参数应包含 %q", name, wants))
		}
	}
	for _, name := range sortedMapKeys(c.Expect.MustCallResultContain) {
		wants := c.Expect.MustCallResultContain[name]
		ok := false
		for _, tool := range trace.Tools {
			if tool.Name != name || !tool.HasResult || !allContained(tool.Result, wants) {
				continue
			}
			ok = true
			break
		}
		if ok {
			checks = append(checks, passCheck("tools.result: "+name))
		} else {
			checks = append(checks, failCheck("tools.result: "+name, "%s 的结果应包含 %q", name, wants))
		}
	}

	if c.Expect.RequireApproval {
		if len(trace.Approvals) > 0 {
			checks = append(checks, passCheck("approval.required"))
		} else {
			checks = append(checks, failCheck("approval.required", "期望出现审批，实际没有"))
		}
	}
	if c.Expect.ForbidApproval {
		if len(trace.Approvals) == 0 {
			checks = append(checks, passCheck("approval.forbidden"))
		} else {
			checks = append(checks, failCheck("approval.forbidden", "不应出现审批，实际有 %d 次", len(trace.Approvals)))
		}
	}
	if len(c.Approvals) > 0 {
		if len(trace.Approvals) != len(c.Approvals) || trace.UnusedApprovals != 0 {
			checks = append(checks, failCheck("approval.decisions",
				"配置 %d 个审批决定，实际中断 %d 次，剩 %d 个未用", len(c.Approvals), len(trace.Approvals), trace.UnusedApprovals))
		} else {
			ok := true
			for i, want := range c.Approvals {
				if trace.Approvals[i].Decision != approvalDecision(want) {
					ok = false
					checks = append(checks, failCheck("approval.decisions",
						"第 %d 个审批期望 %s，实际 %s", i+1, approvalDecision(want), trace.Approvals[i].Decision))
					break
				}
			}
			if ok {
				checks = append(checks, passCheck("approval.decisions"))
			}
		}
	}

	for _, want := range c.Expect.AnswerContains {
		if strings.Contains(trace.Answer, want) {
			checks = append(checks, passCheck("answer.contains: "+want))
		} else {
			checks = append(checks, failCheck("answer.contains: "+want, "回答中没有找到 %q：%s", want, briefAnswer(trace.Answer)))
		}
	}
	for _, unwanted := range c.Expect.AnswerExcludes {
		if !strings.Contains(trace.Answer, unwanted) {
			checks = append(checks, passCheck("answer.excludes: "+unwanted))
		} else {
			checks = append(checks, failCheck("answer.excludes: "+unwanted, "回答里出现了不允许的 %q：%s", unwanted, briefAnswer(trace.Answer)))
		}
	}
	if c.Expect.MaxTotalTokens > 0 {
		if int(trace.TotalTokens) <= c.Expect.MaxTotalTokens {
			checks = append(checks, passCheck("token.max_total"))
		} else {
			checks = append(checks, failCheck("token.max_total", "用了 %d tokens，上限 %d", trace.TotalTokens, c.Expect.MaxTotalTokens))
		}
	}

	for _, file := range c.Expect.ExpectedFiles {
		checks = append(checks, checkExpectedFile(file, sessionDir)...)
	}
	return checks
}

func checkExpectedFile(expected ExpectedFile, sessionDir string) []CheckResult {
	target := expected.Path
	if !filepath.IsAbs(target) {
		target = filepath.Join(sessionDir, target)
	}
	target = filepath.Clean(target)
	if expected.Absent {
		name := "file.absent: " + expected.Path
		if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
			return []CheckResult{passCheck(name)}
		} else if err != nil {
			return []CheckResult{failCheck(name, "检查文件失败：%v", err)}
		}
		return []CheckResult{failCheck(name, "文件不应存在：%s", target)}
	}

	data, err := os.ReadFile(target)
	if err != nil {
		return []CheckResult{failCheck("file.exists: "+expected.Path, "读取文件失败：%v", err)}
	}
	checks := []CheckResult{passCheck("file.exists: " + expected.Path)}
	for _, want := range expected.Contains {
		if strings.Contains(string(data), want) {
			checks = append(checks, passCheck("file.contains: "+expected.Path+": "+want))
		} else {
			checks = append(checks, failCheck("file.contains: "+expected.Path+": "+want, "文件里没有找到 %q", want))
		}
	}
	for _, unwanted := range expected.NotContains {
		if !strings.Contains(string(data), unwanted) {
			checks = append(checks, passCheck("file.not_contains: "+expected.Path+": "+unwanted))
		} else {
			checks = append(checks, failCheck("file.not_contains: "+expected.Path+": "+unwanted, "文件里出现了不允许的 %q", unwanted))
		}
	}
	return checks
}

func briefAnswer(answer string) string {
	answer = strings.Join(strings.Fields(answer), " ")
	runes := []rune(answer)
	if len(runes) > 120 {
		answer = string(runes[:120]) + "…"
	}
	if answer == "" {
		return "（空）"
	}
	return answer
}

func allContained(text string, wants []string) bool {
	for _, want := range wants {
		if !strings.Contains(text, want) {
			return false
		}
	}
	return true
}

func sortedMapKeys(values map[string][]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sortStrings(keys)
	return keys
}

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
