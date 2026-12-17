package chat

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ark/internal/agent"
)

// 这里是**工具措辞**：标题、图标类别、参数摘要、结果摘要、证据抽取。
//
// 工具的**契约**（叫什么、返回什么结构）在 agent 包（internal/agent/toolresult.go）。
// 分界判据：「结果是什么」归 agent，「怎么显示」归 gui。
// 折叠层只调 ToolCard 的方法，不出现任何工具名。

// LineParts 是一行动作摘要的三个分段。
//
// 分开存是为了分别施加截断规则：方法名不截断、参数与结果各自截断（§7.4）。
type LineParts struct {
	Title  string // 方法名/动作（"照片检索"）——不截断
	Args   string // 参数摘要（"海边"）——截断 + TooltipTruncated
	Result string // 结果摘要（"找到 3 张照片"）——截断 + TooltipTruncated
}

// ToolCard 是一次工具调用的展示数据。它是纯数据，不含 UI 信号。
type ToolCard struct {
	ID         string
	Name       string
	Title      string
	Icon       string    // 图标类别：search | write | file | task | check
	ArgsText   string    //
	ResultText string    //
	Line       LineParts // 分段摘要（默认态渲染用）
	LineText   string    // Line 三段拼成的整行（复制/无障碍/headless 用）
	Status     string    // running | pending | ok | error | interrupted
	Duration   time.Duration
	StartedAt  time.Time
	Evidence   []agent.PhotoHit // 证据 = 工具返回里的照片命中（契约归 agent，渲染归 gui）
	argsRaw    string           // 非导出：暂存 TOOL_CALL_ARGS 的全量 JSON，END 时解析后清空
}

// toolPresenter 集中工具展示名、图标类别、参数/结果摘要与证据提取。
//
// result 与 evidence 收原始 JSON：解码在 typed 结构上做，
// 契约字段改了就在编译期暴露，而不是运行时给出半截文案。
type toolPresenter struct {
	title    string
	icon     string
	args     func(map[string]any) string
	result   func(raw []byte) string
	evidence func(raw []byte) []agent.PhotoHit
}

var toolPresenters = map[string]toolPresenter{
	agent.ToolSearchPhotos: {
		title: "照片检索", icon: "search",
		args: summarizeQueryArgs, result: summarizePhotoResult, evidence: photoEvidence,
	},
	agent.ToolQueryPeople: {
		title: "查询人物", icon: "search",
		args: summarizeQueryArgs, result: summarizePhotoResult, evidence: photoEvidence,
	},
	agent.ToolReadFile: {
		title: "读文件", icon: "check",
		args: summarizeArtifactArgs, result: summarizeReadFileResult,
	},
	agent.ToolEditFile: {
		title: "编辑文件", icon: "check",
		args: summarizeArtifactArgs, result: summarizeEditFileResult,
	},
	agent.ToolWriteFile: {
		title: "写文件", icon: "write",
		args: summarizeArtifactArgs, result: summarizeArtifactResult,
	},
	agent.ToolCreateImportTask: {
		title: "创建导入任务", icon: "task",
		args: summarizeImportPathsArgs, result: summarizeTaskResult,
	},
	agent.ToolGetImportTask: {
		title: "查询导入任务", icon: "task",
		args: summarizeTaskArgs, result: summarizeTaskResult,
	},
	agent.ToolListImportTasks: {
		title: "导入任务列表", icon: "task",
		args: summarizeLimitArgs, result: summarizeTaskResult,
	},
	agent.ToolCancelImportTask: {
		title: "取消导入任务", icon: "task",
		args: summarizeTaskArgs, result: summarizeTaskResult,
	},
	agent.ToolRetryImportTask: {
		title: "重试导入任务", icon: "task",
		args: summarizeTaskArgs, result: summarizeTaskResult,
	},
	agent.ToolLoadArtifacts: {
		title: "读取生成物", icon: "file",
		args: summarizeArgs, result: summarizeResult,
	},
}

var defaultPresenter = toolPresenter{
	args:   summarizeArgs,
	result: summarizeResult,
}

func presenterFor(name string) toolPresenter {
	if p, ok := toolPresenters[name]; ok {
		return p
	}
	return defaultPresenter
}

// NewToolCard 建一张工具卡。标题与图标类别由工具名查 ToolPresenter 得到。
func NewToolCard(id, name string) *ToolCard {
	p := presenterFor(name)
	card := &ToolCard{
		ID:    id,
		Name:  name,
		Title: p.title,
		Icon:  p.icon,
	}
	if card.Title == "" {
		card.Title = name
	}
	if card.Icon == "" {
		card.Icon = "check"
	}
	card.Status = "running"
	return card
}

// FillArgsMap 填参数摘要。args 是解析好的参数表。
func (c *ToolCard) FillArgsMap(args map[string]any) {
	p := presenterFor(c.Name)
	if p.args != nil {
		c.ArgsText = p.args(args)
	} else {
		c.ArgsText = summarizeArgs(args)
	}
	c.refreshLine()
}

// FillResult 填结果摘要并抽取证据。raw 是 TOOL_CALL_RESULT 的原始内容。
func (c *ToolCard) FillResult(raw string) {
	p := presenterFor(c.Name)
	if p.result != nil {
		c.ResultText = p.result([]byte(raw))
	} else {
		c.ResultText = summarizeResult([]byte(raw))
	}
	if p.evidence != nil {
		c.Evidence = p.evidence([]byte(raw))
	}
	c.refreshLine()
}

// FillResultMap 是结构化入口，给不经过 AG-UI 事件流的本地检索路径用。
// 它先序列化成 JSON 再走 FillResult，保证两条路同口径。
func (c *ToolCard) FillResultMap(response any) {
	raw, err := json.Marshal(response)
	if err != nil {
		c.ResultText = summarizeResult(nil)
		c.refreshLine()
		return
	}
	c.FillResult(string(raw))
}

// SetError 把卡片标成失败，并记下错误文案。
func (c *ToolCard) SetError(text string) {
	c.Status = "error"
	if text != "" {
		c.ResultText = "错误：" + text
		c.refreshLine()
	}
}

// refreshLine 按当前三段重算整行文案。
func (c *ToolCard) refreshLine() {
	c.Line = LineParts{Title: c.Title, Args: c.ArgsText, Result: c.ResultText}
	c.LineText = strings.TrimSpace(strings.Join([]string{c.Line.Title, c.Line.Args, c.Line.Result}, " · "))
}

// photoEvidence 从检索类工具的结果里解出照片命中。
func photoEvidence(raw []byte) []agent.PhotoHit {
	return agent.PhotoHitsFromResult(raw)
}

// summarizeQueryArgs 摘要检索类工具的参数。
func summarizeQueryArgs(args map[string]any) string {
	if query := stringField(args, "query"); query != "" {
		return "“" + briefText(query, 24) + "”"
	}
	if name := stringField(args, "name"); name != "" {
		return "name: " + briefText(name, 24)
	}
	return summarizeArgs(args)
}

// summarizePhotoResult 摘要检索类工具的结果。
func summarizePhotoResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var items []agent.PhotoHit
	if decodePayload(raw, &items) && len(items) > 0 {
		return "找到 " + strconv.Itoa(len(items)) + " 张照片"
	}
	return summarizeResult(raw)
}

// summarizeReadFileResult 摘要读文件的结果。
func summarizeReadFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agent.ReadFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	return "已读取 " + briefText(result.Path, 32) + "（" + strconv.Itoa(utf8.RuneCountInString(result.Content)) + " 字符）"
}

// summarizeEditFileResult 摘要编辑文件的结果。
func summarizeEditFileResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agent.EditFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	detail := "已编辑 " + briefText(result.Path, 32)
	if result.Replacements > 0 {
		detail += "（" + strconv.Itoa(result.Replacements) + " 处"
		if result.Version > 0 {
			detail += "，v" + strconv.FormatInt(result.Version, 10)
		}
		return detail + "）"
	}
	return detail
}

// summarizeArtifactArgs 摘要文件类工具的参数。
func summarizeArtifactArgs(args map[string]any) string {
	if name := stringField(args, "path", "file_name", "filename"); name != "" {
		return "“" + briefText(name, 24) + "”"
	}
	return summarizeArgs(args)
}

// summarizeArtifactResult 摘要写文件的结果。
func summarizeArtifactResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var result agent.WriteFileResult
	if !decodePayload(raw, &result) || result.Path == "" {
		return summarizeResult(raw)
	}
	if result.Version > 0 {
		return "已保存 " + briefText(result.Path, 24) + "（v" + strconv.FormatInt(result.Version, 10) + "）"
	}
	return "已保存 " + briefText(result.Path, 24)
}

// summarizeImportPathsArgs 摘要创建导入任务的参数。
func summarizeImportPathsArgs(args map[string]any) string {
	paths := stringSliceField(args, "paths")
	if len(paths) == 0 {
		if path := stringField(args, "path", "source_path"); path != "" {
			return briefPath(path)
		}
		return summarizeArgs(args)
	}
	if len(paths) == 1 {
		return "1 个文件：" + briefPath(paths[0])
	}
	return strconv.Itoa(len(paths)) + " 个文件：" + briefPath(paths[0]) + " 等"
}

// summarizeTaskArgs 摘要任务类工具的参数。
func summarizeTaskArgs(args map[string]any) string {
	if id := stringField(args, "task_id", "taskId"); id != "" {
		return "任务 " + briefText(id, 20)
	}
	return summarizeArgs(args)
}

// summarizeLimitArgs 摘要列表类工具的参数。
func summarizeLimitArgs(args map[string]any) string {
	if limit, ok := intField(args, "limit"); ok && limit > 0 {
		return "最近 " + strconv.Itoa(limit) + " 项"
	}
	return summarizeArgs(args)
}

// summarizeTaskResult 摘要任务类工具的结果。
func summarizeTaskResult(raw []byte) string {
	if errText := errorText(raw); errText != "" {
		return "错误：" + errText
	}
	var summary agent.ImportTaskSummary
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
	var items []agent.ImportTaskSummary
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

// decodeMap 把工具结果解成通用 map。
func decodeMap(raw []byte) (map[string]any, bool) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	return m, true
}

// errorText 从工具结果里取错误文案。
func errorText(raw []byte) string {
	m, ok := decodeMap(raw)
	if !ok {
		return ""
	}
	value, exists := m["error"]
	if !exists || value == nil {
		return ""
	}
	return shortValue(value)
}

// summarizeArgs 兜底的参数摘要。
func summarizeArgs(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	preferred := []string{"query", "name", "path", "source_path", "target_path", "filename", "task_id", "overwrite"}
	for _, key := range preferred {
		if value, ok := args[key]; ok {
			parts = append(parts, key+"="+shortValue(value))
		}
	}
	if len(parts) == 0 {
		keys := make([]string, 0, len(args))
		for key := range args {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for i, key := range keys {
			if i >= 3 {
				break
			}
			parts = append(parts, key+"="+shortValue(args[key]))
		}
	}
	return strings.Join(parts, " ")
}

// summarizeResult 兜底的结果摘要。
func summarizeResult(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	m, ok := decodeMap(raw)
	if !ok {
		return shortValue(string(raw))
	}
	if errValue, exists := m["error"]; exists && errValue != nil {
		return "错误：" + shortValue(errValue)
	}
	if value, exists := m["result"]; exists {
		return summarizeValue(value)
	}
	if value, exists := m["output"]; exists {
		return summarizeValue(value)
	}
	return summarizeMap(m)
}

// summarizeValue 摘要一个值。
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

// summarizeMap 摘要一张 map。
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

// shortValue 把一个值压成一行短文本。
func shortValue(value any) string {
	s := strings.TrimSpace(fmt.Sprint(value))
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > 80 {
		s = string(runes[:80]) + "…"
	}
	return s
}

// stringField 取第一个非空的字符串字段。
func stringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := m[key]; ok {
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
		}
	}
	return ""
}

// stringSliceField 取一个字符串数组字段。
func stringSliceField(m map[string]any, key string) []string {
	value, ok := m[key]
	if !ok {
		return nil
	}
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// intField 取一个整数字段。
func intField(m map[string]any, key string) (int, bool) {
	value, ok := m[key]
	if !ok {
		return 0, false
	}
	switch n := value.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		v, err := strconv.Atoi(n.String())
		return v, err == nil
	}
	return 0, false
}

// taskStatusText 把任务状态翻成中文。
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

// briefPath 取路径的文件名并截断。
func briefPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = path
	}
	return briefText(base, 24)
}

// briefText 截断一段文本。
func briefText(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	runes := []rune(text)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes-1]) + "…"
}
