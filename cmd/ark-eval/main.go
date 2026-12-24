// ark-eval 是 Ark Agent 的本地评测命令行。它用隔离数据库调用真实模型，
// 记录工具调用、审批、回答和 token，并输出 JSON/Markdown 报告。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/eval"
	"github.com/hellolyx1618/ark/internal/llm"
)

func main() {
	os.Exit(run())
}

func run() int {
	casesPath := flag.String("cases", "evals/cases", "用例目录或单个 .jsonl 文件")
	fixturesPath := flag.String("fixtures", "evals/fixtures", "fixture JSON 目录")
	outDir := flag.String("out", "eval-results", "报告输出根目录")
	suiteFilter := flag.String("suite", "", "只跑指定 suite，多个用逗号分隔")
	timeout := flag.Duration("timeout", 3*time.Minute, "单用例超时")
	repeat := flag.Int("repeat", 1, "每个用例重复运行次数，用于观察稳定性")
	thinking := flag.String("thinking", "", "思考模式：off/low/medium/high，默认沿用 Runner 默认")
	failOnFailure := flag.Bool("fail-on-failure", true, "有失败用例时以非零状态退出")
	baselinePath := flag.String("baseline", "", "可选的上一次 report.json，用于标出通过/失败变化")

	provider := flag.String("provider", envOr("ARK_EVAL_PROVIDER", string(llm.DefaultProvider)), "模型供应商")
	modelName := flag.String("model", os.Getenv("ARK_EVAL_MODEL"), "模型名，留空用供应商默认")
	baseURL := flag.String("base-url", os.Getenv("ARK_EVAL_BASE_URL"), "模型接口地址，留空用供应商默认")
	apiKeyEnv := flag.String("api-key-env", "ARK_EVAL_API_KEY", "从哪个环境变量读取模型 API Key")

	judgeModel := flag.String("judge-model", os.Getenv("ARK_EVAL_JUDGE_MODEL"), "可选 Judge 模型名，留空不启用语义 Judge")
	judgeProvider := flag.String("judge-provider", os.Getenv("ARK_EVAL_JUDGE_PROVIDER"), "Judge 模型供应商，留空沿用 -provider")
	judgeBaseURL := flag.String("judge-base-url", os.Getenv("ARK_EVAL_JUDGE_BASE_URL"), "Judge 模型接口地址")
	judgeKeyEnv := flag.String("judge-api-key-env", "ARK_EVAL_JUDGE_API_KEY", "Judge API Key 环境变量，缺省沿用主模型的 Key")
	flag.Parse()

	cases, err := eval.LoadCases(*casesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取用例失败：", err)
		return 2
	}
	cases = filterCases(cases, *suiteFilter)
	if len(cases) == 0 {
		fmt.Fprintln(os.Stderr, "没有匹配的用例")
		return 2
	}
	if *repeat < 1 {
		fmt.Fprintln(os.Stderr, "-repeat 必须大于 0")
		return 2
	}
	cases = repeatCases(cases, *repeat)
	fixtures, err := eval.LoadFixtures(*fixturesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取 fixture 失败：", err)
		return 2
	}
	for _, c := range cases {
		if c.Fixture != "" {
			if _, ok := fixtures[c.Fixture]; !ok {
				fmt.Fprintf(os.Stderr, "用例 %s 引用了不存在的 fixture %q\n", c.ID, c.Fixture)
				return 2
			}
		}
	}

	apiKey := strings.TrimSpace(os.Getenv(*apiKeyEnv))
	if apiKey == "" && strings.TrimSpace(*provider) != string(llm.Ollama) {
		fmt.Fprintf(os.Stderr, "没有读取到模型 API Key：请设置环境变量 %s\n", *apiKeyEnv)
		return 2
	}
	modelOpts := eval.ModelOptions{
		Provider: strings.TrimSpace(*provider),
		APIKey:   apiKey,
		BaseURL:  strings.TrimSpace(*baseURL),
		Model:    strings.TrimSpace(*modelName),
		Thinking: parseThinking(*thinking),
	}
	if modelOpts.Model == "" {
		for _, p := range llm.NewRegistry().List() {
			if string(p.ID) == modelOpts.Provider {
				modelOpts.Model = p.DefaultModel
				break
			}
		}
	}

	var judge eval.Judge
	if strings.TrimSpace(*judgeModel) != "" {
		judgeKey := strings.TrimSpace(os.Getenv(*judgeKeyEnv))
		if judgeKey == "" {
			judgeKey = apiKey
		}
		jp := strings.TrimSpace(*judgeProvider)
		if jp == "" {
			jp = modelOpts.Provider
		}
		jb := strings.TrimSpace(*judgeBaseURL)
		if jb == "" && jp == modelOpts.Provider {
			jb = modelOpts.BaseURL
		}
		j, err := eval.NewLLMJudge(context.Background(), jp, judgeKey, jb, *judgeModel)
		if err != nil {
			fmt.Fprintln(os.Stderr, "初始化 Judge 失败：", err)
			return 2
		}
		judge = j
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runDir := filepath.Join(*outDir, time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "创建报告目录失败：", err)
		return 2
	}
	if judge == nil {
		fmt.Println("提示：未配置 -judge-model，标记了 grounded/abstain 的用例会因缺少 Judge 而失败。")
	}
	fmt.Printf("运行 %d 个用例，模型 %s / %s\n", len(cases), modelOpts.Provider, modelOpts.Model)

	report, runErr := eval.RunSuite(sigCtx, eval.SuiteOptions{
		Cases:    cases,
		Fixtures: fixtures,
		Model:    modelOpts,
		Judge:    judge,
		Timeout:  *timeout,
		OnCase: func(result eval.CaseResult) {
			status := "PASS"
			if !result.Pass {
				status = "FAIL"
			}
			fmt.Printf("[%s] %s  tools=%d tokens=%d time=%s\n",
				status, result.ID, result.ToolCalls, result.Tokens, time.Duration(result.DurationMS)*time.Millisecond)
		},
	})
	if writeErr := eval.WriteReport(runDir, report); writeErr != nil {
		fmt.Fprintln(os.Stderr, "写报告失败：", writeErr)
		return 2
	}
	fmt.Printf("\n报告：%s\n", filepath.Join(runDir, "report.md"))
	fmt.Printf("通过：%d / %d\n", report.Summary.Passed, report.Summary.Cases)
	if *baselinePath != "" {
		previous, err := eval.LoadReport(*baselinePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取 baseline 失败：", err)
			return 2
		}
		comparison := eval.CompareReports(previous, report)
		printComparison(comparison)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "评测被中断：", runErr)
		return 2
	}
	if *failOnFailure && report.Summary.Failed > 0 {
		return 1
	}
	return 0
}

func filterCases(cases []eval.Case, filter string) []eval.Case {
	if strings.TrimSpace(filter) == "" {
		return cases
	}
	wanted := make(map[string]bool)
	for _, name := range strings.Split(filter, ",") {
		if name = strings.TrimSpace(name); name != "" {
			wanted[name] = true
		}
	}
	out := make([]eval.Case, 0, len(cases))
	for _, c := range cases {
		if wanted[c.Suite] {
			out = append(out, c)
		}
	}
	return out
}

func parseThinking(value string) agent.ThinkingMode {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off":
		return agent.ThinkingOff
	case "low":
		return agent.ThinkingLow
	case "medium":
		return agent.ThinkingMedium
	case "high":
		return agent.ThinkingHigh
	default:
		return agent.ThinkingDefault
	}
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func printComparison(comparison eval.BaselineComparison) {
	fmt.Printf("对比 baseline：回归 %d，改善 %d，新增 %d，移除 %d\n",
		len(comparison.Regressions), len(comparison.Improvements), len(comparison.New), len(comparison.Removed))
	for _, change := range comparison.Regressions {
		fmt.Printf("  回归 %s（通过 → 失败）\n", change.ID)
	}
	for _, change := range comparison.Improvements {
		fmt.Printf("  改善 %s（失败 → 通过）\n", change.ID)
	}
}

func repeatCases(cases []eval.Case, repeat int) []eval.Case {
	if repeat == 1 {
		return cases
	}
	out := make([]eval.Case, 0, len(cases)*repeat)
	for _, c := range cases {
		for i := 1; i <= repeat; i++ {
			copyCase := c
			if copyCase.BaseID == "" {
				copyCase.BaseID = c.ID
			}
			copyCase.ID = fmt.Sprintf("%s#%d", c.ID, i)
			out = append(out, copyCase)
		}
	}
	return out
}
