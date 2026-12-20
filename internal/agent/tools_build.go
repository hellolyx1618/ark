package agent

import (
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// newTool 把统一签名的工具处理函数适配成 ADK functiontool。
// 注册层只负责协议转换，不在这里做参数校验或业务判断。
func newTool[Args, Result any](name, description string, run func(agent.Context, Args) (Result, error)) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: name, Description: description}, run)
}

// buildTools 汇总各领域的工具。依赖缺失的领域直接不暴露对应工具。
func (t *Tools) buildTools() ([]tool.Tool, error) {
	if t == nil {
		return nil, nil
	}
	var all []tool.Tool
	if t.photos != nil {
		tools, err := t.buildPhotoTools()
		if err != nil {
			return nil, err
		}
		all = append(all, tools...)
	}
	if t.files != nil || t.personal != nil {
		tools, err := t.buildFileTools()
		if err != nil {
			return nil, err
		}
		all = append(all, tools...)
	}
	if t.files != nil {
		tools, err := t.buildImageTools()
		if err != nil {
			return nil, err
		}
		all = append(all, tools...)
	}
	if t.imports != nil {
		tools, err := t.buildImportTaskTools()
		if err != nil {
			return nil, err
		}
		all = append(all, tools...)
	}
	return all, nil
}
