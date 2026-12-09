// Package llm 是对话模型的薄供应商注册表。
//
// 这里不含任何协议代码：协议实现直接用 adk-go 内置的
// model/openaimodel 与 model/anthropicmodel（两者均标注 EXPERIMENTAL）。
// 四条接入硬约束见 docs/design.md §7。
package llm

import (
	"context"
	"errors"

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

// DefaultProvider 是首次启动时的推荐供应商。
const DefaultProvider = GLM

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

// NewRegistry 返回内置的供应商表。
func NewRegistry() *Registry {
	// TODO(M3): 补全各供应商的默认模型名与 BaseURL（以官方文档为准，不凭记忆填写）。
	return &Registry{providers: map[ProviderID]Provider{
		GLM:      {ID: GLM, Label: "GLM（智谱）", ChatCompletionsOnly: true},
		DeepSeek: {ID: DeepSeek, Label: "DeepSeek", ChatCompletionsOnly: true},
		Claude:   {ID: Claude, Label: "Claude", Anthropic: true},
		OpenAI:   {ID: OpenAI, Label: "OpenAI"},
		Ollama:   {ID: Ollama, Label: "Ollama（本地）", ChatCompletionsOnly: true},
	}}
}

// List 返回全部供应商的静态描述。
func (r *Registry) List() []Provider { return nil }

// Build 按供应商与密钥构造一个 adk-go 模型实例。
//
// 实现时必须遵守（见 docs/design.md §7）：
//  1. ChatCompletionsOnly 的供应商显式设置 openaimodel.APIChatCompletions；
//  2. BaseURL 指向第三方时 apiKey 必须非空，否则返回 ErrAPIKeyRequired——
//     openaimodel 在 Key 为空时会回退读取环境变量 OPENAI_API_KEY 并发给该 BaseURL；
//  3. Anthropic 供应商走 anthropicmodel.NewModel，其余走 openaimodel.NewModel。
func (r *Registry) Build(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) (model.LLM, error) {
	return nil, ErrNotImplemented
}
