package mcp

import (
	"google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	arktool "github.com/hellolyx1618/ark/internal/tool"
)

// runnableMCPTool 是 ADK mcpTool 实现的本地接口。MCP 工具都能声明并 Run，
// 但我们只需要这两个方法，避免依赖未导出内部接口。
type runnableMCPTool interface {
	adktool.Tool
	Declaration() *genai.FunctionDeclaration
	Run(ctx agent.Context, args any) (map[string]any, error)
}

// serverToolset 把某个 server 缓存下来的原始 MCP 工具按当前工具白名单过滤，
// 加上 <serverID>_ 前缀。审批、超时与重试由外层的 tool.ManagedToolset 统一注入，
// 这里只负责工具面的过滤和改名。
//
// 工具对象在连接时从 mcptoolset 取一次并缓存，避免每个模型请求都重新 tools/list。
type serverToolset struct {
	serverID string
	tools    []adktool.Tool
	exposed  map[string]string // 原始工具名 → 暴露给模型的工具名
	enabled  map[string]bool   // 原始工具名 → 是否启用；nil 表示全部
}

func newServerToolset(serverID string, tools []adktool.Tool, exposed map[string]string, enabled map[string]bool) adktool.Toolset {
	return &serverToolset{serverID: serverID, tools: tools, exposed: exposed, enabled: enabled}
}

func (s *serverToolset) Name() string { return "mcp_" + s.serverID }

func (s *serverToolset) Tools(_ agent.ReadonlyContext) ([]adktool.Tool, error) {
	out := make([]adktool.Tool, 0, len(s.tools))
	for _, t := range s.tools {
		if t == nil {
			continue
		}
		raw := t.Name()
		if s.enabled != nil && !s.enabled[raw] {
			continue
		}
		rt, ok := t.(runnableMCPTool)
		if !ok {
			continue
		}
		name := s.exposed[raw]
		if name == "" {
			continue
		}
		out = append(out, &exposedTool{
			inner:       rt,
			serverID:    s.serverID,
			rawName:     raw,
			exposedName: name,
		})
	}
	return out, nil
}

// mcpDisplayArg 与内置工具共用宿主约定的展示字段名，避免与远端常见参数撞名。
const mcpDisplayArg = arktool.DisplayArgName

const mcpDisplayArgSchema = arktool.DisplayArgDescription

// exposedTool 让一个 MCP 工具以 <serverID>_<raw> 的名字暴露给模型。
// 真正的执行治理（审批/超时/重试）由外层的 ManagedTool 负责。
type exposedTool struct {
	inner       runnableMCPTool
	serverID    string
	rawName     string
	exposedName string
}

func (t *exposedTool) Name() string        { return t.exposedName }
func (t *exposedTool) Description() string { return t.inner.Description() }
func (t *exposedTool) IsLongRunning() bool { return t.inner.IsLongRunning() }

func (t *exposedTool) Declaration() *genai.FunctionDeclaration {
	decl := t.inner.Declaration()
	if decl == nil {
		return nil
	}
	clone := *decl
	clone.Name = t.exposedName
	clone.ParametersJsonSchema = withDisplayArgSchema(decl.ParametersJsonSchema)
	return &clone
}

// withDisplayArgSchema 在 MCP 工具的 JSON Schema 里补一个可选的展示字段，
// 不改动缓存的原始 schema，也不把它加入 required；字段已存在时原样返回。
func withDisplayArgSchema(schema any) any {
	m, ok := schema.(map[string]any)
	if !ok {
		return schema
	}
	props, _ := m["properties"].(map[string]any)
	if _, exists := props[mcpDisplayArg]; exists {
		return schema
	}
	clone := make(map[string]any, len(m)+1)
	for k, v := range m {
		clone[k] = v
	}
	newProps := make(map[string]any, len(props)+1)
	for k, v := range props {
		newProps[k] = v
	}
	newProps[mcpDisplayArg] = map[string]any{
		"type":        "string",
		"description": mcpDisplayArgSchema,
	}
	clone["properties"] = newProps
	return clone
}

// ProcessRequest 把改名后的自己放进 LLM 请求，否则 ADK 会用原名直接调用底层工具。
func (t *exposedTool) ProcessRequest(_ agent.Context, req *adkmodel.LLMRequest) error {
	return toolutils.PackTool(req, t)
}

// SanitizeDisplayArgs 交给外层 ManagedTool 在审批与执行前移除展示字段。
func (t *exposedTool) SanitizeDisplayArgs(args any) any {
	return stripDisplayArg(args)
}

// Run 直接调用底层 MCP 工具；审批等治理由外层 ManagedTool 完成。
func (t *exposedTool) Run(ctx agent.Context, args any) (map[string]any, error) {
	return t.inner.Run(ctx, stripDisplayArg(args))
}

func stripDisplayArg(args any) any {
	m, ok := args.(map[string]any)
	if !ok {
		return args
	}
	if _, exists := m[mcpDisplayArg]; !exists {
		return args
	}
	clone := make(map[string]any, len(m)-1)
	for k, v := range m {
		if k != mcpDisplayArg {
			clone[k] = v
		}
	}
	return clone
}
