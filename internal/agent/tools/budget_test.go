package tools

import (
	"encoding/json"
	"testing"

	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
)

// TestToolDefinitionsStayCompact 防止工具描述继续膨胀。工具定义会随每轮
// 模型请求重复发送，新增文案前先合并已有规则，确实需要加长时同步提高预算并
// 在评审里说明原因。
func TestToolDefinitionsStayCompact(t *testing.T) {
	catalog := NewTools(ToolDeps{
		Photos:         new(service.PhotoService),
		Imports:        new(service.ImportService),
		WorkspaceFiles: new(service.WorkspaceFileService),
		ContextFiles:   &contextfiles.Store{},
		Settings:       new(service.SettingsService),
		Artifacts:      new(service.ArtifactService),
	})
	tools, err := catalog.Tools()
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, tl := range tools {
		declaration, ok := tl.(interface {
			Declaration() *genai.FunctionDeclaration
		})
		if !ok {
			t.Fatalf("工具 %s 没有可计量的声明", tl.Name())
		}
		d := declaration.Declaration()
		var parameters any
		if d.Parameters != nil {
			parameters = d.Parameters
		} else {
			parameters = d.ParametersJsonSchema
		}
		raw, err := json.Marshal(map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        d.Name,
				"description": d.Description,
				"parameters":  parameters,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		total += len(raw)
	}
	// 2026-12 精简后约 10.5KB；新增 list_directory / glob / grep 三个只读检索工具
	// 后约 12KB；再给全部内置工具加上展示用 _description 参数后约 13.5KB，
	// 预算放宽到 14000，明显回退仍会被测试拦住。
	if total > 14000 {
		t.Fatalf("工具定义总长 %d 字节，预算 14000；请合并重复描述而不是继续加长", total)
	}
}
