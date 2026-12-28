package mcp

import (
	"fmt"
	"strings"
)

const toolNameSeparator = "__"

// FormatMCPToolName 生成全局唯一的 MCP 导出工具名，例如 "mcp__filesystem__read_file"。
// 使用双下划线隔离，既符合各大模型 Function Name 正则要求，又能无歧义反向解析出
// server 与 rawTool。
func FormatMCPToolName(serverName, rawToolName string) string {
	return "mcp" + toolNameSeparator + sanitizeSegment(serverName) + toolNameSeparator + sanitizeSegment(rawToolName)
}

// ParseMCPToolName 从导出工具名反向解析出 serverName 和 rawToolName。
func ParseMCPToolName(exportName string) (serverName, rawToolName string, ok bool) {
	parts := strings.SplitN(exportName, toolNameSeparator, 3)
	if len(parts) != 3 || parts[0] != "mcp" || parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// sanitizeSegment 把 server 名或工具名收敛到模型 Function Name 允许的字符集。
// 空白与其它不合法的标点统一替换为下划线，保证 FormatMCPToolName 的结果
// 始终满足 [A-Za-z0-9_]{1,64}。
func sanitizeSegment(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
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
	if sanitizeSegment(raw) == "" {
		return "", fmt.Errorf("mcp: 工具名 %q 不合法", raw)
	}
	if strings.TrimSpace(serverID) == "" {
		return "", fmt.Errorf("mcp: server 名为空")
	}
	name := FormatMCPToolName(serverID, raw)
	if len(name) > 64 {
		return "", fmt.Errorf("mcp: 工具名 %q 加前缀后超过 64 字符", raw)
	}
	return name, nil
}
