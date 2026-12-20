// Package llm 是对话模型的薄供应商注册表。
//
// 除尚未接入的 Claude 外，协议实现统一用 adk-utils-go 的
// genai/openai/completions；它只走 Chat Completions，并允许按供应商
// 选择方言（目前 DeepSeek 使用 completions.DeepSeek 处理推理内容回放）。
// 接入硬约束见 docs/design.md §7。
package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/achetronic/adk-utils-go/genai/openai/completions"
	"google.golang.org/adk/v2/model"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/llm: 尚未实现（当前为框架骨架）")

// ErrAPIKeyRequired 表示 BaseURL 指向第三方供应商但未提供 API Key。
var ErrAPIKeyRequired = errors.New("ark/llm: 该供应商必须提供 API Key")

// ProviderID 是供应商标识。
type ProviderID string

const (
	GLM      ProviderID = "glm" // 默认推荐
	DeepSeek ProviderID = "deepseek"
	Claude   ProviderID = "claude"
	OpenAI   ProviderID = "openai"
	Ollama   ProviderID = "ollama" // 完全离线档
)

// DefaultProvider 是首次启动时默认选中的供应商。
const DefaultProvider = DeepSeek

// 设置键：密钥只存本机 SQLite，不进代码、不进日志。
const (
	SettingProvider = "llm.provider"
	SettingAPIKey   = "llm.apiKey"
	SettingBaseURL  = "llm.baseURL"
	SettingModel    = "llm.model"
)

// Provider 是一个供应商的静态描述（不含任何密钥）。
type Provider struct {
	ID             ProviderID `json:"id"`
	Label          string     `json:"label"`
	DefaultModel   string     `json:"defaultModel"`
	DefaultBaseURL string     `json:"defaultBaseUrl"`
	// ChatCompletionsOnly 保留供设置页/API 描述供应商能力。当前非 Claude
	// 供应商全部走 completions（Chat Completions），该字段不参与构造。
	ChatCompletionsOnly bool `json:"chatCompletionsOnly"`
	// Anthropic 为 true 时走 anthropicmodel，其余走 completions。
	Anthropic bool `json:"anthropic"`
}

// Registry 保存各供应商的默认描述。
type Registry struct {
	providers map[ProviderID]Provider
}

// NewRegistry 返回内置的供应商表。DeepSeek 是当前默认档；本地开源模型档保留在
// Ollama，具体模型由用户在本机运行后再填，不在代码里预置未经本机验证的模型名。
func NewRegistry() *Registry {
	return &Registry{providers: map[ProviderID]Provider{
		GLM: {ID: GLM, Label: "GLM（智谱）", ChatCompletionsOnly: true},
		DeepSeek: {
			ID:                  DeepSeek,
			Label:               "DeepSeek",
			DefaultModel:        "deepseek-flash",
			DefaultBaseURL:      "https://api.deepseek.com",
			ChatCompletionsOnly: true,
		},
		Claude: {ID: Claude, Label: "Claude", Anthropic: true},
		OpenAI: {ID: OpenAI, Label: "OpenAI"},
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

// List 按固定顺序返回全部供应商的静态描述，供设置页展示。
func (r *Registry) List() []Provider {
	order := []ProviderID{DeepSeek, GLM, Claude, OpenAI, Ollama}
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
// 实现时遵守 docs/design.md §7：
//  1. 非 Claude 供应商使用 completions，它只发送 Chat Completions 请求；
//     DeepSeek 显式带 completions.DeepSeek 方言，推理内容按供应商要求回放；
//  2. BaseURL 指向第三方时 apiKey 必须非空，避免 SDK 回退读取
//     OPENAI_API_KEY 并把它发给第三方；
//  3. Claude 走 anthropicmodel，当前阶段尚未接入。
func (r *Registry) Build(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) (model.LLM, error) {
	return r.BuildWithOptions(ctx, id, apiKey, baseURL, modelName, BuildOptions{})
}

// BuildOptions 是 BuildWithOptions 的可选构建参数。
type BuildOptions struct {
	// DisableReasoning 让模型为短任务（例如会话标题）不产生思考内容。
	// 目前会为 DeepSeek 发送 reasoning_effort=none；不支持该开关的供应商
	// 保持原有行为。
	DisableReasoning bool
}

// BuildWithOptions 按供应商与密钥构造模型，并可选地关闭推理。
func (r *Registry) BuildWithOptions(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string, opts BuildOptions) (model.LLM, error) {
	p, ok := r.providers[id]
	if !ok {
		return nil, fmt.Errorf("ark/llm: 未知供应商 %q", id)
	}
	if p.Anthropic {
		return nil, fmt.Errorf("%w：Claude 供应商尚未接入", ErrNotImplemented)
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
	if id == DeepSeek {
		// DeepSeek 思维模式要求助手历史回传 reasoning_content，否则报 400。
		cfg.Dialect = completions.DeepSeek
	}
	if opts.DisableReasoning && id == DeepSeek {
		// DeepSeek 默认会先产生 reasoning_content。标题这类短任务只有
		// 很少的输出 token，若不关闭推理，预算会全部花在思考上，正文为空。
		cfg.ExtraBody = map[string]any{"reasoning_effort": "none"}
	}
	_ = ctx // completions.New 不需要上下文；预留接口兼容性。
	// adk-utils-go v1.5.0 joins streamed answer deltas with newlines in its final
	// response. Live output uses the partial responses, but ADK persists only the
	// final one, so history reload and later prompts would show those extra
	// newlines. Repair that final response before the runner sees it.
	return &streamTextModel{LLM: completions.New(cfg)}, nil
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
