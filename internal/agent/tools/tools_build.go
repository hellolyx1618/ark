package tools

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
func (t *Tools) Build() ([]tool.Tool, error) {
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
	if t.workspaceFiles != nil || t.contextFiles != nil {
		tools, err := t.buildFileTools()
		if err != nil {
			return nil, err
		}
		all = append(all, tools...)
	}
	if t.contextFiles != nil {
		memoryTool, err := newTool(ToolMemory,
			"维护长期记忆和用户档案。每个条目是一个顶层 Markdown 列表项（含缩进子项），例如以“- ”开头。action：add 追加一条；replace 用 old_text 的全文唯一匹配定位一条，再把整条替换为 content；remove 用同样方式定位并删除整条。add 和 replace 的 content 都必须是一条完整的顶层 Markdown 列表项，不能是普通段落或多条。old_text 不必是完整条目，只需全文唯一且落在这一条内。target 默认 memory（MEMORY.md），也可为 user（USER.md）。文件有严格字符上限，超限会报错，不会自动截断或摘要；满了先用 replace/remove 整合。只有用户明确要求“记住 / 修改 / 忘记”时才修改，不要主动写入。",
			t.Memory)
		if err != nil {
			return nil, err
		}
		all = append(all, memoryTool)
	}
	if t.workspaceFiles != nil {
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
