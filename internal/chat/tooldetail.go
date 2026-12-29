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

// toolPrimaryArg 从工具入参里取出最值得放在行内的一项：按时间查照片是时间
// 范围，按内容检索是查询词，按地点找照片是地点。拿不到时返回空串。
func toolPrimaryArg(name, raw string) string {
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
	switch name {
	case agenttools.ToolQueryPhotosByTime, "query_timeline":
		return photoTimeRange(argText(args, "start"), argText(args, "end"))
	case agenttools.ToolQueryPhotosByContent, "search_photos":
		if query := argText(args, "query"); query != "" {
			return "“" + briefText(query, 40) + "”"
		}
	case agenttools.ToolQueryPhotosByPeople, "query_people":
		return briefText(argText(args, "name"), 24)
	case agenttools.ToolQueryPhotosByPlace:
		return briefText(argText(args, "place"), 24)
	case agenttools.ToolReadFile, agenttools.ToolEditFile, agenttools.ToolWriteFile:
		return fileArgName(argText(args, "path"))
	case agenttools.ToolListDirectory:
		if dir := argText(args, "path"); dir != "" {
			return fileArgName(dir)
		}
		return "当前会话目录"
	case agenttools.ToolGlob, agenttools.ToolGrep:
		if pattern := argText(args, "pattern"); pattern != "" {
			return "“" + briefText(pattern, 40) + "”"
		}
	case agenttools.ToolRunCommand:
		return briefText(argText(args, "command"), 40)
	case agenttools.ToolGenerateImage:
		if prompt := argText(args, "prompt"); prompt != "" {
			return "“" + briefText(prompt, 40) + "”"
		}
	case agenttools.ToolCreateImportTask:
		return importPathsArg(args)
	case agenttools.ToolGetImportTask, agenttools.ToolCancelImportTask, agenttools.ToolRetryImportTask:
		return briefText(argText(args, "task_id"), 24)
	case agenttools.ToolListImportTasks:
		if limit := argInt(args, "limit"); limit > 0 {
			return "最近 " + strconv.Itoa(limit) + " 项"
		}
	case agenttools.ToolMemory:
		if content := argText(args, "content"); content != "" {
			return "“" + briefText(content, 40) + "”"
		}
		if old := argText(args, "old_text"); old != "" {
			return "“" + briefText(old, 40) + "”"
		}
	case "load_skill":
		return briefText(argText(args, "name"), 24)
	case "load_skill_resource":
		return briefText(argText(args, "resource_path"), 40)
	}
	return ""
}

func importPathsArg(args map[string]any) string {
	paths := argStrings(args, "paths")
	if len(paths) == 0 {
		return ""
	}
	if len(paths) == 1 {
		return fileArgName(paths[0])
	}
	return strconv.Itoa(len(paths)) + " 个文件"
}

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

func argInt(args map[string]any, key string) int {
	switch value := args[key].(type) {
	case json.Number:
		n, err := value.Int64()
		if err == nil {
			return int(n)
		}
	case float64:
		return int(value)
	}
	return 0
}

func argStrings(args map[string]any, key string) []string {
	items, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			out = append(out, strings.TrimSpace(text))
		}
	}
	return out
}

func fileArgName(path string) string {
	path = strings.TrimRight(strings.TrimSpace(path), "/")
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// toolFileArgPath 返回 read_file / edit_file / write_file 入参里的完整路径；
// 其它工具或参数解析失败时返回空串。活动行用它在文件名上打开右侧栏预览。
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
