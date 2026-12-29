// Package guard 提供单轮 Agent 运行期间的工具调用护栏。
package guard

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	adkagent "google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
)

// ToolBudgetPolicy 是工具调用护栏的限制；字段为零时不启用对应限制。
type ToolBudgetPolicy struct {
	// MaxToolCalls 是一轮最多允许多少次工具调用。
	MaxToolCalls int
	// MaxSameToolCall 是同一工具、同一参数最多允许调用的次数，包含第一次。
	MaxSameToolCall int
	// MaxToolErrorStreak 是工具连续失败的上限。
	MaxToolErrorStreak int
	// MaxOutputBytes 是一轮所有工具结果累计的序列化字节上限；为 0 时关闭。
	// 由 NewToolOutputGuards 执行，不参与 ToolBudgetGuard 的计数检查。
	MaxOutputBytes int
}

const (
	DefaultMaxToolCalls       = 40
	DefaultMaxSameToolCall    = 3
	DefaultMaxToolErrorStreak = 3
)

// DefaultToolBudgetPolicy 返回默认的工具护栏限制。
func DefaultToolBudgetPolicy() ToolBudgetPolicy {
	return ToolBudgetPolicy{
		MaxToolCalls:       DefaultMaxToolCalls,
		MaxSameToolCall:    DefaultMaxSameToolCall,
		MaxToolErrorStreak: DefaultMaxToolErrorStreak,
		MaxOutputBytes:     DefaultToolOutputBudgetBytes,
	}
}

var (
	ErrToolCallBudgetExceeded  = errors.New("本轮工具调用次数已达上限，已停止。")
	ErrToolLoopDetected        = errors.New("检测到重复的工具调用，已停止。")
	ErrToolErrorStreakExceeded = errors.New("工具连续失败次数过多，已停止。")
)

// ToolBudgetGuard 是本轮的工具调用护栏：限制工具调用总数、同一调用的重复次数
// 和连续失败次数。它只属于本轮 invocation；触发时记下终止原因，并在下一次
// 模型调用前通过 BeforeModelCallback 结束 run。
type ToolBudgetGuard struct {
	mu sync.Mutex

	maxToolCalls   int
	maxSameCall    int
	maxErrorStreak int

	toolCalls     int
	sameCallCount map[[32]byte]int
	errorStreak   int
	stopErr       error
}

func NewToolBudgetGuard(policy ToolBudgetPolicy) *ToolBudgetGuard {
	return &ToolBudgetGuard{
		maxToolCalls:   policy.MaxToolCalls,
		maxSameCall:    policy.MaxSameToolCall,
		maxErrorStreak: policy.MaxToolErrorStreak,
		sameCallCount:  map[[32]byte]int{},
	}
}

// BeforeModel 在每轮模型调用前检查 guard 是否已经触发；触发后返回哨兵错误，
// ADK 会把它作为这一轮的运行错误结束。
func (g *ToolBudgetGuard) BeforeModel(_ adkagent.Context, _ *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopErr != nil {
		return nil, g.stopErr
	}
	return nil, nil
}

func (g *ToolBudgetGuard) BeforeTool(_ adkagent.Context, t adktool.Tool, args map[string]any) (map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopErr != nil {
		return nil, g.stopErr
	}
	g.toolCalls++
	if g.maxToolCalls > 0 && g.toolCalls > g.maxToolCalls {
		g.stopErr = ErrToolCallBudgetExceeded
		return nil, g.stopErr
	}
	if g.maxSameCall > 0 {
		key := callKey(t.Name(), args)
		g.sameCallCount[key]++
		if g.sameCallCount[key] > g.maxSameCall {
			g.stopErr = ErrToolLoopDetected
			return nil, g.stopErr
		}
	}
	return nil, nil
}

func (g *ToolBudgetGuard) AfterTool(_ adkagent.Context, _ adktool.Tool, _ map[string]any, result map[string]any, err error) (map[string]any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopErr != nil {
		return nil, nil
	}
	if err != nil || result["error"] != nil {
		g.errorStreak++
		if g.maxErrorStreak > 0 && g.errorStreak >= g.maxErrorStreak {
			g.stopErr = ErrToolErrorStreakExceeded
		}
	} else {
		g.errorStreak = 0
	}
	return nil, nil
}

// callKey 用工具名 + 规范化 JSON 参数生成指纹。encoding/json 会对 map
// 的 key 排序，所以相同参数的不同键顺序得到同一个指纹。
func callKey(name string, args map[string]any) [32]byte {
	raw, err := json.Marshal(args)
	if err != nil {
		// 参数本来来自模型生成的 JSON，正常不会失败；保底仍要得到稳定指纹。
		raw = []byte(fmt.Sprintf("%v", args))
	}
	h := sha256.New()
	h.Write([]byte(name))
	h.Write([]byte{0})
	h.Write(raw)
	var key [32]byte
	copy(key[:], h.Sum(nil))
	return key
}
