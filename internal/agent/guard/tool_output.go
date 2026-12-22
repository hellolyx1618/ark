package guard

import (
	"encoding/json"
	"fmt"
	"sync"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
)

// ToolOutputGuard 是跨工具的输出护栏：每次工具调用结束后、结果写入
// FunctionResponse 之前执行。返回 true 表示用 replacement 替换当前结果；
// 返回 false 表示不修改。普通工具错误此时已经由 OnToolError 转成
// 结构化错误，所以护栏看到的也是模型最终会看到的结果。
type ToolOutputGuard func(
	ctx adkagent.Context,
	t adktool.Tool,
	args, result map[string]any,
) (replacement map[string]any, changed bool)

// ToolOutputGuards 按顺序执行所有跨工具输出护栏，每个护栏看到前一个护栏
// 修改后的结果。有状态的护栏按本轮 invocation 创建，并自行保证并发安全。
type ToolOutputGuards []ToolOutputGuard

// NewToolOutputGuards 返回本轮跨工具输出护栏；maxBytes 为 0 时不启用。
func NewToolOutputGuards(maxBytes int) ToolOutputGuards {
	if maxBytes <= 0 {
		return nil
	}
	return ToolOutputGuards{NewToolOutputBudget(maxBytes).Guard}
}

func (gs ToolOutputGuards) AfterTool(
	ctx adkagent.Context,
	t adktool.Tool,
	args, result map[string]any,
	_ error,
) (map[string]any, error) {
	current := result
	changedAny := false
	for _, guard := range gs {
		if guard == nil {
			continue
		}
		out, changed := guard(ctx, t, args, current)
		if !changed {
			continue
		}
		current = out
		changedAny = true
	}
	if !changedAny {
		return nil, nil
	}
	return current, nil
}

// DefaultToolOutputBudgetBytes 是一轮 invocation 内所有工具结果累计的
// 序列化字节上限。
const DefaultToolOutputBudgetBytes = 128 << 10

// ToolOutputBudget 是一个跨工具输出护栏的例子：按 JSON 序列化后的字节数
// 累计本轮所有工具结果，超出总量预算后用提示替换本次结果，避免继续占用
// 模型上下文。它属于一轮 invocation。
type ToolOutputBudget struct {
	mu        sync.Mutex
	maxBytes  int
	usedBytes int
}

func NewToolOutputBudget(maxBytes int) *ToolOutputBudget {
	return &ToolOutputBudget{maxBytes: maxBytes}
}

func (b *ToolOutputBudget) Guard(_ adkagent.Context, t adktool.Tool, _, result map[string]any) (map[string]any, bool) {
	if b == nil || b.maxBytes <= 0 {
		return nil, false
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, false
	}
	size := len(raw)

	b.mu.Lock()
	used := b.usedBytes
	if used+size <= b.maxBytes {
		b.usedBytes += size
		b.mu.Unlock()
		return nil, false
	}
	b.mu.Unlock()

	name := ""
	if t != nil {
		name = t.Name()
	}
	return map[string]any{
		"truncated":      true,
		"reason":         "tool_output_budget_exceeded",
		"tool":           name,
		"original_bytes": size,
		"used_bytes":     used,
		"hint": fmt.Sprintf(
			"本次工具输出会让本轮累计超过 %d 字节上限（已用 %d 字节）。请基于已有结果回答，或缩小查询范围。",
			b.maxBytes, used,
		),
	}, true
}
