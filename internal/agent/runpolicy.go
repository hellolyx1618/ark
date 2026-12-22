package agent

import (
	"time"

	"github.com/hellolyx1618/ark/internal/agent/guard"
)

// RunPolicy 是单轮运行的预算。字段为零时不启用对应预算；NewRunner 会填入默认值。
type RunPolicy struct {
	// WallClock 是一轮从开始到结束的总时长上限。
	WallClock time.Duration
	// MaxLLMCalls 是一轮最多允许多少次模型调用，由 ADK 的 RunConfig 执行。
	MaxLLMCalls int
	// MaxToolOutputBytes 是一轮所有工具结果累计的序列化字节上限；为 0 时关闭。
	MaxToolOutputBytes int
	// ToolBudget 是工具调用护栏的限制。
	ToolBudget guard.ToolBudgetPolicy
}

const (
	DefaultWallClock          = time.Hour
	DefaultMaxLLMCalls        = 30
	DefaultMaxToolOutputBytes = guard.DefaultToolOutputBudgetBytes
)

func defaultRunPolicy() RunPolicy {
	return RunPolicy{
		WallClock:          DefaultWallClock,
		MaxLLMCalls:        DefaultMaxLLMCalls,
		MaxToolOutputBytes: DefaultMaxToolOutputBytes,
		ToolBudget:         guard.DefaultToolBudgetPolicy(),
	}
}
