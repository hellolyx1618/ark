package tools

import (
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"
)

// Definition 是一个工具在注册层的声明：名字、描述、只读属性和 handler
// 放在一起，Build 负责把声明变成 ADK tool.Tool。
type Definition interface {
	Name() string
	ReadOnly() bool
	Build() (adktool.Tool, error)
}

type definition[Args, Result any] struct {
	name, description string
	readOnly          bool
	handler           func(adkagent.Context, Args) (Result, error)
}

func define[Args, Result any](name, description string, readOnly bool,
	handler func(adkagent.Context, Args) (Result, error)) Definition {
	return definition[Args, Result]{
		name: name, description: description, readOnly: readOnly, handler: handler,
	}
}

func (d definition[Args, Result]) Name() string   { return d.name }
func (d definition[Args, Result]) ReadOnly() bool { return d.readOnly }

func (d definition[Args, Result]) Build() (adktool.Tool, error) {
	const retryDelay = 100 * time.Millisecond
	handler := func(ctx adkagent.Context, args Args) (Result, error) {
		result, err := d.handler(ctx, args)
		// 只有只读工具遇到 retryable 错误才自动重试一次；写操作不重试。
		if err == nil || !d.readOnly || !ClassifyError(err).Retryable {
			return result, err
		}
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, err
		case <-timer.C:
		}
		return d.handler(ctx, args)
	}
	tl, err := functiontool.New(functiontool.Config{
		Name: d.name, Description: d.description,
	}, handler)
	if err != nil {
		return nil, err
	}
	return &definedTool{Tool: tl, readOnly: d.readOnly}, nil
}

// definedTool 保留 ADK tool.Tool 的全部能力，同时让 OnToolError 能找到
// 声明的只读属性，不必再按工具名查表。
type definedTool struct {
	adktool.Tool
	readOnly bool
}

func (t *definedTool) ReadOnly() bool { return t.readOnly }

// Declaration 和 Run 转发给 functiontool 的实现。ADK 的执行流通过
// Declaration / Run 这两个方法识别可调用工具；只嵌 tool.Tool 接口不够。
func (t *definedTool) Declaration() *genai.FunctionDeclaration {
	return t.Tool.(interface {
		Declaration() *genai.FunctionDeclaration
	}).Declaration()
}

func (t *definedTool) Run(ctx adkagent.Context, args any) (map[string]any, error) {
	return t.Tool.(interface {
		Run(adkagent.Context, any) (map[string]any, error)
	}).Run(ctx, args)
}

func (t *definedTool) ProcessRequest(ctx adkagent.Context, req *adkmodel.LLMRequest) error {
	return toolutils.PackTool(req, t)
}

func build(defs ...Definition) ([]adktool.Tool, error) {
	out := make([]adktool.Tool, 0, len(defs))
	for _, d := range defs {
		tl, err := d.Build()
		if err != nil {
			return nil, err
		}
		out = append(out, tl)
	}
	return out, nil
}
