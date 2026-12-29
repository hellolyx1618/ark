package chat

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	agentguard "github.com/hellolyx1618/ark/internal/agent/guard"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
)

var mcpToolLabeler func(string) string

// SetMCPToolLabeler 注入 MCP 工具名的展示解析；由应用组装方在启动时调用。
func SetMCPToolLabeler(fn func(string) string) {
	mcpToolLabeler = fn
}

// toolDisplayName 把内部工具方法名转换成界面上的中文动作名。
func toolDisplayName(name string) string {
	if mcpToolLabeler != nil {
		if label := mcpToolLabeler(name); label != "" {
			return label
		}
	}
	switch name {
	case agenttools.ToolQueryPhotosByContent:
		return "照片语义检索"
	case agenttools.ToolQueryPhotosByTime:
		return "按时间查照片"
	case agenttools.ToolQueryPhotosByPeople:
		return "按人物找照片"
	case agenttools.ToolQueryPhotosByPlace:
		return "按地点找照片"
	case agenttools.ToolReadFile:
		return "读文件"
	case agenttools.ToolEditFile:
		return "编辑文件"
	case agenttools.ToolWriteFile:
		return "写文件"
	case agenttools.ToolListDirectory:
		return "查看目录"
	case agenttools.ToolGlob:
		return "按文件名查找"
	case agenttools.ToolGrep:
		return "按内容检索"
	case agenttools.ToolRunCommand:
		return "运行命令"
	case agenttools.ToolGenerateImage:
		return "生成图片"
	case agenttools.ToolCreateImportTask:
		return "创建导入任务"
	case agenttools.ToolGetImportTask:
		return "查询导入任务"
	case agenttools.ToolListImportTasks:
		return "导入任务列表"
	case agenttools.ToolCancelImportTask:
		return "取消导入任务"
	case agenttools.ToolRetryImportTask:
		return "重试导入任务"
	case agenttools.ToolListArtifacts:
		return "文件列表"
	case agenttools.ToolLoadArtifacts:
		return "读取文件"
	case agenttools.ToolMemory:
		return "记忆"
	case "list_skills":
		return "查看可用技能"
	case "load_skill":
		return "加载技能"
	case "load_skill_resource":
		return "读取技能资源"
	}
	return name
}

// isPhotoToolName 报告该动作是否属于照片检索工具。旧会话里的 search_photos、
// query_timeline、query_people 也按照片工具处理，让恢复出来的历史同样能
// 展示照片结果和简短摘要。
func isPhotoToolName(name string) bool {
	switch name {
	case agenttools.ToolQueryPhotosByContent, agenttools.ToolQueryPhotosByTime,
		agenttools.ToolQueryPhotosByPeople, agenttools.ToolQueryPhotosByPlace,
		"search_photos", "query_timeline", "query_people":
		return true
	}
	return false
}

// toolFileRef 是工具结果里的生成物文件索引引用。ID 来自 agent_session_files 的当前文件行。
type toolFileRef struct {
	ID string
}

// toolResultFileRef 从工具结果中取出 agent_session_files 索引 ID。只有返回 fileId 的结果
// 才关联到生成物；read_file 等只带 path 的工具不会误关联。
func toolResultFileRef(raw string) (toolFileRef, bool) {
	var ref struct {
		FileID string `json:"fileId"`
	}
	if !decodePayload([]byte(raw), &ref) || ref.FileID == "" {
		return toolFileRef{}, false
	}
	return toolFileRef{ID: ref.FileID}, true
}

// summarizeToolResult 把工具结果 JSON 摘要成一行可读文本。
func summarizeToolResult(name, raw string) string {
	b := []byte(raw)
	if isPhotoToolName(name) {
		return summarizePhotoResult(b)
	}
	switch name {
	case agenttools.ToolReadFile:
		return summarizeReadFileResult(b)
	case agenttools.ToolEditFile:
		return summarizeEditFileResult(b)
	case agenttools.ToolWriteFile:
		return summarizeWriteFileResult(b)
	case agenttools.ToolListDirectory:
		return summarizeListDirectoryResult(b)
	case agenttools.ToolGlob:
		return summarizeGlobFilesResult(b)
	case agenttools.ToolGrep:
		return summarizeGrepFilesResult(b)
	case agenttools.ToolRunCommand:
		return summarizeRunCommandResult(b)
	case agenttools.ToolGenerateImage:
		return summarizeGenerateImageResult(b)
	case agenttools.ToolCreateImportTask, agenttools.ToolGetImportTask, agenttools.ToolListImportTasks,
		agenttools.ToolCancelImportTask, agenttools.ToolRetryImportTask:
		return summarizeTaskResult(b)
	case "list_skills":
		return summarizeListSkillsResult(b)
	case "load_skill":
		return summarizeLoadSkillResult(b)
	case "load_skill_resource":
		return summarizeLoadSkillResourceResult(b)
	default:
		return summarizeResult(b)
	}
}

// skillListItem 是 ADK list_skills 返回的 <available_skills> 清单里的单项。
type skillListItem struct {
	Name        string `xml:"name"`
	Description string `xml:"description"`
}

type skillsXMLDocument struct {
	XMLName xml.Name        `xml:"available_skills"`
	Skills  []skillListItem `xml:"skill"`
}

// parseSkillsXML 解析 list_skills 的结果；兼容 functiontool 的 {"result": ...}
// 包装、MCP 风格的 {"output": ...} 包装，以及直接的 XML 文本。
func parseSkillsXML(raw []byte) ([]skillListItem, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil, false
	}
	var wrapped struct {
		Result string `json:"result"`
		Output string `json:"output"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		if wrapped.Result != "" {
			text = wrapped.Result
		} else if wrapped.Output != "" {
			text = wrapped.Output
		}
	}
	var doc skillsXMLDocument
	if err := xml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, false
	}
	for i := range doc.Skills {
		doc.Skills[i].Name = strings.TrimSpace(doc.Skills[i].Name)
		doc.Skills[i].Description = strings.TrimSpace(doc.Skills[i].Description)
	}
	return doc.Skills, true
}

func summarizeListSkillsResult(raw []byte) string {
	skills, ok := parseSkillsXML(raw)
	if !ok {
		return summarizeResult(raw)
	}
	if len(skills) == 0 {
		return "没有可用技能"
	}
	return strconv.Itoa(len(skills)) + " 个技能"
}

func summarizeLoadSkillResult(raw []byte) string {
	var result struct {
		SkillName    string `json:"skill_name"`
		Instructions string `json:"instructions"`
	}
	if !decodePayload(raw, &result) {
		return summarizeResult(raw)
	}
	if result.SkillName != "" {
		return "已加载 " + briefText(result.SkillName, 24)
	}
	if result.Instructions != "" {
		return "已加载技能说明"
	}
	return summarizeResult(raw)
}

func summarizeLoadSkillResourceResult(raw []byte) string {
	var result struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !decodePayload(raw, &result) {
		return summarizeResult(raw)
	}
	if result.Path != "" {
		return "已读取 " + briefText(result.Path, 40)
	}
	if result.Content != "" {
		return "已读取技能资源"
	}
	return summarizeResult(raw)
}

func summarizePhotoResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var items []agenttools.PhotoHit
	if !decodePayload(raw, &items) {
		return "已完成照片检索"
	}
	if len(items) == 0 {
		return "没有找到照片"
	}
	return "找到 " + strconv.Itoa(len(items)) + " 张照片"
}

func summarizeReadFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.ReadFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	name := filepath.Base(result.Path)
	if result.Truncated {
		return name + " · 已读取 " + formatReadBytes(result.Size) + " / 共 " +
			formatReadBytes(result.TotalSize) + "（已截断）"
	}
	return name + " · 已读取 " + strconv.Itoa(utf8.RuneCountInString(result.Content)) + " 字符"
}

func formatReadBytes(n int64) string {
	switch {
	case n < 1024:
		return strconv.FormatInt(n, 10) + " 字节"
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func summarizeEditFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.EditFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	detail := filepath.Base(result.Path) + " · 已编辑"
	if result.Replacements > 0 {
		detail += " " + strconv.Itoa(result.Replacements) + " 处"
	}
	return detail
}

func summarizeWriteFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.WriteFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	return filepath.Base(result.Path) + " · 已保存"
}

func summarizeListDirectoryResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.ListDirectoryResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	dirs := 0
	for _, entry := range result.Entries {
		if entry.IsDir {
			dirs++
		}
	}
	text := strconv.Itoa(result.Count) + " 项"
	if dirs > 0 {
		text += " · " + strconv.Itoa(dirs) + " 个目录"
	}
	if result.Truncated {
		text += "（已截断）"
	}
	return text
}

func summarizeGlobFilesResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.GlobFilesResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	text := "找到 " + strconv.Itoa(result.Count) + " 个文件"
	if result.Truncated {
		text += "（结果已截断）"
	}
	return text
}

func summarizeGrepFilesResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.GrepFilesResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	text := strconv.Itoa(result.Count) + " 处匹配"
	if result.Count == 0 {
		text = "没有匹配"
	}
	if result.Truncated {
		text += "（结果已截断）"
	}
	return text
}

func summarizeGenerateImageResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.GenerateImageResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	return filepath.Base(result.Path) + " · 已生成"
}

// summarizeRunCommandResult 用自然语言概括命令执行结果，不把 stdout/stderr
// 摊在工具行里；完整输出在展开详情时显示。
func summarizeRunCommandResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agenttools.RunCommandResult
	if !decodePayload(raw, &result) || result.Cwd == "" {
		return summarizeResult(raw)
	}
	summary := "退出码 " + strconv.Itoa(result.ExitCode)
	switch {
	case result.TimedOut:
		summary = "运行超时"
	case result.ExitCode < 0:
		summary = "进程被终止"
	}
	if result.StdoutTruncated || result.StderrTruncated {
		summary += " · 输出已截断"
	}
	return summary
}

func summarizeTaskResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var summary agenttools.ImportTaskSummary
	if decodePayload(raw, &summary) && summary.TaskID != "" {
		text := "任务 " + briefText(summary.TaskID, 20)
		if summary.Total > 0 {
			text += " · " + strconv.Itoa(summary.Total) + " 个文件"
		}
		if status := taskStatusText(summary.Status); status != "" {
			text += " · " + status
		}
		return text
	}
	var items []agenttools.ImportTaskSummary
	if decodePayload(raw, &items) && len(items) > 0 {
		return "返回 " + strconv.Itoa(len(items)) + " 个任务"
	}
	return summarizeResult(raw)
}

// decodePayload 解出工具结果里的载荷。
//
// adk-go 的 functiontool 把工具返回值包在 {"result": ...} 里，
// MCP 风格的工具包在 {"output": ...} 里；都没有时载荷就是整个 JSON。
func decodePayload(raw []byte, out any) bool {
	if len(raw) == 0 {
		return false
	}
	var wrapper struct {
		Result json.RawMessage `json:"result"`
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil {
		payload := wrapper.Result
		if len(payload) == 0 {
			payload = wrapper.Output
		}
		if len(payload) > 0 {
			return json.Unmarshal(payload, out) == nil
		}
	}
	return json.Unmarshal(raw, out) == nil
}

func decodeMap(raw []byte) (map[string]any, bool) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	return m, true
}

func errorText(raw []byte) string {
	m, ok := decodeMap(raw)
	if !ok {
		return ""
	}
	value, exists := m["error"]
	if !exists || value == nil {
		return ""
	}
	return shortErrorValue(value)
}

// shortErrorValue 兼容旧的字符串 error 和新的结构化 {message, hint} Object。
func shortErrorValue(value any) string {
	if m, ok := value.(map[string]any); ok {
		message, _ := m["message"].(string)
		hint, _ := m["hint"].(string)
		if message != "" {
			if hint != "" {
				return shortValue(message + "；" + hint)
			}
			return shortValue(message)
		}
	}
	return shortValue(value)
}

func summarizeResult(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	m, ok := decodeMap(raw)
	if !ok {
		return shortValue(string(raw))
	}
	if errValue, exists := m["error"]; exists && errValue != nil {
		return "错误：" + shortErrorValue(errValue)
	}
	if value, exists := m["result"]; exists {
		return summarizeValue(value)
	}
	if value, exists := m["output"]; exists {
		return summarizeValue(value)
	}
	return summarizeMap(m)
}

func summarizeValue(value any) string {
	switch v := value.(type) {
	case map[string]any:
		return summarizeMap(v)
	case []any:
		if len(v) == 0 {
			return "0 项"
		}
		parts := make([]string, 0, 3)
		for i, item := range v {
			if i >= 3 {
				break
			}
			parts = append(parts, shortValue(item))
		}
		return fmt.Sprintf("%d 项：%s", len(v), strings.Join(parts, "、"))
	default:
		return shortValue(v)
	}
}

func summarizeMap(m map[string]any) string {
	parts := make([]string, 0, 3)
	preferred := []string{"message", "path", "filename", "task_id", "status", "ok", "size", "version"}
	for _, key := range preferred {
		if value, exists := m[key]; exists {
			parts = append(parts, key+"="+shortValue(value))
		}
	}
	if len(parts) == 0 {
		keys := make([]string, 0, len(m))
		for key := range m {
			if key == agentguard.ToolOutputProvenanceKey {
				continue // 宿主来源标注不参与工具行的结果摘要
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for i, key := range keys {
			if i >= 3 {
				break
			}
			parts = append(parts, key+"="+shortValue(m[key]))
		}
	}
	return strings.Join(parts, " ")
}

func shortValue(value any) string {
	s := strings.TrimSpace(fmt.Sprint(value))
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > 80 {
		s = string(runes[:80]) + "…"
	}
	return s
}

func taskStatusText(status string) string {
	switch status {
	case "queued":
		return "已排队"
	case "running":
		return "进行中"
	case "paused":
		return "已暂停"
	case "succeeded", "success":
		return "已完成"
	case "failed":
		return "失败"
	case "cancelled", "canceled":
		return "已取消"
	}
	return briefText(status, 12)
}

func briefText(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	runes := []rune(text)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes-1]) + "…"
}
