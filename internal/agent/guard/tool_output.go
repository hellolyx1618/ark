package guard

import (
	"encoding/json"
	"fmt"
	"sync"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/utils"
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

// ToolOutputProvenanceKey 是宿主给每条工具结果添加的来源标注字段。它位于
// 结果对象顶层，和工具原本的字段并列，不改变 result/output 等载荷的形状。
const ToolOutputProvenanceKey = "_provenance"

// ToolOutputProvenance 是统一标注来源的跨工具输出护栏：每条工具结果
// 的顶层加上 _provenance，声明它来自哪个工具、内容是不可信数据。
// 它没有每轮状态，按 invocation 构造一个实例即可。
type ToolOutputProvenance struct{}

func NewToolOutputProvenance() *ToolOutputProvenance {
	return &ToolOutputProvenance{}
}

// Guard 返回一个清洗过的副本：所有字符串值中的不可见字符被删掉，其它字段
// 语义保持不变。原始结果不会被修改；即使工具结果自带同名键也会被宿主标注
// 覆盖，不能由工具内容伪造来源。
func (*ToolOutputProvenance) Guard(_ adkagent.Context, t adktool.Tool, _, result map[string]any) (map[string]any, bool) {
	if result == nil || t == nil {
		return nil, false
	}
	out := make(map[string]any, len(result)+1)
	for k, v := range result {
		out[k] = cleanOutputValue(v)
	}
	out[ToolOutputProvenanceKey] = map[string]any{
		"source": "tool",
		"tool":   t.Name(),
		"trust":  "untrusted",
	}
	return out, true
}

// cleanOutputValue 递归清洗 JSON 形状的工具结果值。functiontool 的结果经过
// JSON 编解码，容器只可能是 map[string]any、[]any 这类形状。
func cleanOutputValue(value any) any {
	switch v := value.(type) {
	case string:
		return utils.CleanInvisibleText(v)
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cleanOutputValue(item)
		}
		return out
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cleanOutputValue(item)
		}
		return out
	case []string:
		if v == nil {
			return v
		}
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = utils.CleanInvisibleText(item)
		}
		return out
	default:
		return value
	}
}

// NewToolOutputGuards 返回本轮跨工具输出护栏：先总量预算，再统一给结果
// 标注来源。maxBytes <= 0 时预算护栏自己在 Guard 里放行。
func NewToolOutputGuards(maxBytes int) ToolOutputGuards {
	return ToolOutputGuards{
		NewToolOutputBudget(maxBytes).Guard,
		NewToolOutputProvenance().Guard,
	}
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
