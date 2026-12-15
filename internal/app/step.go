package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/adk/v2/session"
)

// StepEventKind 是归一化后的步骤事件类型。
type StepEventKind int

const (
	// StepCall 是工具调用，开始一行 running 步骤。
	StepCall StepEventKind = iota
	// StepResponse 是工具响应，回填已有步骤。
	StepResponse
	// StepError 是框架或模型级错误。
	StepError
	// StepFinish 是一轮结束或中断，用于收口 running 步骤。
	StepFinish
	// StepArtifact 是生成物元数据增量，不产生步骤行。
	StepArtifact
	// StepText 是模型在同一响应里给出的正文片段。
	StepText
)

// AgentArtifact 是一条生成物元数据。
type AgentArtifact struct {
	FileName string
	Version  int64
	MimeType string
	Size     int64
	Path     string // 磁盘上的真实路径，卡片用于截断展示与悬浮提示
	Missing  bool   // 用户改名/删除后为 true，卡片显示“文件已丢失”
}

// ArtifactMetaLookup 按文件名与版本补生成物元数据。
type ArtifactMetaLookup func(name string, version int64) (AgentArtifact, error)

// StepEvent 是实时与历史恢复共用的归一化事件，按值传递。
type StepEvent struct {
	Kind         StepEventKind
	InvocationID string
	EventID      string
	PartIndex    int
	CallID       string
	Name         string
	Title        string
	ArgsText     string
	ResultText   string
	// Text 在 StepText 时是正文片段，在 StepCall 时是同一响应里排在调用之前的预叙文本。
	Text         string
	Err          string
	Evidence     []AgentEvidence // FromADKEvent 新建，不与 ADK 事件共享 map/slice
	Artifact     *AgentArtifact  // Kind=StepArtifact 时非空
	FinishReason string          // interrupted
	At           time.Time
}

// Key 返回与 AgentStep.ID 一致的步骤 key。
func (e StepEvent) Key() string {
	if e.CallID != "" {
		if e.InvocationID != "" {
			return e.InvocationID + ":" + e.CallID
		}
		return e.CallID
	}
	if e.EventID != "" {
		return e.EventID + "#" + strconv.Itoa(e.PartIndex)
	}
	return "#" + strconv.Itoa(e.PartIndex)
}

// AgentStep 是一行步骤展示数据，保持可比较，便于 ui.For 与切片相等比较。
type AgentStep struct {
	ID      string // InvocationID + ":" + CallID，或 EventID + "#" + PartIndex 回退
	EventID string // 产生这一步的事件 ID，用来把正文和步骤按事件对齐
	Name    string
	Title   string
	Status  string // running | ok | error | interrupted
	// Preview 是同一响应里排在这次调用之前的预叙文本。它是兜底信息：
	// 正文流才是预叙文本该出现的位置（见 docs/mixed-response-plan.md §5.7.0）。
	Preview    string
	ArgsText   string
	ResultText string
	Duration   time.Duration
	StartedAt  time.Time
}

// ApplyResult 是一次 Apply 的四路输出。
type ApplyResult struct {
	Steps     []AgentStep
	Evidence  []AgentEvidence
	Artifacts []AgentArtifact
	Text      string // 本次 Apply 收到的正文；StepText 不建步骤行，只把文本交出来
}

// TurnText 是这一轮里的一段正文，按事件顺序排列。
// EventID 用来和步骤对齐：同一事件里的正文排在该事件的工具卡片之前。
type TurnText struct {
	EventID string
	Text    string
	At      time.Time
}

// TurnSteps 是一轮 invocation 的步骤、依据与生成物。
type TurnSteps struct {
	InvocationID   string
	AnchorEventIDs []string
	Steps          []AgentStep
	Texts          []TurnText                 // 这一轮的正文片段，按事件顺序
	Evidence       []AgentEvidence            // 整轮汇总，供兼容读取
	EvidenceByStep map[string][]AgentEvidence // 按 AgentStep.ID 归属，供界面放回对应步骤
	Artifacts      []AgentArtifact
	Usage          TokenUsage // 本轮模型用量
}

// AddEventUsage 累加一条完整模型响应的 token 用量。
// 流式部分响应不带总量；partial 事件只在存在完整响应时携带同一份数据，这里跳过避免重复计数。
func AddEventUsage(usage TokenUsage, ev *session.Event) TokenUsage {
	if ev == nil || ev.Partial || ev.UsageMetadata == nil {
		return usage
	}
	u := ev.UsageMetadata
	usage.Prompt += u.PromptTokenCount
	usage.Candidates += u.CandidatesTokenCount
	if u.TotalTokenCount > 0 {
		usage.Total += u.TotalTokenCount
	} else {
		// 兼容不填 TotalTokenCount 的 OpenAI 兼容接口。
		usage.Total += u.PromptTokenCount + u.CandidatesTokenCount + u.ThoughtsTokenCount + u.ToolUsePromptTokenCount
	}
	if ev.ModelVersion != "" {
		usage.Model = ev.ModelVersion
	}
	return usage
}

// presenter 集中工具展示名、参数/结果摘要和证据提取。
type presenter struct {
	title    string
	args     func(map[string]any) string
	result   func(any) string
	evidence func(any) []AgentEvidence
}

var presenters = map[string]presenter{
	"search_photos":      {title: "照片检索", args: summarizeQueryArgs, result: summarizePhotoResult, evidence: decodeEvidence},
	"query_people":       {title: "查询人物", args: summarizeQueryArgs, result: summarizePhotoResult, evidence: decodeEvidence},
	"read_file":          {title: "读文件", args: summarizeArtifactArgs, result: summarizeReadFileResult},
	"edit_file":          {title: "编辑文件", args: summarizeArtifactArgs, result: summarizeEditFileResult},
	"create_import_task": {title: "创建导入任务", args: summarizeImportPathsArgs, result: summarizeTaskResult},
	"get_import_task":    {title: "查询导入任务", args: summarizeTaskArgs, result: summarizeTaskResult},
	"list_import_tasks":  {title: "导入任务列表", args: summarizeLimitArgs, result: summarizeTaskResult},
	"cancel_import_task": {title: "取消导入任务", args: summarizeTaskArgs, result: summarizeTaskResult},
	"retry_import_task":  {title: "重试导入任务", args: summarizeTaskArgs, result: summarizeTaskResult},
	"load_artifacts":     {title: "读取生成物", args: summarizeArgs, result: summarizeResult},
	"write_file":         {title: "写文件", args: summarizeArtifactArgs, result: summarizeArtifactResult},
}

var defaultPresenter = presenter{
	args:   summarizeArgs,
	result: summarizeResult,
}

func presenterFor(name string) presenter {
	if p, ok := presenters[name]; ok {
		return p
	}
	return defaultPresenter
}

func summarizeQueryArgs(args map[string]any) string {
	if query := stringField(args, "query"); query != "" {
		return "“" + briefText(query, 24) + "”"
	}
	if name := stringField(args, "name"); name != "" {
		return "name: " + briefText(name, 24)
	}
	return summarizeArgs(args)
}

func summarizePhotoResult(response any) string {
	if errText := errorText(response); errText != "" {
		return "错误：" + errText
	}
	if items, ok := resultItems(response); ok {
		return "返回 " + strconv.Itoa(len(items)) + " 张照片"
	}
	return summarizeResult(response)
}

func summarizeReadFileResult(response any) string {
	if errText := errorText(response); errText != "" {
		return "错误：" + errText
	}
	m, ok := response.(map[string]any)
	if !ok {
		return summarizeResult(response)
	}
	path := stringField(m, "path", "file_name", "filename")
	if path == "" {
		return summarizeResult(response)
	}
	return "已读取 " + briefText(path, 32) + "（" + strconv.Itoa(utf8.RuneCountInString(stringField(m, "content"))) + " 字符）"
}

func summarizeEditFileResult(response any) string {
	if errText := errorText(response); errText != "" {
		return "错误：" + errText
	}
	m, ok := response.(map[string]any)
	if !ok {
		return summarizeResult(response)
	}
	path := stringField(m, "path", "file_name", "filename")
	if path == "" {
		return summarizeResult(response)
	}
	detail := "已编辑 " + briefText(path, 32)
	if count, ok := intField(m, "replacements"); ok {
		detail += "（" + strconv.Itoa(count) + " 处"
		if version, ok := intField(m, "version"); ok && version > 0 {
			detail += "，v" + strconv.Itoa(version)
		}
		return detail + "）"
	}
	return detail
}

func summarizeArtifactArgs(args map[string]any) string {
	if name := stringField(args, "path", "file_name", "filename"); name != "" {
		return "“" + briefText(name, 24) + "”"
	}
	return summarizeArgs(args)
}

func summarizeArtifactResult(response any) string {
	if errText := errorText(response); errText != "" {
		return "错误：" + errText
	}
	if m, ok := response.(map[string]any); ok {
		name := stringField(m, "path", "file_name", "filename")
		if name != "" {
			if raw, exists := m["version"]; exists && raw != nil {
				return "已保存 " + briefText(name, 24) + "（v" + shortValue(raw) + "）"
			}
			return "已保存 " + briefText(name, 24)
		}
	}
	return summarizeResult(response)
}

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

func summarizeTaskArgs(args map[string]any) string {
	if id := stringField(args, "task_id", "taskId"); id != "" {
		return "任务 " + briefText(id, 20)
	}
	return summarizeArgs(args)
}

func summarizeLimitArgs(args map[string]any) string {
	if limit, ok := intField(args, "limit"); ok && limit > 0 {
		return "最近 " + strconv.Itoa(limit) + " 项"
	}
	return summarizeArgs(args)
}

func summarizeTaskResult(response any) string {
	if errText := errorText(response); errText != "" {
		return "错误：" + errText
	}
	m, ok := response.(map[string]any)
	if !ok {
		if items, ok := resultItems(response); ok {
			return "返回 " + strconv.Itoa(len(items)) + " 个任务"
		}
		return summarizeResult(response)
	}
	if id := stringField(m, "taskId", "task_id"); id != "" {
		text := "任务 " + briefText(id, 20)
		if total, ok := intField(m, "total"); ok && total > 0 {
			text += " · " + strconv.Itoa(total) + " 个文件"
		}
		if status := taskStatusText(stringField(m, "status")); status != "" {
			text += " · " + status
		}
		return text
	}
	if title := stringField(m, "title"); title != "" {
		return briefText(title, 24)
	}
	if items, ok := resultItems(response); ok {
		return "返回 " + strconv.Itoa(len(items)) + " 个任务"
	}
	return summarizeResult(response)
}

func errorText(response any) string {
	m, ok := response.(map[string]any)
	if !ok {
		return ""
	}
	value, exists := m["error"]
	if !exists || value == nil {
		return ""
	}
	return shortValue(value)
}

func resultItems(response any) ([]any, bool) {
	if m, ok := response.(map[string]any); ok {
		for _, key := range []string{"result", "output"} {
			if items, ok := m[key].([]any); ok {
				return items, true
			}
		}
	}
	if items, ok := response.([]any); ok {
		return items, true
	}
	return nil, false
}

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

func briefText(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	runes := []rune(text)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes-1]) + "…"
}

// EvidenceSet 在一轮对话内按 ID/Path 去重证据。
type EvidenceSet struct {
	items []AgentEvidence
	seen  map[evidenceKey]bool
}

type evidenceKey struct {
	id   int64
	path string
}

// Append 追加证据并返回去重后的快照。
func (s *EvidenceSet) Append(items []AgentEvidence) []AgentEvidence {
	if s.seen == nil {
		s.seen = make(map[evidenceKey]bool)
	}
	for _, item := range items {
		key := evidenceKey{id: item.ID, path: item.Path}
		if s.seen[key] || (item.ID == 0 && item.Path == "" && item.Caption == "") {
			continue
		}
		s.seen[key] = true
		s.items = append(s.items, item)
	}
	return append([]AgentEvidence(nil), s.items...)
}

// Items 返回当前证据快照。
func (s *EvidenceSet) Items() []AgentEvidence {
	return append([]AgentEvidence(nil), s.items...)
}

// Reset 清空集合。
func (s *EvidenceSet) Reset() {
	s.items = nil
	s.seen = nil
}

// ArtifactSet 按文件名保存最新生成物元数据。
type ArtifactSet struct {
	items []AgentArtifact
}

// Append 追加或替换生成物，并返回快照。
func (s *ArtifactSet) Append(items []AgentArtifact) []AgentArtifact {
	for _, item := range items {
		replaced := false
		for i := range s.items {
			if s.items[i].FileName == item.FileName {
				s.items[i] = item
				replaced = true
				break
			}
		}
		if !replaced {
			s.items = append(s.items, item)
		}
	}
	return s.Items()
}

// Items 返回当前生成物快照。
func (s *ArtifactSet) Items() []AgentArtifact {
	return append([]AgentArtifact(nil), s.items...)
}

// Reset 清空集合。
func (s *ArtifactSet) Reset() {
	s.items = nil
}

// FromADKEvent 把 ADK 事件归一化成 StepEvent。它是唯一读取
// Content.Parts 与 Actions.ArtifactDelta 的地方，并忽略 Partial 事件。
func FromADKEvent(ev *session.Event, lookup ArtifactMetaLookup) []StepEvent {
	if ev == nil || ev.Partial {
		return nil
	}

	out := make([]StepEvent, 0)
	if ev.ErrorMessage != "" || ev.ErrorCode != "" {
		errText := ev.ErrorMessage
		if errText == "" {
			errText = ev.ErrorCode
		}
		out = append(out, StepEvent{
			Kind:         StepError,
			InvocationID: ev.InvocationID,
			EventID:      ev.ID,
			Err:          errText,
			At:           ev.Timestamp,
		})
	}

	if ev.Content != nil {
		// pendingText 收集同一事件里排在工具调用之前的正文，也就是预叙文本。
		// 它只挂到这一响应的第一个调用上，避免同一个响应里有多个调用时重复出现。
		var pendingText string
		for i, part := range ev.Content.Parts {
			if part == nil {
				continue
			}
			switch {
			case part.FunctionCall != nil:
				call := part.FunctionCall
				p := presenterFor(call.Name)
				out = append(out, StepEvent{
					Kind:         StepCall,
					InvocationID: ev.InvocationID,
					EventID:      ev.ID,
					PartIndex:    i,
					CallID:       call.ID,
					Name:         call.Name,
					Title:        presenterTitle(p, call.Name),
					ArgsText:     presenterArgs(p, call.Args),
					Text:         pendingText,
					At:           ev.Timestamp,
				})
				pendingText = ""
			case part.FunctionResponse != nil:
				resp := part.FunctionResponse
				p := presenterFor(resp.Name)
				var evidence []AgentEvidence
				if p.evidence != nil {
					evidence = p.evidence(resp.Response)
				}
				errText := ""
				if raw, ok := resp.Response["error"]; ok && raw != nil {
					errText = shortValue(raw)
				}
				out = append(out, StepEvent{
					Kind:         StepResponse,
					InvocationID: ev.InvocationID,
					EventID:      ev.ID,
					PartIndex:    i,
					CallID:       resp.ID,
					Name:         resp.Name,
					Title:        presenterTitle(p, resp.Name),
					ResultText:   presenterResult(p, resp.Response),
					Err:          errText,
					Evidence:     evidence,
					At:           ev.Timestamp,
				})
			case part.Text != "" && !part.Thought && ev.Author != "user":
				// 用户提问也是一条正文非空的事件（adk-go runner/runner.go:1384-1400），
				// 靠作者判断把它排除掉，不然提问会被当成模型正文。
				out = append(out, StepEvent{
					Kind:         StepText,
					InvocationID: ev.InvocationID,
					EventID:      ev.ID,
					PartIndex:    i,
					Text:         part.Text,
					At:           ev.Timestamp,
				})
				pendingText += part.Text
			}
		}
	}

	if len(ev.Actions.ArtifactDelta) > 0 {
		names := make([]string, 0, len(ev.Actions.ArtifactDelta))
		for name := range ev.Actions.ArtifactDelta {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			version := ev.Actions.ArtifactDelta[name]
			meta := AgentArtifact{FileName: name, Version: version, Missing: true}
			if lookup != nil {
				if found, err := lookup(name, version); err == nil {
					meta = found
				}
			}
			artifact := meta
			out = append(out, StepEvent{
				Kind:         StepArtifact,
				InvocationID: ev.InvocationID,
				EventID:      ev.ID,
				Artifact:     &artifact,
				At:           ev.Timestamp,
			})
		}
	}

	return out
}

// Apply 是唯一决定建行、更新行、错误/中断、耗时、证据与生成物增量的地方。
func Apply(steps []AgentStep, e StepEvent) ApplyResult {
	out := append([]AgentStep(nil), steps...)
	res := ApplyResult{Steps: out}

	switch e.Kind {
	case StepText:
		// 正文片段不建步骤行，只把文本交出去，由调用方决定放在正文的哪个位置。
		res.Text += e.Text

	case StepCall:
		if findStep(out, e.Key()) >= 0 {
			return res
		}
		out = append(out, AgentStep{
			ID:        e.Key(),
			EventID:   e.EventID,
			Name:      e.Name,
			Title:     e.Title,
			Status:    "running",
			ArgsText:  e.ArgsText,
			Preview:   e.Text,
			StartedAt: e.At,
		})

	case StepResponse:
		res.Evidence = append([]AgentEvidence(nil), e.Evidence...)
		status := "ok"
		resultText := e.ResultText
		if e.Err != "" {
			status = "error"
			resultText = e.Err
			if e.ResultText != "" && e.ResultText != e.Err {
				resultText += "：" + e.ResultText
			}
		}
		idx := findStep(out, e.Key())
		if idx < 0 {
			out = append(out, AgentStep{
				ID:         e.Key(),
				EventID:    e.EventID,
				Name:       e.Name,
				Title:      e.Title,
				Status:     status,
				ResultText: resultText,
				StartedAt:  e.At,
			})
			break
		}
		out[idx].Status = status
		out[idx].ResultText = resultText
		if e.Name != "" {
			out[idx].Name = e.Name
		}
		if e.Title != "" {
			out[idx].Title = e.Title
		}
		if status == "ok" && e.At.After(out[idx].StartedAt) {
			out[idx].Duration = e.At.Sub(out[idx].StartedAt)
		}

	case StepError:
		errText := e.Err
		if errText == "" {
			errText = e.FinishReason
		}
		if e.CallID != "" {
			if idx := findStep(out, e.Key()); idx >= 0 {
				out[idx].Status = "error"
				out[idx].ResultText = errText
			}
			break
		}
		marked := false
		for i := range out {
			if out[i].Status == "running" {
				out[i].Status = "error"
				out[i].ResultText = errText
				marked = true
			}
		}
		if !marked {
			out = append(out, AgentStep{
				ID:         e.Key(),
				EventID:    e.EventID,
				Name:       e.Name,
				Title:      e.Title,
				Status:     "error",
				ResultText: errText,
				StartedAt:  e.At,
			})
		}

	case StepFinish:
		for i := range out {
			if out[i].Status == "running" {
				out[i].Status = "interrupted"
				out[i].ResultText = ""
				out[i].Duration = 0
			}
		}

	case StepArtifact:
		if e.Artifact != nil {
			res.Artifacts = []AgentArtifact{*e.Artifact}
		}
	}

	res.Steps = out
	return res
}

// Steps 把历史事件 fold 成按 invocation_id 分组的 TurnSteps。
func Steps(events []*session.Event, lookup ArtifactMetaLookup) []TurnSteps {
	turns := make([]TurnSteps, 0)
	byInvocation := make(map[string]int)
	evidenceSets := make(map[int]*EvidenceSet)
	evidenceByStep := make(map[int]map[string]*EvidenceSet)
	artifactSets := make(map[int]*ArtifactSet)
	usageByTurn := make(map[int]TokenUsage)
	ensureTurn := func(inv string) int {
		if idx, ok := byInvocation[inv]; ok {
			return idx
		}
		turns = append(turns, TurnSteps{InvocationID: inv, EvidenceByStep: make(map[string][]AgentEvidence)})
		idx := len(turns) - 1
		byInvocation[inv] = idx
		evidenceSets[idx] = &EvidenceSet{}
		evidenceByStep[idx] = make(map[string]*EvidenceSet)
		artifactSets[idx] = &ArtifactSet{}
		return idx
	}

	for _, ev := range events {
		if ev == nil {
			continue
		}
		if ev.InvocationID != "" && ev.UsageMetadata != nil {
			idx := ensureTurn(ev.InvocationID)
			usageByTurn[idx] = AddEventUsage(usageByTurn[idx], ev)
		}
		for _, se := range FromADKEvent(ev, lookup) {
			idx := ensureTurn(se.InvocationID)
			turn := &turns[idx]
			if se.EventID != "" && !containsString(turn.AnchorEventIDs, se.EventID) {
				turn.AnchorEventIDs = append(turn.AnchorEventIDs, se.EventID)
			}
			ar := Apply(turn.Steps, se)
			turn.Steps = ar.Steps
			if ar.Text != "" {
				// 同一事件的多个文本片段合成一段；不同事件各占一段，
				// 顺序就是事件顺序，也就是「预叙文本 → 工具卡片 → 最终回答」的顺序依据。
				if n := len(turn.Texts); n > 0 && turn.Texts[n-1].EventID == se.EventID {
					turn.Texts[n-1].Text += ar.Text
				} else {
					turn.Texts = append(turn.Texts, TurnText{EventID: se.EventID, Text: ar.Text, At: se.At})
				}
			}
			turn.Evidence = evidenceSets[idx].Append(ar.Evidence)
			if len(ar.Evidence) > 0 {
				key := se.Key()
				set := evidenceByStep[idx][key]
				if set == nil {
					set = &EvidenceSet{}
					evidenceByStep[idx][key] = set
				}
				turn.EvidenceByStep[key] = set.Append(ar.Evidence)
			}
			turn.Artifacts = artifactSets[idx].Append(ar.Artifacts)
		}
	}

	for i := range turns {
		turns[i].Usage = usageByTurn[i]
		for j := range turns[i].Steps {
			if turns[i].Steps[j].Status == "running" {
				turns[i].Steps[j].Status = "interrupted"
				turns[i].Steps[j].ResultText = ""
				turns[i].Steps[j].Duration = 0
			}
		}
	}
	return turns
}

func findStep(steps []AgentStep, key string) int {
	for i := range steps {
		if steps[i].ID == key {
			return i
		}
	}
	return -1
}

func presenterTitle(p presenter, name string) string {
	if p.title != "" {
		return p.title
	}
	return name
}

func presenterArgs(p presenter, args map[string]any) string {
	if p.args != nil {
		return p.args(args)
	}
	return summarizeArgs(args)
}

func presenterResult(p presenter, response any) string {
	if p.result != nil {
		return p.result(response)
	}
	return summarizeResult(response)
}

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

func summarizeResult(response any) string {
	if response == nil {
		return ""
	}
	if m, ok := response.(map[string]any); ok {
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
	return shortValue(response)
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

func decodeEvidence(response any) []AgentEvidence {
	if response == nil {
		return nil
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Result []AgentEvidence `json:"result"`
		Output []AgentEvidence `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		if items := cleanEvidence(wrapped.Result); len(items) > 0 {
			return items
		}
		if items := cleanEvidence(wrapped.Output); len(items) > 0 {
			return items
		}
	}
	var direct []AgentEvidence
	if err := json.Unmarshal(raw, &direct); err == nil {
		return cleanEvidence(direct)
	}
	return nil
}

func cleanEvidence(items []AgentEvidence) []AgentEvidence {
	out := make([]AgentEvidence, 0, len(items))
	for _, item := range items {
		if item.ID == 0 && item.Path == "" && item.Caption == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

func findStepByID(steps []AgentStep, id string) int {
	return findStep(steps, id)
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
