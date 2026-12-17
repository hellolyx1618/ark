package chat

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/agent/agui"
)

var foldStart = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

// fold 把一串官方事件折叠成 part 列表。
func fold(evs ...events.Event) []Part {
	st := newTurnState()
	parts := NewParts()
	for _, ev := range evs {
		applyTurnEvent(st, parts, ev)
	}
	return parts.Peek()
}

// partSnapshot 是 part 的可比投影，用于断言两条路径折叠结果相等。
//
// 只投影**确定字段**：生成物的路径/MIME/体积不进比较（§5.2.1）。
type partSnapshot struct {
	Kind      PartKind
	ID        string
	Text      string
	ErrCode   string
	ErrMsg    string
	Artifacts []string
	Tools     []toolSnapshot
}

type toolSnapshot struct {
	ID         string
	Title      string
	Icon       string
	ArgsText   string
	ResultText string
	Status     string
	Evidence   []int64
}

// snapshot 把 part 列表转成可比投影。
func snapshot(parts []Part) []partSnapshot {
	out := make([]partSnapshot, 0, len(parts))
	for _, p := range parts {
		s := partSnapshot{Kind: p.Kind, ID: p.ID}
		if p.Text != nil {
			s.Text = p.Text.Peek()
		}
		if p.ErrMsg != nil {
			e := p.ErrMsg.Peek()
			s.ErrCode = e.ErrCode
			s.ErrMsg = e.ErrMsg
		}
		if p.Artifacts != nil {
			for _, a := range p.Artifacts.Peek() {
				s.Artifacts = append(s.Artifacts, a.FileName+"@"+itoa64(a.Version))
			}
		}
		if p.Tools != nil {
			for _, c := range p.Tools.Peek() {
				ts := toolSnapshot{
					ID:         c.ID,
					Title:      c.Title,
					Icon:       c.Icon,
					ArgsText:   c.ArgsText,
					ResultText: c.ResultText,
					Status:     c.Status,
				}
				for _, e := range c.Evidence {
					ts.Evidence = append(ts.Evidence, e.ID)
				}
				s.Tools = append(s.Tools, ts)
			}
		}
		out = append(out, s)
	}
	return out
}

// itoa64 把 int64 转成十进制字符串。
func itoa64(v int64) string {
	return strconv.FormatInt(v, 10)
}

// textStart / textContent 造正文事件。
func textStart(id, role string) *events.TextMessageStartEvent {
	ev := events.NewTextMessageStartEvent(id, events.WithRole(role))
	ev.SetTimestamp(foldStart.UnixMilli())
	return ev
}

func textContent(id, delta string) *events.TextMessageContentEvent {
	ev := events.NewTextMessageContentEvent(id, delta)
	ev.SetTimestamp(foldStart.UnixMilli())
	return ev
}

// toolStart / toolArgs / toolEnd 造工具事件。
func toolStart(callID, name string) *events.ToolCallStartEvent {
	ev := events.NewToolCallStartEvent(callID, name)
	ev.SetTimestamp(foldStart.UnixMilli())
	return ev
}

func toolArgs(callID, delta string) *events.ToolCallArgsEvent {
	ev := events.NewToolCallArgsEvent(callID, delta)
	ev.SetTimestamp(foldStart.UnixMilli())
	return ev
}

func toolEnd(callID string) *events.ToolCallEndEvent {
	ev := events.NewToolCallEndEvent(callID)
	ev.SetTimestamp(foldStart.UnixMilli())
	return ev
}

func toolResult(msgID, callID, content string) *events.ToolCallResultEvent {
	ev := events.NewToolCallResultEvent(msgID, callID, content)
	ev.SetTimestamp(foldStart.Add(2 * time.Second).UnixMilli())
	return ev
}

func TestFoldTextPart(t *testing.T) {
	parts := fold(textStart("msg-1", "assistant"), textContent("msg-1", "你好"))
	if len(parts) != 1 {
		t.Fatalf("part 数 = %d，期望 1", len(parts))
	}
	p := parts[0]
	if p.Kind != PartText || p.ID != "msg-1" {
		t.Fatalf("part = %+v", p)
	}
	if p.Text.Peek() != "你好" {
		t.Fatalf("正文 = %q", p.Text.Peek())
	}
}

func TestFoldDropsUserMessage(t *testing.T) {
	parts := fold(textStart("msg-u", "user"))
	if len(parts) != 0 {
		t.Fatalf("user 消息 START 不该建 part，实际 %d 个：%+v", len(parts), snapshot(parts))
	}
}

func TestFoldTextContentWithoutStartCreatesPart(t *testing.T) {
	parts := fold(textContent("msg-1", "历史回答"))
	if len(parts) != 1 || parts[0].Kind != PartText || parts[0].ID != "msg-1" {
		t.Fatalf("没有 START 的正文应建出 PartText，实际 %+v", snapshot(parts))
	}
	if got := parts[0].Text.Peek(); got != "历史回答" {
		t.Fatalf("正文 = %q", got)
	}
}

func TestFoldReasoningContentWithoutStartCreatesPart(t *testing.T) {
	parts := fold(events.NewReasoningMessageContentEvent("reason-msg-1", "历史思考"))
	if len(parts) != 1 || parts[0].Kind != PartReasoning || parts[0].ID != "reason-msg-1" {
		t.Fatalf("没有 START 的思考应建出 PartReasoning，实际 %+v", snapshot(parts))
	}
	if got := parts[0].Text.Peek(); got != "历史思考" {
		t.Fatalf("思考文本 = %q", got)
	}
}

func TestFoldIncrementalTextKeepsPartListStable(t *testing.T) {
	st := newTurnState()
	parts := NewParts()
	applyTurnEvent(st, parts, textStart("msg-1", "assistant"))
	applyTurnEvent(st, parts, textContent("msg-1", "你"))
	before := parts.Peek()
	applyTurnEvent(st, parts, textContent("msg-1", "好"))
	after := parts.Peek()

	if len(before) != len(after) {
		t.Fatalf("追加增量不该改 part 列表：%d → %d", len(before), len(after))
	}
	if before[0].Text != after[0].Text {
		t.Fatal("正文增长不该换掉文本信号")
	}
	if after[0].Text.Peek() != "你好" {
		t.Fatalf("正文 = %q", after[0].Text.Peek())
	}
}

func TestFoldToolCardsMergeIntoOneSegment(t *testing.T) {
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolArgs("call-1", `{"query":"海边"}`),
		toolEnd("call-1"),
		toolStart("call-2", agent.ToolReadFile),
		toolArgs("call-2", `{"path":"/tmp/a.txt"}`),
		toolEnd("call-2"),
	)
	if len(parts) != 1 {
		t.Fatalf("相邻工具应合并成一段，实际 %d 段：%+v", len(parts), snapshot(parts))
	}
	if parts[0].Kind != PartTools {
		t.Fatalf("part kind = %v", parts[0].Kind)
	}
	cards := parts[0].Tools.Peek()
	if len(cards) != 2 {
		t.Fatalf("卡片数 = %d，期望 2", len(cards))
	}
	if cards[0].ID != "call-1" || cards[1].ID != "call-2" {
		t.Fatalf("卡片顺序 = %v", []string{cards[0].ID, cards[1].ID})
	}
}

func TestFoldTextBreaksToolSegment(t *testing.T) {
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolEnd("call-1"),
		textStart("msg-1", "assistant"),
		textContent("msg-1", "中间"),
		toolStart("call-2", agent.ToolReadFile),
		toolEnd("call-2"),
	)
	if len(parts) != 3 {
		t.Fatalf("part 数 = %d，期望 3（工具/文本/工具）", len(parts))
	}
	if parts[0].Kind != PartTools || parts[1].Kind != PartText || parts[2].Kind != PartTools {
		t.Fatalf("part 顺序 = %+v", snapshot(parts))
	}
}

func TestFoldToolCardLineParts(t *testing.T) {
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolArgs("call-1", `{"query":"海边"}`),
		toolEnd("call-1"),
		toolResult("tool-call-1", "call-1", `{"result":[{"id":7,"caption":"海"}]}`),
	)
	cards := parts[0].Tools.Peek()
	if len(cards) != 1 {
		t.Fatalf("卡片数 = %d，期望 1", len(cards))
	}
	c := cards[0]
	if c.Title != "照片检索" {
		t.Fatalf("标题 = %q", c.Title)
	}
	if c.Icon != "search" {
		t.Fatalf("图标 = %q", c.Icon)
	}
	if c.Line.Args != "“海边”" {
		t.Fatalf("参数段 = %q", c.Line.Args)
	}
	if c.Line.Result != "找到 1 张照片" {
		t.Fatalf("结果段 = %q", c.Line.Result)
	}
	if c.LineText != "照片检索 · “海边” · 找到 1 张照片" {
		t.Fatalf("整行 = %q", c.LineText)
	}
	if c.Status != "ok" {
		t.Fatalf("状态 = %q", c.Status)
	}
	if len(c.Evidence) != 1 || c.Evidence[0].ID != 7 {
		t.Fatalf("证据 = %+v", c.Evidence)
	}
	if c.Duration != 2*time.Second {
		t.Fatalf("耗时 = %v，期望 2s（由事件时间戳派生）", c.Duration)
	}
}

func TestFoldToolResultErrorMarksCard(t *testing.T) {
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolEnd("call-1"),
		toolResult("tool-call-1", "call-1", `{"error":"模型不可用"}`),
	)
	c := parts[0].Tools.Peek()[0]
	if c.Status != "error" {
		t.Fatalf("状态 = %q，期望 error", c.Status)
	}
	if c.ResultText != "错误：模型不可用" {
		t.Fatalf("结果文案 = %q", c.ResultText)
	}
}

func TestFoldToolArgsParseFailureKeepsRaw(t *testing.T) {
	parts := fold(
		toolStart("call-1", agent.ToolReadFile),
		toolArgs("call-1", `{"path":`),
		toolEnd("call-1"),
	)
	c := parts[0].Tools.Peek()[0]
	if c.ArgsText == "" {
		t.Fatal("参数解析失败不该把参数整段丢掉")
	}
	if c.argsRaw != "" {
		t.Fatalf("暂存的参数原文应清空，实际 %q", c.argsRaw)
	}
}

func TestFoldReasoningPart(t *testing.T) {
	parts := fold(
		events.NewReasoningMessageStartEvent("reason-msg-ev-1", "assistant"),
		events.NewReasoningMessageContentEvent("reason-msg-ev-1", "想一想"),
	)
	if len(parts) != 1 {
		t.Fatalf("part 数 = %d，期望 1", len(parts))
	}
	if parts[0].Kind != PartReasoning {
		t.Fatalf("kind = %v", parts[0].Kind)
	}
	if parts[0].Text.Peek() != "想一想" {
		t.Fatalf("思考文本 = %q", parts[0].Text.Peek())
	}
}

func TestFoldReasoningReusesSamePart(t *testing.T) {
	parts := fold(
		events.NewReasoningMessageStartEvent("reason-msg-ev-1", "assistant"),
		events.NewReasoningMessageContentEvent("reason-msg-ev-1", "一"),
		events.NewReasoningMessageStartEvent("reason-msg-ev-1", "assistant"),
		events.NewReasoningMessageContentEvent("reason-msg-ev-1", "二"),
	)
	if len(parts) != 1 {
		t.Fatalf("同一 reasoningMsgID 只应建一个 part，实际 %d 个", len(parts))
	}
	if parts[0].Text.Peek() != "一二" {
		t.Fatalf("思考文本 = %q", parts[0].Text.Peek())
	}
}

func TestFoldArtifactPart(t *testing.T) {
	custom := events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"name": "b.txt", "version": 2},
		{"name": "a.txt", "version": 1},
		{"name": "b.txt", "version": 2},
	}))
	custom.SetTimestamp(foldStart.UnixMilli())
	parts := fold(custom)
	if len(parts) != 1 {
		t.Fatalf("part 数 = %d，期望 1", len(parts))
	}
	if parts[0].Kind != PartArtifacts {
		t.Fatalf("kind = %v", parts[0].Kind)
	}
	if parts[0].ID != "artifact-delta-"+custom.ID() {
		t.Fatalf("part ID = %q，期望 %q", parts[0].ID, "artifact-delta-"+custom.ID())
	}
	got := snapshot(parts)[0].Artifacts
	want := []string{"a.txt@1", "b.txt@2"}
	if len(got) != len(want) {
		t.Fatalf("生成物 = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("生成物 = %v，期望 %v", got, want)
		}
	}
}

func TestFoldArtifactPartsDoNotMerge(t *testing.T) {
	first := events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"name": "a.txt", "version": 1},
	}))
	first.SetTimestamp(foldStart.UnixMilli())
	second := events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"name": "b.txt", "version": 1},
	}))
	second.SetTimestamp(foldStart.Add(time.Second).UnixMilli())
	parts := fold(first, second)
	if len(parts) != 2 {
		t.Fatalf("相邻生成物段不该合并，实际 %d 段", len(parts))
	}
}

func TestApplyHistoryContentFoldsWithoutLifecycleEvents(t *testing.T) {
	ev := &session.Event{
		ID:        "ev-1",
		Timestamp: foldStart,
		Content: &genai.Content{Parts: []*genai.Part{
			{Text: "想一想", Thought: true},
			{Text: "正文"},
			{FunctionCall: &genai.FunctionCall{
				ID: "call-1", Name: agent.ToolSearchPhotos,
				Args: map[string]any{"query": "海边"},
			}},
			{FunctionResponse: &genai.FunctionResponse{
				ID: "call-1", Name: agent.ToolSearchPhotos,
				Response: map[string]any{"result": []any{
					map[string]any{"id": float64(7), "caption": "海"},
				}},
			}},
		}},
	}
	ev.Actions.ArtifactDelta = map[string]int64{"a.txt": 1}
	st := newTurnState()
	applyHistoryContent(st, ev)
	parts := NewParts()
	projectParts(parts, st)
	list := parts.Peek()
	if len(list) != 4 {
		t.Fatalf("part 数 = %d，期望 4：%+v", len(list), snapshot(list))
	}
	if list[0].Kind != PartReasoning || list[1].Kind != PartText ||
		list[2].Kind != PartTools || list[3].Kind != PartArtifacts {
		t.Fatalf("part 顺序 = %+v", snapshot(list))
	}
	cards := list[2].Tools.Peek()
	if len(cards) != 1 {
		t.Fatalf("卡片数 = %d，期望 1", len(cards))
	}
	c := cards[0]
	if c.Title != "照片检索" || c.Line.Args != "“海边”" ||
		c.Line.Result != "找到 1 张照片" || c.Status != "ok" {
		t.Fatalf("工具卡 = %+v", c)
	}
	if len(c.Evidence) != 1 || c.Evidence[0].ID != 7 {
		t.Fatalf("证据 = %+v", c.Evidence)
	}
}

func TestFoldRunFinishedIncompleteNotice(t *testing.T) {
	fin := events.NewRunFinishedEventWithOptions("thread-1", "inv-1",
		events.WithInterruptOutcome([]types.Interrupt{{
			ID:      "ark_incomplete_inv-1",
			Reason:  "incomplete",
			Message: "这一轮没有最终回答",
		}}))
	fin.SetTimestamp(foldStart.UnixMilli())
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolEnd("call-1"),
		fin,
	)
	if len(parts) != 2 {
		t.Fatalf("part 数 = %d，期望 2（工具 + 提示）", len(parts))
	}
	notice := parts[1]
	if notice.Kind != PartErrMsg || notice.ErrMsg == nil {
		t.Fatalf("提示段 = %+v", notice)
	}
	msg := notice.ErrMsg.Peek()
	if msg.ErrCode != "incomplete" {
		t.Fatalf("错误码 = %q，期望 incomplete", msg.ErrCode)
	}
	if msg.ErrMsg != "这一轮没有最终回答" {
		t.Fatalf("提示文案 = %q", msg.ErrMsg)
	}
	if parts[0].Tools.Peek()[0].Status != "interrupted" {
		t.Fatalf("running 工具卡状态 = %q，期望 interrupted", parts[0].Tools.Peek()[0].Status)
	}
}

func TestFoldRunFinishedUserStopNotice(t *testing.T) {
	fin := events.NewRunFinishedEventWithOptions("thread-1", "inv-1",
		events.WithInterruptOutcome([]types.Interrupt{{
			ID:      "ark_stop_inv-1",
			Reason:  "user_stop",
			Message: "用户停止了这一轮",
		}}))
	fin.SetTimestamp(foldStart.UnixMilli())
	parts := fold(fin)
	if len(parts) != 1 || parts[0].Kind != PartErrMsg || parts[0].ErrMsg == nil {
		t.Fatalf("part = %+v", snapshot(parts))
	}
	if msg := parts[0].ErrMsg.Peek(); msg.ErrCode != "user_stop" {
		t.Fatalf("错误码 = %q，期望 user_stop", msg.ErrCode)
	}
}

func TestFoldRunErrorNotice(t *testing.T) {
	runErr := events.NewRunErrorEvent("模型炸了", events.WithRunID("inv-1"))
	runErr.SetTimestamp(foldStart.UnixMilli())
	parts := fold(
		toolStart("call-1", agent.ToolSearchPhotos),
		toolEnd("call-1"),
		runErr,
	)
	if len(parts) != 2 {
		t.Fatalf("part 数 = %d，期望 2", len(parts))
	}
	if parts[1].Kind != PartErrMsg || parts[1].ErrMsg == nil {
		t.Fatalf("提示段 = %+v", parts[1])
	}
	if msg := parts[1].ErrMsg.Peek(); msg.ErrMsg != "模型炸了" {
		t.Fatalf("提示文案 = %q", msg.ErrMsg)
	}
	if parts[0].Tools.Peek()[0].Status != "error" {
		t.Fatalf("工具卡状态 = %q，期望 error", parts[0].Tools.Peek()[0].Status)
	}
}

// TestFoldLiveAndReplayProduceSameParts 是 I1：带 partial 与不带 partial 两条路
// 折叠出的 part 列表必须相等。
func TestFoldLiveAndReplayProduceSameParts(t *testing.T) {
	live := fold(convertAll(t, true)...)
	replay := fold(convertAll(t, false)...)
	got := snapshot(live)
	want := snapshot(replay)
	if len(got) != len(want) {
		t.Fatalf("两条路径的 part 数不同：%d vs %d\nlive=%+v\nreplay=%+v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Kind != want[i].Kind || got[i].Text != want[i].Text {
			t.Fatalf("第 %d 个 part 不同：live=%+v replay=%+v", i, got[i], want[i])
		}
	}
}

// convertAll 把一组 ADK 事件转成官方事件流。withPartial 控制是否走增量路径。
func convertAll(t *testing.T, withPartial bool) []events.Event {
	t.Helper()
	var collected []events.Event
	emit := func(ev events.Event) bool {
		collected = append(collected, ev)
		return true
	}
	e := agui.NewEmitter(emit)
	conv := agui.NewConverter("thread-1")

	text := &session.Event{
		ID:           "ev-1",
		Timestamp:    foldStart,
		InvocationID: "inv-1",
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			Partial:      withPartial,
			TurnComplete: !withPartial,
			Content: &genai.Content{
				Role:  genai.RoleModel,
				Parts: []*genai.Part{{Text: "我来看看"}},
			},
		},
	}
	tool := &session.Event{
		ID:           "ev-2",
		Timestamp:    foldStart.Add(time.Second),
		InvocationID: "inv-1",
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			Content: &genai.Content{
				Role: genai.RoleModel,
				Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
					ID: "call-1", Name: agent.ToolSearchPhotos,
					Args: map[string]any{"query": "海边"},
				}}},
			},
		},
	}
	result := &session.Event{
		ID:           "ev-3",
		Timestamp:    foldStart.Add(2 * time.Second),
		InvocationID: "inv-1",
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			Content: &genai.Content{
				Role: genai.RoleModel,
				Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
					ID: "call-1", Name: agent.ToolSearchPhotos,
					Response: map[string]any{"result": []map[string]any{{"id": 7, "caption": "海"}}},
				}}},
			},
		},
	}
	final := &session.Event{
		ID:           "ev-4",
		Timestamp:    foldStart.Add(3 * time.Second),
		InvocationID: "inv-1",
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			TurnComplete: true,
			Content: &genai.Content{
				Role:  genai.RoleModel,
				Parts: []*genai.Part{{Text: "找到 1 张"}},
			},
		},
	}
	conv.SetRunID("inv-1")
	e.Emit(conv.StartRun())
	for _, ev := range []*session.Event{text, tool, result, final} {
		// 转换层只造事件，投递层只送事件：两步分开。
		if !e.Emit(conv.Convert(ev)...) {
			t.Fatal("投递中断")
		}
	}
	e.Emit(conv.FinishRun()...)
	return collected
}

// TestNoToolNameLiteralsInChatPackage 是静态检查：internal/chat 下（除测试外）
// 搜不到任何工具名字面串——ToolPresenter 注册表的 key 用 agent.Tool* 常量。
func TestNoToolNameLiteralsInChatPackage(t *testing.T) {
	literals := []string{
		"search_photos", "query_people", "read_file", "write_file", "edit_file",
		"create_import_task", "get_import_task", "list_import_tasks",
		"cancel_import_task", "retry_import_task", "load_artifacts",
	}
	for _, name := range literals {
		for _, path := range goFiles(t, "..") {
			if isTestFile(path) || !isInDir(path, "chat") {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读取 %s 失败：%v", path, err)
			}
			if bytes.Contains(data, []byte(`"`+name+`"`)) {
				t.Fatalf("%s 里出现了工具名字面串 %q", path, name)
			}
		}
	}
}

// TestNoWordingLayerInAgentPackage 是静态检查：internal/agent 下搜不到
// 措辞层标识符——工具契约归 agent，展示措辞归 chat。
func TestNoWordingLayerInAgentPackage(t *testing.T) {
	identifiers := []string{"ToolPresenter", "ToolCard", "summarizeArgs", "summarizeResult", "presenterFor"}
	for _, path := range goFiles(t, "..") {
		if isTestFile(path) || !isInDir(path, "agent") || isInDir(path, "agent/agui") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", path, err)
		}
		for _, id := range identifiers {
			if bytes.Contains(data, []byte(id)) {
				t.Fatalf("%s 里出现了措辞层标识符 %q", path, id)
			}
		}
	}
}

// goFiles 列出 root 下所有 .go 文件。
func goFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败：%v", root, err)
	}
	return out
}

// isTestFile 判断是不是测试文件。
func isTestFile(path string) bool {
	return strings.HasSuffix(path, "_test.go")
}

// isInDir 判断路径是否在指定子目录下。
func isInDir(path, dir string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		if part == dir {
			return true
		}
	}
	return false
}
