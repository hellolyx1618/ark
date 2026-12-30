package chat

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
)

// photoTimeRange 把 RFC 3339 的起止时间写成本地时间；解析不了的原文照搬。
func photoTimeRange(start, end string) string {
	start, end = photoArgTime(start), photoArgTime(end)
	switch {
	case start != "" && end != "":
		return start + " → " + end
	case start != "":
		return start + " 起"
	case end != "":
		return "截至 " + end
	}
	return ""
}

func photoArgTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return briefText(raw, 40)
	}
	t = t.Local()
	if t.Second() != 0 {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02 15:04")
}

// formatToolJSON 把工具入参或结果排成多行 JSON；不是合法 JSON 时原样返回，
// 空内容显示成 {}。
func formatToolJSON(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}"
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, []byte(raw), "", "  "); err != nil {
		return raw
	}
	return formatted.String()
}

func argText(args map[string]any, key string) string {
	switch value := args[key].(type) {
	case string:
		return strings.TrimSpace(value)
	case json.Number:
		return value.String()
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(value)
	}
	return ""
}

func fileArgName(path string) string {
	path = strings.TrimRight(strings.TrimSpace(path), "/")
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// toolFileArgPath 返回 read_file / edit_file / write_file 入参里的完整路径；
// 其它工具或参数解析失败时返回空串。presentToolRow 用它给文件工具显示文件名并打开右侧栏预览。
func toolFileArgPath(name, raw string) string {
	switch name {
	case agenttools.ToolReadFile, agenttools.ToolEditFile, agenttools.ToolWriteFile:
	default:
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var args map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		return ""
	}
	return argText(args, "path")
}
