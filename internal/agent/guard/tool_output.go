package guard

import (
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
