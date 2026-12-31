package agent

import (
	"encoding/json"
	"math"
	"sync"
	"unicode"

	"google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"

	"github.com/hellolyx1618/ark/internal/domain"
)

// contextUsageWeights 是一次模型请求三部分文本的相对 token 权重。
type contextUsageWeights struct {
	system   float64
	tools    float64
	messages float64
}

// contextUsageTracker 在 BeforeModel 里记录一次请求的三部分权重，
// 模型返回 PromptTokenCount 后按比例校准成该次请求的三部分估算。
type contextUsageTracker struct {
	mu      sync.Mutex
	weights contextUsageWeights
}

func newContextUsageTracker() *contextUsageTracker {
	return &contextUsageTracker{}
}

// BeforeModel 挂载在 llmagent 的 BeforeModelCallbacks 上。插件回调先运行，
// 所以此时 req 已包含宿主上下文、系统提示词与完整工具声明。
func (t *contextUsageTracker) BeforeModel(_ agent.Context, req *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
	if t == nil {
		return nil, nil
	}
	w := estimateContextWeights(req)
	t.mu.Lock()
	t.weights = w
	t.mu.Unlock()
	return nil, nil
}

// AfterModel 把本次请求的分项写进模型响应的 CustomMetadata。ADK 随后把该响应
// 作为事件落库，界面取最近一次带分项的事件即可还原当前上下文构成。
func (t *contextUsageTracker) AfterModel(_ agent.Context, resp *adkmodel.LLMResponse, respErr error) (*adkmodel.LLMResponse, error) {
	if t == nil || respErr != nil || resp == nil || resp.Partial || resp.UsageMetadata == nil {
		return nil, nil
	}
	bd, ok := t.Calibrate(int64(resp.UsageMetadata.PromptTokenCount))
	if !ok {
		return nil, nil
	}
	if resp.CustomMetadata == nil {
		resp.CustomMetadata = map[string]any{}
	}
	resp.CustomMetadata[domain.ContextBreakdownCustomMetadataKey] = map[string]any{
		"system":   bd.System,
		"tools":    bd.Tools,
		"messages": bd.Messages,
	}
	return nil, nil
}

// Calibrate 用模型实际上报的 PromptTokenCount 把三部分权重换算成 token；
// 三项之和等于 promptTokens。没有请求权重时返回 false。
func (t *contextUsageTracker) Calibrate(promptTokens int64) (domain.ContextUsageBreakdown, bool) {
	if t == nil || promptTokens <= 0 {
		return domain.ContextUsageBreakdown{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	w := t.weights
	total := w.system + w.tools + w.messages
	if total <= 0 {
		return domain.ContextUsageBreakdown{}, false
	}
	system := int64(math.Round(float64(promptTokens) * w.system / total))
	tools := int64(math.Round(float64(promptTokens) * w.tools / total))
	messages := promptTokens - system - tools
	if messages < 0 {
		messages = 0
	}
	return domain.ContextUsageBreakdown{System: system, Tools: tools, Messages: messages}, true
}

// estimateContextWeights 从最终发给模型的 LLMRequest 估算三部分文本量。
// 系统提示词取 Config.SystemInstruction，工具定义取 Config.Tools 的声明
// JSON，对话消息取 Contents（含压缩摘要与工具结果）。
func estimateContextWeights(req *adkmodel.LLMRequest) contextUsageWeights {
	if req == nil {
		return contextUsageWeights{}
	}
	var system string
	if req.Config != nil && req.Config.SystemInstruction != nil {
		for _, part := range req.Config.SystemInstruction.Parts {
			if part != nil {
				system += part.Text
			}
		}
	}
	var tools string
	if req.Config != nil && len(req.Config.Tools) > 0 {
		if b, err := json.Marshal(req.Config.Tools); err == nil {
			tools = string(b)
		}
	}
	var messages string
	if len(req.Contents) > 0 {
		if b, err := json.Marshal(req.Contents); err == nil {
			messages = string(b)
		}
	}
	return contextUsageWeights{
		system:   estimateRequestTokens(system),
		tools:    estimateRequestTokens(tools),
		messages: estimateRequestTokens(messages),
	}
}

// estimateRequestTokens 用 CJK 与 ASCII 的混合规则估算文本 token 数：
// 中日韩字符约 1 token/字，其余约 4 字符/token。它只用于三部分之间的
// 相对比例，最终绝对值会按模型上报的 PromptTokenCount 校准。
func estimateRequestTokens(s string) float64 {
	var n float64
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			n++
		} else {
			n += 0.25
		}
	}
	return n
}
