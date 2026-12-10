// Package llm 是对话模型的薄供应商注册表。
//
// 这里不含任何协议代码：协议实现直接用 adk-go 内置的
// model/openaimodel 与 model/anthropicmodel（两者均标注 EXPERIMENTAL）。
// 四条接入硬约束见 docs/design.md §7。
package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/openaimodel"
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
	// ChatCompletionsOnly 为 true 时，必须显式选择 Chat Completions API：
	// openaimodel 默认走 Responses API，而这些供应商多数只实现 Chat Completions。
	ChatCompletionsOnly bool `json:"chatCompletionsOnly"`
	// Anthropic 为 true 时走 anthropicmodel，其余走 openaimodel。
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
			DefaultModel:        "deepseek-v4-flash",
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
//  1. ChatCompletionsOnly 的供应商显式设置 openaimodel.APIChatCompletions；
//  2. BaseURL 指向第三方时 apiKey 必须非空，避免 openaimodel 回退读取
//     OPENAI_API_KEY 并把它发给第三方；
//  3. Claude 走 anthropicmodel，当前阶段尚未接入；其余走 openaimodel。
func (r *Registry) Build(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) (model.LLM, error) {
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
	if baseURL == "" {
		baseURL = p.DefaultBaseURL
	}
	if modelName == "" {
		return nil, fmt.Errorf("ark/llm: 供应商 %q 缺少模型名", id)
	}
	isLocal := strings.HasPrefix(baseURL, "http://localhost") || strings.HasPrefix(baseURL, "http://127.0.0.1")
	if isLocal && id == Ollama && apiKey == "" {
		// OpenAI 客户端要求 apiKey 非空；Ollama 本地服务忽略它。
		apiKey = "ollama"
	}
	if !isLocal && apiKey == "" && (id != OpenAI || baseURL != "") {
		// 第三方供应商必须显式给 Key；OpenAI 自己且未改 BaseURL 时才允许走环境变量。
		return nil, ErrAPIKeyRequired
	}
	cfg := &openaimodel.ClientConfig{APIKey: apiKey, BaseURL: baseURL}
	if p.ChatCompletionsOnly || isLocal {
		cfg.API = openaimodel.APIChatCompletions
	}
	return openaimodel.NewModel(ctx, modelName, cfg)
}
