package guard

import (
	"errors"
	"fmt"
	"sync"

	adkagent "google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/usage"
)

// ErrTokenBudgetExceeded 表示一轮累计 token 用量超过策略上限。
var ErrTokenBudgetExceeded = errors.New("本轮 token 预算已用尽，已停止。")

// TokenBudgetGuard 在单轮 invocation 内累计 token 用量并在超限时拦截后续调用。
// 用量由事件流调用方统一通过 AddUsage 计入（主模型、压缩摘要与标题等旁路调用
// 共用 usage.TurnUsage 口径），超过 MaxTokens 后通过 BeforeModel / BeforeTool
// 结束本轮，不再发起模型调用或执行工具；触发当次的模型响应仍完整返回，不丢弃
// 已经生成的正文。MaxTokens <= 0 时不启用预算检查。
type TokenBudgetGuard struct {
	mu        sync.Mutex
	maxTokens int
	used      int64
	stopErr   error
}

func NewTokenBudgetGuard(maxTokens int) *TokenBudgetGuard {
	return &TokenBudgetGuard{maxTokens: maxTokens}
}

// BeforeModel 在每次模型调用前检查预算是否已经耗尽。
func (g *TokenBudgetGuard) BeforeModel(_ adkagent.Context, _ *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopErr != nil {
		return nil, g.stopErr
	}
	return nil, nil
}

// BeforeTool 在预算耗尽后直接拦住工具调用，避免继续做无用的工具执行。
func (g *TokenBudgetGuard) BeforeTool(_ adkagent.Context, _ adktool.Tool, _ map[string]any) (map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopErr != nil {
		return nil, g.stopErr
	}
	return nil, nil
}

// AddUsage 把一条完整事件的用量计入本轮；调用方需跳过 partial 分片避免重复计数。
func (g *TokenBudgetGuard) AddUsage(u *genai.GenerateContentResponseUsageMetadata) {
	if u == nil {
		return
	}
	g.AddTurnUsage(usage.FromGenaiMetadata(u, nil))
}

// AddTurnUsage 把一次归一化后的模型调用用量计入本轮预算。
func (g *TokenBudgetGuard) AddTurnUsage(u usage.TurnUsage) {
	g.Seed(u.Total())
}

// Seed 把本次运行之前已经花掉的 token 计入预算（如审批恢复前的逻辑轮次用量）。
func (g *TokenBudgetGuard) Seed(tokens int64) {
	if g == nil || g.maxTokens <= 0 || tokens <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.used += tokens
	// 停止原因在首次超限时锁定，后续用量仍继续累计，便于核对实际花费。
	if g.stopErr == nil && g.used >= int64(g.maxTokens) {
		g.stopErr = fmt.Errorf("%w（已用 %d / 上限 %d tokens）", ErrTokenBudgetExceeded, g.used, g.maxTokens)
	}
}

// UsedTokens 返回本轮已累计的 token 用量。
func (g *TokenBudgetGuard) UsedTokens() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.used
}

// TokenUsageTotal 与用量归一化共用同一口径：优先用服务商上报的总量，
// 缺失时把输入、输出、思考与工具输入四项相加，兼容不填 TotalTokenCount 的接口。
func TokenUsageTotal(u *genai.GenerateContentResponseUsageMetadata) int64 {
	return usage.FromGenaiMetadata(u, nil).Total()
}
