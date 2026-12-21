package agent

import (
	"time"

	"ark/internal/agent/guard"
)

// RunPolicy 是单轮运行的预算。字段为零时不启用对应预算；NewRunner 会填入默认值。
type RunPolicy struct {
	// WallClock 是一轮从开始到结束的总时长上限。
	WallClock time.Duration
	// MaxLLMCalls 是一轮最多允许多少次模型调用，由 ADK 的 RunConfig 执行。
	MaxLLMCalls int
	guard.Policy
}

const (
	DefaultWallClock   = time.Hour
	DefaultMaxLLMCalls = 30
)

func defaultRunPolicy() RunPolicy {
	return RunPolicy{
		WallClock:   DefaultWallClock,
		MaxLLMCalls: DefaultMaxLLMCalls,
		Policy:      guard.DefaultPolicy(),
	}
}
