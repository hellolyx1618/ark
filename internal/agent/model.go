package agent

import (
	"context"
	"errors"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/llm"
)

// buildModel 按本机设置构造模型；没有保存过设置时用默认的 DeepSeek。
func (r *Runner) buildModel(ctx context.Context) (model.LLM, error) {
	return r.buildModelWithOptions(ctx, llm.BuildOptions{})
}

// buildTitleModel 构造只用于会话标题的模型。短标题不需要思考，
// 否则像 DeepSeek 这类默认推理的模型会把输出预算全部花在思考上。
func (r *Runner) buildTitleModel(ctx context.Context) (model.LLM, error) {
	return r.buildModelWithOptions(ctx, llm.BuildOptions{DisableReasoning: true})
}

func (r *Runner) buildModelWithOptions(ctx context.Context, opts llm.BuildOptions) (model.LLM, error) {
	if r.model != nil {
		return r.model, nil
	}
	if r.registry == nil {
		return nil, errors.New("ark/agent: 缺少模型注册表")
	}
	provider := llm.DefaultProvider
	if v, err := r.settings.GetSetting(ctx, llm.SettingProvider); err != nil {
		return nil, err
	} else if v != "" {
		provider = llm.ProviderID(v)
	}
	apiKey, err := r.settings.GetSetting(ctx, llm.SettingAPIKey)
	if err != nil {
		return nil, err
	}
	baseURL, err := r.settings.GetSetting(ctx, llm.SettingBaseURL)
	if err != nil {
		return nil, err
	}
	modelName, err := r.settings.GetSetting(ctx, llm.SettingModel)
	if err != nil {
		return nil, err
	}
	return r.registry.BuildWithOptions(ctx, provider, apiKey, baseURL, modelName, opts)
}

// thinkingConfig 把本轮的思考模式映射成模型配置。ThinkingOff 返回 nil，
// 表示不为本轮设置 ThinkingConfig；默认模式保持当前行为。
func thinkingConfig(mode ThinkingMode) *genai.ThinkingConfig {
	switch mode {
	case ThinkingOff:
		return nil
	case ThinkingLow:
		return &genai.ThinkingConfig{IncludeThoughts: true, ThinkingLevel: genai.ThinkingLevelLow}
	case ThinkingHigh:
		return &genai.ThinkingConfig{IncludeThoughts: true, ThinkingLevel: genai.ThinkingLevelHigh}
	default:
		return &genai.ThinkingConfig{IncludeThoughts: true, ThinkingLevel: genai.ThinkingLevelMedium}
	}
}
