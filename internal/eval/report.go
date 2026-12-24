package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// JudgeResult 是可选 LLM Judge 对自由文本答案的判断。
type JudgeResult struct {
	Pass        bool     `json:"pass"`
	Score       int      `json:"score"`
	Grounded    bool     `json:"grounded"`
	Unsupported []string `json:"unsupported_claims,omitempty"`
	Reason      string   `json:"reason"`
}

type CaseResult struct {
	ID         string        `json:"id"`
	BaseID     string        `json:"base_id,omitempty"`
	Suite      string        `json:"suite,omitempty"`
	Prompt     string        `json:"prompt"`
	Pass       bool          `json:"pass"`
	Checks     []CheckResult `json:"checks"`
	Judge      *JudgeResult  `json:"judge,omitempty"`
	Tokens     int64         `json:"tokens"`
	DurationMS int64         `json:"duration_ms"`
	ToolCalls  int           `json:"tool_calls"`
	TraceFile  string        `json:"trace_file,omitempty"`
	Trace      *Trace        `json:"-"`
}

type ToolStat struct {
	Calls         int   `json:"calls"`
	Succeeded     int   `json:"succeeded"`
	Failed        int   `json:"failed"`
	MissingResult int   `json:"missing_result"`
	NonZeroExit   int   `json:"non_zero_exit"`
	TotalMS       int64 `json:"total_ms"`
}

type Summary struct {
	Cases       int                 `json:"cases"`
	Passed      int                 `json:"passed"`
	Failed      int                 `json:"failed"`
	PassRate    float64             `json:"pass_rate"`
	TotalTokens int64               `json:"total_tokens"`
	ToolCalls   int                 `json:"tool_calls"`
	ToolStats   map[string]ToolStat `json:"tool_stats,omitempty"`
	// KSummaries 是 -repeat 时的 pass@k / pass^k 汇总，k 从 1 到最大重复次数。
	KSummaries []KSummary `json:"k_summaries,omitempty"`
	// SuiteKSummaries 是同样的指标按 suite 拆分后的结果。
	SuiteKSummaries []SuiteKSummary `json:"suite_k_summaries,omitempty"`
}

// KSummary 是一组重复运行在某个 k 下的聚合指标。
//
// 对每个原始用例，n 次重复里通过 c 次：
//   - pass@k = k 次里至少一次通过，估计值 1 - C(n-c,k)/C(n,k)
//   - pass^k = k 次全部通过，估计值 C(c,k)/C(n,k)
//
// k=1 时两者都等于普通通过率；k=n 时分别表示“至少一次通过”和“全部通过”
// 的用例占比。
type KSummary struct {
	K        int     `json:"k"`
	Cases    int     `json:"cases"`
	PassAtK  float64 `json:"pass_at_k"`
	PassPowK float64 `json:"pass_pow_k"`
}

// SuiteKSummary 是单个 suite 的重复运行汇总。
type SuiteKSummary struct {
	Suite      string     `json:"suite"`
	KSummaries []KSummary `json:"k_summaries,omitempty"`
}

type Report struct {
	GeneratedAt time.Time    `json:"generated_at"`
	Provider    string       `json:"provider,omitempty"`
	Model       string       `json:"model,omitempty"`
	Summary     Summary      `json:"summary"`
	Cases       []CaseResult `json:"cases"`
}

// Summarize 汇总用例结果和按工具分组的成功/失败/耗时。耗时只统计能配对的
// TOOL_CALL_START/TOOL_CALL_RESULT；没有结果的调用单独记 MissingResult。
func Summarize(results []CaseResult) Summary {
	summary := Summary{ToolStats: make(map[string]ToolStat)}
	for _, result := range results {
		summary.Cases++
		if result.Pass {
			summary.Passed++
		} else {
			summary.Failed++
		}
		summary.TotalTokens += result.Tokens
		summary.ToolCalls += result.ToolCalls
		if result.Trace == nil {
			continue
		}
		for _, tool := range result.Trace.Tools {
			name := tool.Name
			if name == "" {
				name = "(unknown)"
			}
			stat := summary.ToolStats[name]
			stat.Calls++
			switch {
			case !tool.HasResult:
				stat.MissingResult++
			case tool.Failed:
				stat.Failed++
			default:
				stat.Succeeded++
			}
			if tool.ExitCode != nil && *tool.ExitCode != 0 {
				stat.NonZeroExit++
			}
			if tool.DurationMS > 0 {
				stat.TotalMS += tool.DurationMS
			}
			summary.ToolStats[name] = stat
		}
	}
	if summary.Cases > 0 {
		summary.PassRate = float64(summary.Passed) / float64(summary.Cases)
	}
	summary.KSummaries = summarizeRepeats(results)
	summary.SuiteKSummaries = summarizeSuiteRepeats(results)
	return summary
}

func summarizeSuiteRepeats(results []CaseResult) []SuiteKSummary {
	bySuite := make(map[string][]CaseResult)
	for _, result := range results {
		bySuite[result.Suite] = append(bySuite[result.Suite], result)
	}
	suites := make([]string, 0, len(bySuite))
	for suite := range bySuite {
		suites = append(suites, suite)
	}
	sort.Strings(suites)
	out := make([]SuiteKSummary, 0, len(suites))
	for _, suite := range suites {
		summaries := summarizeRepeats(bySuite[suite])
		if len(summaries) == 0 {
			continue
		}
		out = append(out, SuiteKSummary{Suite: suite, KSummaries: summaries})
	}
	return out
}

func summarizeRepeats(results []CaseResult) []KSummary {
	type group struct {
		runs   int
		passed int
	}
	groups := make(map[string]*group)
	maxRuns := 0
	for _, result := range results {
		base := result.BaseID
		if base == "" {
			base = result.ID
		}
		g := groups[base]
		if g == nil {
			g = &group{}
			groups[base] = g
		}
		g.runs++
		if result.Pass {
			g.passed++
		}
		if g.runs > maxRuns {
			maxRuns = g.runs
		}
	}
	var summaries []KSummary
	for k := 1; k <= maxRuns; k++ {
		var atK, powK float64
		cases := 0
		for _, g := range groups {
			if g.runs < k {
				continue
			}
			atK += passAtK(g.passed, g.runs, k)
			powK += passPowK(g.passed, g.runs, k)
			cases++
		}
		if cases == 0 {
			continue
		}
		summaries = append(summaries, KSummary{
			K:        k,
			Cases:    cases,
			PassAtK:  atK / float64(cases),
			PassPowK: powK / float64(cases),
		})
	}
	return summaries
}

// passAtK 返回 n 次运行里通过 c 次时，随机取 k 次至少成功一次的概率。
func passAtK(passed, runs, k int) float64 {
	if k <= 0 || k > runs {
		return 0
	}
	if runs-passed < k {
		return 1
	}
	ratio := 1.0
	for i := 0; i < k; i++ {
		ratio *= float64(runs-passed-i) / float64(runs-i)
	}
	return 1 - ratio
}

// passPowK 返回 n 次运行里通过 c 次时，随机取 k 次全部成功的概率，
// 对应 pass^k 指标。
func passPowK(passed, runs, k int) float64 {
	if k <= 0 || k > runs || passed < k {
		return 0
	}
	ratio := 1.0
	for i := 0; i < k; i++ {
		ratio *= float64(passed-i) / float64(runs-i)
	}
	return ratio
}

// WriteReport 写出 report.json、report.md 和每个用例的完整 trace。
// trace 里有原始事件和工具结果，适合排查一次回答为什么出错。
func WriteReport(dir string, report Report) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tracesDir := filepath.Join(dir, "traces")
	if err := os.MkdirAll(tracesDir, 0o755); err != nil {
		return err
	}
	for i := range report.Cases {
		result := &report.Cases[i]
		if result.Trace == nil {
			continue
		}
		name := safeFileName(result.ID)
		data, err := json.MarshalIndent(result.Trace, "", "  ")
		if err != nil {
			return fmt.Errorf("序列化 trace %s：%w", result.ID, err)
		}
		if err := os.WriteFile(filepath.Join(tracesDir, name+".json"), append(data, '\n'), 0o644); err != nil {
			return err
		}
		result.TraceFile = filepath.ToSlash(filepath.Join("traces", name+".json"))
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(reportMarkdown(report)), 0o644)
}

func safeFileName(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), ".")
	if name == "" {
		return "case"
	}
	return name
}

func reportMarkdown(report Report) string {
	var b strings.Builder
	b.WriteString("# Ark Agent 评测报告\n\n")
	b.WriteString(fmt.Sprintf("- 时间：%s\n", report.GeneratedAt.Format("2006-01-02 15:04:05 -07:00")))
	if report.Provider != "" || report.Model != "" {
		b.WriteString(fmt.Sprintf("- 模型：%s / %s\n", report.Provider, report.Model))
	}
	b.WriteString(fmt.Sprintf("- 通过：%d / %d（%.1f%%）\n", report.Summary.Passed, report.Summary.Cases, report.Summary.PassRate*100))
	b.WriteString(fmt.Sprintf("- 总 token：%d，工具调用：%d\n\n", report.Summary.TotalTokens, report.Summary.ToolCalls))

	if len(report.Summary.KSummaries) > 0 {
		b.WriteString("## pass@k / pass^k\n\n")
		b.WriteString("按原始用例聚合；n 次重复中通过 c 次。k=1 等于普通通过率，k=n 时 pass@n 表示至少一次通过、pass^n 表示全部通过。\n\n")
		b.WriteString("| k | 用例数 | pass@k | pass^k |\n| ---: | ---: | ---: | ---: |\n")
		for _, item := range report.Summary.KSummaries {
			b.WriteString(fmt.Sprintf("| %d | %d | %.1f%% | %.1f%% |\n",
				item.K, item.Cases, item.PassAtK*100, item.PassPowK*100))
		}
		b.WriteString("\n")
		if len(report.Summary.SuiteKSummaries) > 0 {
			b.WriteString("### 按 suite\n\n")
			b.WriteString("| Suite | k | 用例数 | pass@k | pass^k |\n| --- | ---: | ---: | ---: | ---: |\n")
			for _, suite := range report.Summary.SuiteKSummaries {
				name := suite.Suite
				if name == "" {
					name = "（未标注）"
				}
				for _, item := range suite.KSummaries {
					b.WriteString(fmt.Sprintf("| %s | %d | %d | %.1f%% | %.1f%% |\n",
						name, item.K, item.Cases, item.PassAtK*100, item.PassPowK*100))
				}
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## 用例\n\n")
	b.WriteString("| 用例 | Suite | 结果 | 工具 | token | 耗时 |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: | ---: |\n")
	for _, result := range report.Cases {
		judge := "通过"
		if !result.Pass {
			judge = "失败"
		}
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %d | %d | %s |\n",
			result.ID, result.Suite, judge, result.ToolCalls, result.Tokens, shortDuration(result.DurationMS)))
	}

	if len(report.Summary.ToolStats) > 0 {
		b.WriteString("\n## 工具统计\n\n")
		b.WriteString("| 工具 | 调用 | 成功 | 失败 | 无结果 | 非零退出 | 平均耗时 |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		names := make([]string, 0, len(report.Summary.ToolStats))
		for name := range report.Summary.ToolStats {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			stat := report.Summary.ToolStats[name]
			avg := int64(0)
			if stat.Calls > 0 {
				avg = stat.TotalMS / int64(stat.Calls)
			}
			b.WriteString(fmt.Sprintf("| %s | %d | %d | %d | %d | %d | %s |\n",
				name, stat.Calls, stat.Succeeded, stat.Failed, stat.MissingResult, stat.NonZeroExit, shortDuration(avg)))
		}
	}

	b.WriteString("\n## 失败用例\n\n")
	failed := 0
	for _, result := range report.Cases {
		if result.Pass {
			continue
		}
		failed++
		b.WriteString(fmt.Sprintf("### %s\n\n", result.ID))
		b.WriteString(fmt.Sprintf("Prompt：%s\n\n", result.Prompt))
		for _, check := range result.Checks {
			if !check.Pass {
				b.WriteString(fmt.Sprintf("- `%s`：%s\n", check.Name, check.Detail))
			}
		}
		if result.Judge != nil && !result.Judge.Pass {
			b.WriteString(fmt.Sprintf("- judge：%s\n", result.Judge.Reason))
		}
		b.WriteString("\n")
	}
	if failed == 0 {
		b.WriteString("无。\n")
	}
	return b.String()
}

func shortDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.1f s", float64(ms)/1000)
}
