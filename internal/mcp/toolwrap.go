package mcp

import (
	"fmt"
	"strings"

	"google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"
)

// runnableMCPTool 是 ADK mcpTool 实现的本地接口。MCP 工具都能声明并 Run，
// 但我们只需要这两个方法，避免依赖未导出内部接口。
type runnableMCPTool interface {
	adktool.Tool
	Declaration() *genai.FunctionDeclaration
	Run(ctx agent.Context, args any) (map[string]any, error)
}

// serverToolset 把某个 server 缓存下来的原始 MCP 工具按当前工具白名单过滤，
// 加上 <serverID>_ 前缀并包装人工审批。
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
		out = append(out, &approvedTool{
			inner:       rt,
			serverID:    s.serverID,
			rawName:     raw,
			exposedName: name,
		})
	}
	return out, nil
}

// approvedTool 给一个 MCP 工具加人工审批。Run 之前先请求确认，确认后才调用底层工具。
type approvedTool struct {
	inner       runnableMCPTool
	serverID    string
	rawName     string
	exposedName string
}

func (t *approvedTool) Name() string        { return t.exposedName }
func (t *approvedTool) Description() string { return t.inner.Description() }
func (t *approvedTool) IsLongRunning() bool { return t.inner.IsLongRunning() }

func (t *approvedTool) Declaration() *genai.FunctionDeclaration {
	decl := t.inner.Declaration()
	if decl == nil {
		return nil
	}
	clone := *decl
	clone.Name = t.exposedName
	return &clone
}

// ProcessRequest 把包装后的自己放进 LLM 请求，否则 ADK 可能直接调用底层的 mcpTool。
func (t *approvedTool) ProcessRequest(_ agent.Context, req *adkmodel.LLMRequest) error {
	return toolutils.PackTool(req, t)
}

func (t *approvedTool) Run(ctx agent.Context, args any) (map[string]any, error) {
	if confirmation := ctx.ToolConfirmation(); confirmation != nil {
		if !confirmation.Confirmed {
			return nil, fmt.Errorf("%w: %s", adktool.ErrConfirmationRejected, t.exposedName)
		}
		return t.inner.Run(ctx, args)
	}

	hint := fmt.Sprintf(
		"允许调用 MCP 工具 %s（server：%s，原始名：%s）？\n\n参数：%s",
		t.exposedName, t.serverID, t.rawName, summarizeArgs(args),
	)
	payload := map[string]any{
		"kind":   "mcp_tool",
		"server": t.serverID,
		"tool":   t.rawName,
		"name":   t.exposedName,
		"args":   args,
	}
	if err := ctx.RequestConfirmation(hint, payload); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %s", adktool.ErrConfirmationRequired, t.exposedName)
}

func sanitizeToolName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func exposedToolName(serverID, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("mcp: 工具名为空")
	}
	sanitized := sanitizeToolName(raw)
	if sanitized == "" {
		return "", fmt.Errorf("mcp: 工具名 %q 不合法", raw)
	}
	exposed := serverID + "_" + sanitized
	if len(exposed) > 64 {
		return "", fmt.Errorf("mcp: 工具名 %q 加前缀后超过 64 字符", raw)
	}
	return exposed, nil
}
