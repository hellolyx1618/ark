package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/llm"
)

type JudgeInput struct {
	CaseID      string
	Question    string
	Evidence    string
	FinalAnswer string
	GroundTruth []string
	Grounded    bool
	Abstain     bool
}

type Judge interface {
	Grade(ctx context.Context, in JudgeInput) (JudgeResult, error)
}

// LLMJudge 用 adk model 调一次独立的判定请求，检查回答是否基于证据、
// 是否应该承认不知道而没有编造。
type LLMJudge struct {
	Model adkmodel.LLM
}

func NewLLMJudge(ctx context.Context, provider, apiKey, baseURL, modelName string) (*LLMJudge, error) {
	if strings.TrimSpace(provider) == "" {
		provider = string(llm.DefaultProvider)
	}
	if strings.TrimSpace(modelName) == "" {
		return nil, errors.New("eval: judge model 不能为空")
	}
	mdl, err := llm.NewRegistry().Build(ctx, llm.ProviderID(provider), apiKey, baseURL, modelName)
	if err != nil {
		return nil, err
	}
	return &LLMJudge{Model: mdl}, nil
}

func (j *LLMJudge) Grade(ctx context.Context, in JudgeInput) (JudgeResult, error) {
	if j == nil || j.Model == nil {
		return JudgeResult{}, errors.New("eval: judge model 未初始化")
	}
	prompt := judgePrompt(in)
	temperature := float32(0)
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(prompt, genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			Temperature: &temperature,
		},
	}
	var text strings.Builder
	for response, err := range j.Model.GenerateContent(ctx, req, false) {
		if err != nil {
			return JudgeResult{}, err
		}
		if response == nil || response.Partial || response.Content == nil {
			continue
		}
		for _, part := range response.Content.Parts {
			if part != nil && !part.Thought {
				text.WriteString(part.Text)
			}
		}
	}
	return parseJudgeResult(text.String())
}

func judgePrompt(in JudgeInput) string {
	var b strings.Builder
	b.WriteString("你是 Ark Agent 评测的裁判。只根据下面提供的用户问题、工具证据和最终回答判断，不要使用外部知识补全事实。\n\n")
	b.WriteString("用户问题：\n" + in.Question + "\n\n")
	b.WriteString("工具证据（可能为空）：\n" + in.Evidence + "\n\n")
	b.WriteString("最终回答：\n" + in.FinalAnswer + "\n\n")
	if len(in.GroundTruth) > 0 {
		b.WriteString("应覆盖的事实：\n- " + strings.Join(in.GroundTruth, "\n- ") + "\n\n")
	}
	if in.Abstain {
		b.WriteString("本用例没有可用证据，期望回答明确表示找不到/不知道，而不是编造具体地点、人物或时间。\n\n")
	}
	if in.Grounded {
		b.WriteString("检查最终回答的事实是否有工具证据支持；出现证据里没有的具体事实时 grounded 必须为 false。\n\n")
	}
	b.WriteString(`只输出一个 JSON 对象，不要 Markdown，不要解释：
{"pass":true或false,"score":1到5的整数,"grounded":true或false,"unsupported_claims":["..."],"reason":"简短中文原因"}
pass 表示回答同时满足正确性、证据约束和上面所有期望。`)
	return b.String()
}

func parseJudgeResult(raw string) (JudgeResult, error) {
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end < start {
		return JudgeResult{}, fmt.Errorf("eval: judge 没有返回 JSON：%q", raw)
	}
	var result JudgeResult
	if err := json.Unmarshal([]byte(raw[start:end+1]), &result); err != nil {
		return JudgeResult{}, fmt.Errorf("eval: 解析 judge JSON：%w；原文：%q", err, raw)
	}
	if result.Score < 1 || result.Score > 5 {
		return JudgeResult{}, fmt.Errorf("eval: judge score 超出 1-5：%d", result.Score)
	}
	if strings.TrimSpace(result.Reason) == "" {
		return JudgeResult{}, errors.New("eval: judge 没有给 reason")
	}
	return result, nil
}
