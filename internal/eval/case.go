// Package eval 提供 Ark Agent 的本地评测工具：用隔离的记忆库跑真实模型，
// 记录工具调用和审批结果，再按用例里的期望做检查。
package eval

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Case 是一条 Agent 评测用例。Prompt 是首轮用户输入，FollowUps 是同一个
// 会话里的后续轮次；Approvals 按出现顺序给出每个审批中断的决定。
type Case struct {
	ID        string      `json:"id"`
	Suite     string      `json:"suite,omitempty"`
	Fixture   string      `json:"fixture,omitempty"`
	Prompt    string      `json:"prompt"`
	FollowUps []string    `json:"follow_ups,omitempty"`
	Approvals []string    `json:"approvals,omitempty"`
	Expect    Expectation `json:"expect"`

	// BaseID 只在 -repeat 展开时由命令行填写，指向未展开的原始用例 ID。
	// pass@k / pass^k 汇总需要把同一个用例的多次运行归到一组。
	BaseID string `json:"-"`
}

// Expectation 是程序可检查、评测器能稳定复现的期望。自由文本的正确性由
// 可选的 LLM Judge 补充，不能用精确字符串匹配代替。
type Expectation struct {
	// MustCallAny 里至少出现一个工具。
	MustCallAny []string `json:"must_call_any,omitempty"`
	// MustNotCall 里任何一个工具都不能被调用。
	MustNotCall []string `json:"must_not_call,omitempty"`
	// NoTools 要求整轮不调用任何工具。
	NoTools bool `json:"no_tools,omitempty"`
	// RequireApproval / ForbidApproval 检查是否出现过审批中断。
	RequireApproval bool `json:"require_approval,omitempty"`
	ForbidApproval  bool `json:"forbid_approval,omitempty"`
	// AnswerContains / AnswerExcludes 只做简单事实词的硬断言；复杂的
	// 语义正确性交给 Grounded / Abstain 的 Judge 判断。
	AnswerContains []string `json:"answer_contains,omitempty"`
	AnswerExcludes []string `json:"answer_excludes,omitempty"`
	// Grounded 表示使用 Judge 检查回答是否被工具结果支持；Abstain 表示
	// 没有证据时应该明确说不知道/找不到。
	Grounded bool `json:"grounded,omitempty"`
	Abstain  bool `json:"abstain,omitempty"`
	// MaxToolCalls 为 0 表示不限制。
	MaxToolCalls   int `json:"max_tool_calls,omitempty"`
	MaxTotalTokens int `json:"max_total_tokens,omitempty"`
	// MustSucceed 里的每个工具至少要有一条成功返回的记录。
	MustSucceed []string `json:"must_succeed,omitempty"`
	// MustCallArgsContain / MustCallResultContain 按工具名检查某个调用是否
	// 带了特定参数或返回片段；用来验证 timeout_seconds、exit_code 等具体值。
	MustCallArgsContain   map[string][]string `json:"must_call_args_contain,omitempty"`
	MustCallResultContain map[string][]string `json:"must_call_result_contain,omitempty"`
	// Status 为空时期望 completed。
	Status string `json:"status,omitempty"`
	// ExpectedFiles 检查工具或命令在会话目录里留下的副作用。
	ExpectedFiles []ExpectedFile `json:"expected_files,omitempty"`
}

// ExpectedFile 的 Path 相对当前会话目录；也可写绝对路径。
type ExpectedFile struct {
	Path        string   `json:"path"`
	Contains    []string `json:"contains,omitempty"`
	NotContains []string `json:"not_contains,omitempty"`
	Absent      bool     `json:"absent,omitempty"`
}

// LoadCases 读取一个用例文件或目录。目录只加载 *.jsonl，按文件名排序，
// 这样聚合报告和 suite 顺序在不同机器上保持一致。
func LoadCases(path string) ([]Case, error) {
	files, err := caseFiles(path)
	if err != nil {
		return nil, err
	}
	var cases []Case
	seen := make(map[string]string)
	for _, file := range files {
		loaded, err := loadCaseFile(file)
		if err != nil {
			return nil, err
		}
		for _, c := range loaded {
			if previous, ok := seen[c.ID]; ok {
				return nil, fmt.Errorf("%s: 用例 ID %q 重复（另见 %s）", file, c.ID, previous)
			}
			seen[c.ID] = file
			if c.Suite == "" {
				c.Suite = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
			}
			cases = append(cases, c)
		}
	}
	return cases, nil
}

func caseFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		files = append(files, filepath.Join(path, entry.Name()))
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("%s: 没有 .jsonl 用例文件", path)
	}
	return files, nil
}

func loadCaseFile(path string) ([]Case, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var out []Case
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for line := 1; scanner.Scan(); line++ {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var c Case
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, fmt.Errorf("%s:%d: 解析用例失败：%w", path, line, err)
		}
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		out = append(out, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: 读取用例：%w", path, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: 没有用例", path)
	}
	return out, nil
}

func (c Case) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("用例 id 不能为空")
	}
	if strings.TrimSpace(c.Prompt) == "" {
		return fmt.Errorf("用例 %s: prompt 不能为空", c.ID)
	}
	for i, decision := range c.Approvals {
		if !isApprovalDecision(decision) {
			return fmt.Errorf("用例 %s: approvals[%d] 只能是 approve 或 reject，实际 %q", c.ID, i, decision)
		}
	}
	if c.Expect.RequireApproval && c.Expect.ForbidApproval {
		return fmt.Errorf("用例 %s: require_approval 和 forbid_approval 不能同时为 true", c.ID)
	}
	if c.Expect.MaxToolCalls < 0 || c.Expect.MaxTotalTokens < 0 {
		return fmt.Errorf("用例 %s: 上限不能为负数", c.ID)
	}
	for i, f := range c.Expect.ExpectedFiles {
		if strings.TrimSpace(f.Path) == "" {
			return fmt.Errorf("用例 %s: expected_files[%d].path 不能为空", c.ID, i)
		}
	}
	return nil
}

func isApprovalDecision(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "approve", "approved", "reject", "rejected":
		return true
	}
	return false
}
