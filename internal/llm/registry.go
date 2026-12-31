// Package llm 是对话模型的薄供应商注册表。
//
// 协议实现统一用 adk-utils-go 的 genai/openai/completions；它只走 Chat
// Completions，并允许按供应商选择方言（目前 DeepSeek 使用
// completions.DeepSeek 处理推理内容回放）。
package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/achetronic/adk-utils-go/genai/openai/completions"
	"google.golang.org/adk/v2/model"
)

// ErrAPIKeyRequired 表示 BaseURL 指向第三方供应商但未提供 API Key。
var ErrAPIKeyRequired = errors.New("ark/llm: 该供应商必须提供 API Key")

// ProviderID 是供应商标识。
type ProviderID string

const (
	DeepSeek    ProviderID = "deepseek"
	OpenAI      ProviderID = "openai"
	Volcengine  ProviderID = "volcengine" // 火山方舟
	Qwen        ProviderID = "qwen"       // 通义千问（阿里云百炼）
	Moonshot    ProviderID = "moonshot"   // Kimi
	GLM         ProviderID = "glm"        // 智谱 GLM
	SiliconFlow ProviderID = "siliconflow"
	OpenRouter  ProviderID = "openrouter"
	Ollama      ProviderID = "ollama" // 完全离线档
)

// DefaultProvider 是首次启动时默认选中的供应商。
const DefaultProvider = DeepSeek

// Provider 是一个供应商的静态描述（不含任何密钥）。
type Provider struct {
	ID             ProviderID `json:"id"`
	Label          string     `json:"label"`
	DefaultModel   string     `json:"defaultModel"`
	DefaultBaseURL string     `json:"defaultBaseUrl"`
	// ChatCompletionsOnly 保留供设置页/API 描述供应商能力。当前供应商
	// 全部走 completions（Chat Completions），该字段不参与构造。
	ChatCompletionsOnly bool `json:"chatCompletionsOnly"`
	// Hidden 表示供应商仍可使用，但不在设置页的供应商列表中展示。
	Hidden bool `json:"hidden,omitempty"`
}

// Registry 保存各供应商的默认描述。
type Registry struct {
	providers map[ProviderID]Provider
}

// NewRegistry 返回内置的供应商表。DeepSeek 是当前默认档；本地开源模型档保留在
// Ollama，具体模型由用户在本机运行后再填，不在代码里预置未经本机验证的模型名。
func NewRegistry() *Registry {
	return &Registry{providers: map[ProviderID]Provider{
		DeepSeek: {
			ID:                  DeepSeek,
			Label:               "DeepSeek",
			DefaultModel:        "deepseek-flash",
			DefaultBaseURL:      "https://api.deepseek.com",
			ChatCompletionsOnly: true,
		},
		OpenAI: {ID: OpenAI, Label: "OpenAI"},
		Volcengine: {
			ID:                  Volcengine,
			Label:               "火山方舟",
			DefaultModel:        "deepseek-v4-1-flash-261214",
			DefaultBaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
			ChatCompletionsOnly: true,
		},
		Qwen: {
			ID:                  Qwen,
			Label:               "通义千问（百炼）",
			DefaultModel:        "qwen3.7-plus",
			DefaultBaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
			ChatCompletionsOnly: true,
		},
		Moonshot: {
			ID:                  Moonshot,
			Label:               "Kimi（Moonshot）",
			DefaultModel:        "kimi-k3.1-pro",
			DefaultBaseURL:      "https://api.moonshot.cn/v1",
			ChatCompletionsOnly: true,
		},
		GLM: {
			ID:                  GLM,
			Label:               "智谱 GLM",
			DefaultModel:        "glm-5.4",
			DefaultBaseURL:      "https://open.bigmodel.cn/api/paas/v4",
			ChatCompletionsOnly: true,
		},
		SiliconFlow: {
			ID:                  SiliconFlow,
			Label:               "硅基流动",
			DefaultModel:        "deepseek-ai/DeepSeek-V4.1-Flash",
			DefaultBaseURL:      "https://api.siliconflow.cn/v1",
			ChatCompletionsOnly: true,
		},
		OpenRouter: {
			ID:                  OpenRouter,
			Label:               "OpenRouter",
			DefaultBaseURL:      "https://openrouter.ai/api/v1",
			ChatCompletionsOnly: true,
		},
		Ollama: {
			ID:                  Ollama,
			Label:               "Ollama（本地）",
			DefaultBaseURL:      "http://localhost:11434/v1",
			ChatCompletionsOnly: true,
		},
	}}
}

// Default 返回默认供应商的静态描述。
func (r *Registry) Default() Provider { return r.providers[DefaultProvider] }

// Get 返回指定供应商的静态描述。
func (r *Registry) Get(id ProviderID) (Provider, bool) {
	p, ok := r.providers[id]
	return p, ok
}

// List 按固定顺序返回全部供应商的静态描述（含隐藏项），供设置页筛选展示。
func (r *Registry) List() []Provider {
	order := []ProviderID{DeepSeek, OpenAI, Volcengine, Qwen, Moonshot, GLM, SiliconFlow, OpenRouter, Ollama}
	out := make([]Provider, 0, len(order))
	for _, id := range order {
		if p, ok := r.providers[id]; ok {
			out = append(out, p)
		}
	}
	return out
}

// Build 按供应商与密钥构造一个 adk-go 模型实例。
//
// 实现时遵守以下约束：
//  1. 所有供应商使用 completions，它只发送 Chat Completions 请求；
//     DeepSeek 显式带 completions.DeepSeek 方言，推理内容按供应商要求回放；
//  2. BaseURL 指向第三方时 apiKey 必须非空，避免 SDK 回退读取
//     OPENAI_API_KEY 并把它发给第三方。
func (r *Registry) Build(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) (model.LLM, error) {
	return r.BuildWithOptions(ctx, id, apiKey, baseURL, modelName, BuildOptions{})
}

// BuildOptions 是 BuildWithOptions 的可选构建参数。
type BuildOptions struct {
	// DisableReasoning 让模型不产生思考内容，用于会话标题这类短任务，
	// 以及用户在输入框关闭思考模式的轮次。各供应商按自己的请求字段关闭
	// 思考；没有关闭开关的供应商保持原有行为。
	DisableReasoning bool
}

// BuildWithOptions 按供应商与密钥构造模型，并可选地关闭推理。
func (r *Registry) BuildWithOptions(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string, opts BuildOptions) (model.LLM, error) {
	p, ok := r.providers[id]
	if !ok {
		return nil, fmt.Errorf("ark/llm: 未知供应商 %q", id)
	}
	if modelName == "" {
		modelName = p.DefaultModel
	}
	modelName = CanonicalModelName(id, modelName)
	if baseURL == "" {
		baseURL = p.DefaultBaseURL
	}
	if modelName == "" {
		return nil, fmt.Errorf("ark/llm: 供应商 %q 缺少模型名", id)
	}
	isLocal := isLocalBaseURL(baseURL)
	if isLocal && id == Ollama && apiKey == "" {
		// OpenAI 客户端要求 apiKey 非空；Ollama 本地服务忽略它。
		apiKey = "ollama"
	}
	if !isLocal && apiKey == "" && (id != OpenAI || baseURL != "") {
		// 第三方供应商必须显式给 Key；OpenAI 自己且未改 BaseURL 时才允许走环境变量。
		return nil, ErrAPIKeyRequired
	}
	cfg := completions.Config{
		APIKey:    apiKey,
		BaseURL:   baseURL,
		ModelName: modelName,
	}
	switch id {
	case DeepSeek:
		// DeepSeek 思维模式要求助手历史回传 reasoning_content，否则报 400。
		cfg.Dialect = completions.DeepSeek
	case OpenAI:
		// 自定义 BaseURL 的 OpenAI 兼容服务（例如火山方舟的豆包）也可能
		// 返回 reasoning_content；工具调用后的下一轮需要按原样回传思考内容。
		// OpenAI 官方接口不会返回该字段，只有自定义地址时才启用 text dialect。
		if baseURL != "" {
			cfg.Dialect = completions.NewTextDialect()
		}
	case Ollama:
		// 本地 Ollama 的 OpenAI 兼容接口不需要额外的推理字段方言。
	default:
		// 内置的其它第三方供应商都走 OpenAI 兼容的 Chat Completions，
		// 思考内容以 reasoning_content 返回，需要按 text dialect 解码并在
		// 工具调用后的下一轮回传。
		cfg.Dialect = completions.NewTextDialect()
	}
	if opts.DisableReasoning {
		cfg.ExtraBody = disableReasoningBody(id)
	}
	_ = ctx // completions.New 不需要上下文；预留接口兼容性。
	// adk-utils-go v1.5.0 joins streamed answer deltas with newlines in its final
	// response. Live output uses the partial responses, but ADK persists only the
	// final one, so history reload and later prompts would show those extra
	// newlines. Repair that final response before the runner sees it.
	return &streamTextModel{LLM: completions.New(cfg)}, nil
}

// disableReasoningBody 返回供应商关闭思考需要附带的请求体字段。
// ExtraBody 合并到 Chat Completions 请求根上；没有关闭开关的供应商返回 nil。
func disableReasoningBody(id ProviderID) map[string]any {
	switch id {
	case DeepSeek, Volcengine, GLM, Moonshot:
		// DeepSeek 官方与火山方舟、GLM、Kimi 都用 thinking.type 控制思考开关；
		// DeepSeek 的 reasoning_effort 只接受 low/high/max，不接受 none。
		return map[string]any{"thinking": map[string]any{"type": "disabled"}}
	case Qwen, SiliconFlow:
		return map[string]any{"enable_thinking": false}
	case OpenRouter:
		return map[string]any{"reasoning": map[string]any{"enabled": false}}
	default:
		return nil
	}
}

func isLocalBaseURL(baseURL string) bool {
	return strings.HasPrefix(baseURL, "http://localhost") || strings.HasPrefix(baseURL, "http://127.0.0.1")
}

// legacyDefaultModels 记录旧版本随包发布的默认模型名及其当前正式名。
//
// DeepSeek 已把默认的 V4 Flash 升级为 deepseek-flash；旧名
// deepseek-v4-flash 目前仍被接口当作别名接受，但已不出现在 /models
// 列表里。只升级 Ark 自己写入过的默认值，用户自选的其它模型名不做替换。
var legacyDefaultModels = map[ProviderID]map[string]string{
	DeepSeek: {"deepseek-v4-flash": "deepseek-flash"},
}

// CanonicalModelName 把旧版本写入过的默认模型名换成当前正式名；其它值原样返回。
// 这样，旧设置、对话请求和“测试连接”都会使用同一个正式模型 ID。
func CanonicalModelName(id ProviderID, modelName string) string {
	if names, ok := legacyDefaultModels[id]; ok {
		if current, ok := names[strings.TrimSpace(modelName)]; ok {
			return current
		}
	}
	return modelName
}
