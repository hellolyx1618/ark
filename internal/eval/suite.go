package eval

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type SuiteOptions struct {
	Cases    []Case
	Fixtures map[string]Fixture
	Model    ModelOptions
	Judge    Judge
	Timeout  time.Duration // 单用例超时；0 表示不设限
	OnCase   func(CaseResult)
}

// RunSuite 为每个用例建一份新的隔离环境并串行执行。一个用例失败不会中断
// 整个 suite；环境构造或 harness 自身出错也会记成失败的检查项。
func RunSuite(ctx context.Context, opts SuiteOptions) (Report, error) {
	report := Report{
		GeneratedAt: time.Now(),
		Provider:    opts.Model.Provider,
		Model:       opts.Model.Model,
	}
	for _, c := range opts.Cases {
		if err := ctx.Err(); err != nil {
			report.Summary = Summarize(report.Cases)
			return report, err
		}
		result := runOneCase(ctx, opts, c)
		report.Cases = append(report.Cases, result)
		if opts.OnCase != nil {
			opts.OnCase(result)
		}
	}
	report.Summary = Summarize(report.Cases)
	return report, nil
}

func runOneCase(parent context.Context, opts SuiteOptions, c Case) (result CaseResult) {
	result = CaseResult{ID: c.ID, BaseID: c.BaseID, Suite: c.Suite, Prompt: c.Prompt}
	ctx := parent
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, opts.Timeout)
		defer cancel()
	}

	fixture := Fixture{}
	if c.Fixture != "" {
		var ok bool
		fixture, ok = opts.Fixtures[c.Fixture]
		if !ok {
			result.Checks = append(result.Checks, failCheck("fixture", "找不到 fixture %q", c.Fixture))
			return result
		}
	}
	env, err := NewEnv(ctx, c.ID, fixture, opts.Model)
	if err != nil {
		result.Checks = append(result.Checks, failCheck("env.setup", "初始化隔离环境失败：%v", err))
		return result
	}
	defer func() {
		_ = env.Close()
	}()

	prompts := append([]string{c.Prompt}, c.FollowUps...)
	trace, harnessErr := RunConversation(ctx, env.Runner, env.SessionID, ConversationOptions{
		Prompts:   prompts,
		Approvals: c.Approvals,
		Thinking:  opts.Model.Thinking,
	})
	result.Trace = &trace
	result.Tokens = trace.TotalTokens
	result.DurationMS = trace.DurationMS
	result.ToolCalls = len(trace.Tools)
	result.Checks = CheckCase(c, trace, env.SessionDir)
	if harnessErr != nil {
		result.Checks = append(result.Checks, failCheck("harness", "%v", harnessErr))
	}
	if parent.Err() != nil {
		result.Checks = append(result.Checks, failCheck("suite.context", "suite 被取消：%v", parent.Err()))
	}

	if (c.Expect.Grounded || c.Expect.Abstain) && harnessErr == nil && trace.Status == "completed" {
		if opts.Judge == nil {
			result.Checks = append(result.Checks, failCheck("judge.required",
				"用例需要语义 Judge，但没有配置（使用 -judge-model 启用）"))
		} else {
			judgeResult, judgeErr := opts.Judge.Grade(ctx, JudgeInput{
				CaseID:      c.ID,
				Question:    strings.Join(prompts, "\n---\n"),
				Evidence:    judgeEvidence(trace),
				FinalAnswer: trace.Answer,
				GroundTruth: append([]string(nil), c.Expect.AnswerContains...),
				Grounded:    c.Expect.Grounded,
				Abstain:     c.Expect.Abstain,
			})
			if judgeErr != nil {
				result.Checks = append(result.Checks, failCheck("judge", "调用 Judge 失败：%v", judgeErr))
			} else {
				if c.Expect.Grounded && !judgeResult.Grounded {
					judgeResult.Pass = false
				}
				result.Judge = &judgeResult
			}
		}
	}

	result.Pass = true
	for _, check := range result.Checks {
		if !check.Pass {
			result.Pass = false
			break
		}
	}
	if result.Judge != nil && !result.Judge.Pass {
		result.Pass = false
	}
	return result
}

// judgeEvidence 把工具结果拼成 Judge 的证据块。只取工具返回，不取模型自己
// 说过的话；超过 16KB 的证据截断，避免 Judge 请求过大。
func judgeEvidence(trace Trace) string {
	var b strings.Builder
	for _, tool := range trace.Tools {
		if !tool.HasResult {
			continue
		}
		fmt.Fprintf(&b, "工具 %s（%s）：\n%s\n\n", tool.Name, tool.ID, tool.Result)
		if b.Len() > 16<<10 {
			text := b.String()
			return text[:16<<10] + "\n…（证据已截断）"
		}
	}
	if b.Len() == 0 {
		return "（没有工具结果）"
	}
	return b.String()
}
