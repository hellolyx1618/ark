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

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/mcp"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

// toolRow 是工具行折叠态一次算出的展示文本：动作名、用途描述、文件路径、量化结果。
type toolRow struct {
	Name    string
	Arg     string // 模型填的 purpose 优先；缺省时回退到简短参数
	File    string // 文件工具的完整路径，用于行内显示文件名并打开右侧栏
	Outcome string // 结构化量化结果或错误；为空则不显示
}

// toolPresenter 只需声明中文动作名、是否是文件工具、以及结果如何量化。
// 用途描述走统一规则，不为每个工具维护一套参数解析。
// 以 domain.Tool* 常量为键；MCP 与未知工具走 presenterFor 的兜底分支。
type toolPresenter struct {
	name    string
	file    bool
	outcome func([]byte) string // nil 表示不显示结果摘要（MCP）
}

var toolPresenters = map[string]toolPresenter{
	domain.ToolQueryPhotosByContent: {name: "照片语义检索", outcome: summarizePhotoResult},
	domain.ToolQueryPhotosByTime:    {name: "按时间查照片", outcome: summarizePhotoResult},
	domain.ToolQueryPhotosByPeople:  {name: "按人物找照片", outcome: summarizePhotoResult},
	domain.ToolQueryPhotosByPlace:   {name: "按地点找照片", outcome: summarizePhotoResult},
	domain.ToolReadFile:             {name: "读文件", file: true, outcome: summarizeReadFileResult},
	domain.ToolEditFile:             {name: "编辑文件", file: true, outcome: summarizeEditFileResult},
	domain.ToolWriteFile:            {name: "写文件", file: true, outcome: summarizeWriteFileResult},
	domain.ToolListDirectory:        {name: "查看目录", outcome: summarizeListDirectoryResult},
	domain.ToolGlob:                 {name: "按文件名查找", outcome: summarizeGlobFilesResult},
	domain.ToolGrep:                 {name: "按内容检索", outcome: summarizeGrepFilesResult},
	domain.ToolRunCommand:           {name: "运行命令", outcome: summarizeRunCommandResult},
	domain.ToolGenerateImage:        {name: "生成图片", outcome: summarizeGenerateImageResult},
	domain.ToolCreateImportTask:     {name: "创建导入任务", outcome: summarizeTaskResult},
	domain.ToolGetImportTask:        {name: "查询导入任务", outcome: summarizeTaskResult},
	domain.ToolListImportTasks:      {name: "导入任务列表", outcome: summarizeTaskResult},
	domain.ToolCancelImportTask:     {name: "取消导入任务", outcome: summarizeTaskResult},
	domain.ToolRetryImportTask:      {name: "重试导入任务", outcome: summarizeTaskResult},
	domain.ToolListArtifacts:        {name: "文件列表", outcome: summarizeResult},
	domain.ToolLoadArtifacts:        {name: "读取文件", outcome: summarizeResult},
	domain.ToolMemory:               {name: "记忆", outcome: summarizeResult},
	domain.ToolListSkills:           {name: "查看可用技能", outcome: summarizeListSkillsResult},
	domain.ToolLoadSkill:            {name: "加载技能", outcome: summarizeLoadSkillResult},
	domain.ToolLoadSkillResource:    {name: "读取技能资源", outcome: summarizeLoadSkillResourceResult},
}

// fallbackArg 在缺少展示用途时只回退结构化、低歧义的参数：
// 时间区间与路径，其余留给动作名和量化结果，不靠猜测参数优先级。
func fallbackArg(args map[string]any) string {
	if start, end := argText(args, "start"), argText(args, "end"); start != "" || end != "" {
		if text := photoTimeRange(start, end); text != "" {
			return text
		}
	}
	return fileArgName(argText(args, "path"))
}

func presenterFor(action string) toolPresenter {
	if p, ok := toolPresenters[action]; ok {
		return p
	}
	// MCP 导出名约定为 mcp__<server>__<tool>；行内只显示用途描述，不显示结果摘要。
	if serverID, rawTool, ok := mcp.ParseMCPToolName(action); ok {
		return toolPresenter{name: "MCP · " + serverID + " / " + rawTool}
	}
	return toolPresenter{name: action, outcome: summarizeResult}
}

// 以下结果视图只包含工具行摘要所需的字段；工具入参与结果类型归 internal/agent/tools，
// 界面按自己的展示需要解出字段子集，避免 chat 反向依赖工具实现包。
type editFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
}

type writeFileResult struct {
	Path string `json:"path"`
}

type listDirectoryEntry struct {
	IsDir bool `json:"is_dir"`
}

type listDirectoryResult struct {
	Path      string               `json:"path"`
	Entries   []listDirectoryEntry `json:"entries"`
	Count     int                  `json:"count"`
	Truncated bool                 `json:"truncated,omitempty"`
}

type globFilesResult struct {
	Path      string `json:"path"`
	Count     int    `json:"count"`
	Truncated bool   `json:"truncated,omitempty"`
}

type grepFilesResult struct {
	Path      string `json:"path"`
	Count     int    `json:"count"`
	Truncated bool   `json:"truncated,omitempty"`
}

type generateImageResult struct {
	Path string `json:"path"`
}

type importTaskSummary struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
	Total  int    `json:"total"`
}

// displayArgText 读取模型填写的展示用途，兼容 description 习惯写法。
func displayArgText(args map[string]any) string {
	if text := argText(args, arktool.DisplayArgName); text != "" {
		return text
	}
	for _, alias := range arktool.DisplayArgAliases {
		if text := argText(args, alias); text != "" {
			return text
		}
	}
	return ""
}

// presentToolRow 一次求出工具行的展示文本：用途描述优先，文件工具另给路径与量化结果。
func presentToolRow(action, argsRaw, resultRaw string) toolRow {
	p := presenterFor(action)
	row := toolRow{Name: p.name}
	if p.file {
		row.File = toolFileArgPath(action, argsRaw)
	}
	if strings.TrimSpace(argsRaw) != "" {
		var args map[string]any
		dec := json.NewDecoder(strings.NewReader(argsRaw))
		dec.UseNumber()
		if dec.Decode(&args) == nil {
			row.Arg = briefText(displayArgText(args), 40)
			if row.Arg == "" {
				row.Arg = fallbackArg(args)
			}
			// 文件工具的文件名已由 File 单独显示，避免重复。
			if row.File != "" && row.Arg == fileArgName(row.File) {
				row.Arg = ""
			}
		}
	}
	if p.outcome != nil && strings.TrimSpace(resultRaw) != "" {
		row.Outcome = p.outcome([]byte(resultRaw))
	}
	return row
}

func toolDisplayName(name string) string {
	return presenterFor(name).name
}

func toolPrimaryArg(name, raw string) string {
	row := presentToolRow(name, raw, "")
	if row.Arg != "" {
		return row.Arg
	}
	return fileArgName(row.File)
}

func summarizeToolResult(name, raw string) string {
	return presentToolRow(name, "", raw).Outcome
}

// isPhotoToolName 报告该动作是否属于照片检索工具。
func isPhotoToolName(name string) bool {
	switch name {
	case domain.ToolQueryPhotosByContent, domain.ToolQueryPhotosByTime,
		domain.ToolQueryPhotosByPeople, domain.ToolQueryPhotosByPlace:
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
	var items []domain.PhotoHit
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
	var result readFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	// 文件名由 toolPresenter 的主要参数显示，结果摘要只写读取结果，避免重复。
	if result.Truncated {
		if result.TotalLines > 0 && result.StartLine > 0 {
			return fmt.Sprintf("已读取第 %d-%d 行 / 共 %d 行（已截断）",
				result.StartLine, result.EndLine, result.TotalLines)
		}
		return "已读取 " + formatReadBytes(result.Size) + " / 共 " +
			formatReadBytes(result.TotalSize) + "（已截断）"
	}
	return "已读取 " + strconv.Itoa(utf8.RuneCountInString(result.Content)) + " 字符"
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
	var result editFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	detail := "已编辑"
	if result.Replacements > 0 {
		detail += " " + strconv.Itoa(result.Replacements) + " 处"
	}
	return detail
}

func summarizeWriteFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result writeFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	return "已保存"
}

func summarizeListDirectoryResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result listDirectoryResult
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
	var result globFilesResult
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
	var result grepFilesResult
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
	var result generateImageResult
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
	var result runCommandResult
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
	var summary importTaskSummary
	if decodePayload(raw, &summary) && summary.TaskID != "" {
		// 任务 ID 由主要参数显示，这里只写数量与状态。
		parts := make([]string, 0, 2)
		if summary.Total > 0 {
			parts = append(parts, strconv.Itoa(summary.Total)+" 个文件")
		}
		if status := taskStatusText(summary.Status); status != "" {
			parts = append(parts, status)
		}
		if len(parts) == 0 {
			return "任务 " + briefText(summary.TaskID, 20)
		}
		return strings.Join(parts, " · ")
	}
	var items []importTaskSummary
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

// maxResultSummaryRunes 是工具行里通用结果的摘要上限。完整结果始终保留在
// 展开详情里，行内只留一眼能看懂的长度，避免把工具行撑成一条长横幅、也避免
// 截断提示气泡跟着变得巨大。
const maxResultSummaryRunes = 56

// summarizeResult 把未单独量化结果的工具概括成一句短语。
func summarizeResult(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	m, ok := decodeMap(raw)
	if !ok {
		return briefText(summarizeValue(string(raw), 0), maxResultSummaryRunes)
	}
	if errValue, exists := m["error"]; exists && errValue != nil {
		return "错误：" + shortErrorValue(errValue)
	}
	if value, exists := m["result"]; exists {
		return briefText(summarizeValue(value, 0), maxResultSummaryRunes)
	}
	if value, exists := m["output"]; exists {
		return briefText(summarizeValue(value, 0), maxResultSummaryRunes)
	}
	return briefText(summarizeValue(m, 0), maxResultSummaryRunes)
}

// summarizeValue 按结果形态生成一段自然短语，不罗列字段名和键值。
func summarizeValue(value any, depth int) string {
	if depth > 2 {
		return ""
	}
	switch v := value.(type) {
	case map[string]any:
		return summarizeObject(v)
	case []any:
		if len(v) == 0 {
			return "返回 0 项"
		}
		parts := make([]string, 0, 2)
		if depth == 0 {
			for _, item := range v {
				if len(parts) >= 2 {
					break
				}
				if !isSummaryScalar(item) {
					continue
				}
				text := briefText(shortValue(item), 20)
				if text != "" && !isSummaryURL(text) {
					parts = append(parts, text)
				}
			}
		}
		text := "返回 " + strconv.Itoa(len(v)) + " 项"
		if len(parts) > 0 {
			return text + "：" + strings.Join(parts, "、")
		}
		return text
	case string:
		// MCP 的无结构文本结果常常是序列化后的 JSON 字符串。
		trimmed := strings.TrimSpace(v)
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && depth < 2 {
			var nested any
			if json.Unmarshal([]byte(trimmed), &nested) == nil {
				return summarizeValue(nested, depth+1)
			}
		}
		return briefText(shortValue(v), 32)
	default:
		return briefText(shortValue(v), 32)
	}
}

// summarizeObject 按结果形态挑一句最直观的话：消息/状态 → 成功标记 →
// 内容文本块 → 数组项数 → 第一个简短字符串 → 字段数。
// 不维护按字段名映射中文名词的表，避免每来一种 MCP 结果就加枚举。
func summarizeObject(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for key := range m {
		if key == domain.ToolOutputProvenanceKey {
			continue // 宿主来源标注不参与工具行的结果摘要
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "返回 0 项"
	}
	for _, key := range []string{"message", "summary", "text", "status", "description", "detail"} {
		if value, exists := m[key]; exists && isSummaryScalar(value) {
			if text := briefText(shortValue(value), 40); text != "" && !isSummaryURL(text) {
				return text
			}
		}
	}
	if ok, isBool := m["ok"].(bool); isBool && !ok {
		return "操作失败"
	}
	if success, isBool := m["success"].(bool); isBool && !success {
		return "操作失败"
	}
	for _, key := range keys {
		items, isArray := m[key].([]any)
		if !isArray {
			continue
		}
		if key == "content" && len(items) == 1 {
			if block, ok := items[0].(map[string]any); ok {
				if text, ok := block["text"].(string); ok && text != "" {
					return briefText(shortValue(text), 40)
				}
			}
		}
		return "返回 " + strconv.Itoa(len(items)) + " 项"
	}
	for _, key := range keys {
		text, ok := m[key].(string)
		if !ok {
			continue
		}
		if text = briefText(text, 32); text != "" && !isSummaryURL(text) {
			return text
		}
	}
	return "返回 " + strconv.Itoa(len(keys)) + " 项结果"
}

func isSummaryScalar(value any) bool {
	switch value.(type) {
	case nil, bool, float64, json.Number, string:
		return true
	}
	return false
}

func isSummaryURL(text string) bool {
	return strings.Contains(text, "://") || strings.HasPrefix(text, "www.")
}

// shortValue 把 JSON 值安全地转成单行文本，避免 Go 的 map[...] 结构与
// 大整数的科学计数法（如 3.994437e+06）直接出现在界面上。
func shortValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return briefText(v, 80)
	case json.Number:
		return briefText(v.String(), 80)
	case float64:
		return briefText(strconv.FormatFloat(v, 'f', -1, 64), 80)
	case map[string]any:
		return strconv.Itoa(len(v)) + " 个字段"
	case []any:
		return strconv.Itoa(len(v)) + " 项"
	}
	return briefText(fmt.Sprint(value), 80)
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
