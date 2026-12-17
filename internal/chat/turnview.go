package chat

import (
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
)

// 这里是**视图投影层**：把 turnstate.go 的纯 Go 归约状态投影成 MyGo 信号列表。
//
// 三层分界：
//
//	转换层（internal/agent/agui）  产 events.Event，不认识界面
//	归约层（internal/gui/turnstate） 事件 → 纯 Go 的 turnState，不持有信号
//	投影层（internal/gui/turnview）  turnState → Part 列表（信号视图）
//
// 渲染层（internal/gui/gui.go）只读 Part 及其信号，不关心归约索引。
// 协议状态只存在 turnState.parts 里；Part 里的信号是给界面跟随时用的叶子。
// 折叠层**不认识任何工具名**：标题/图标/摘要/证据由 gui 包的 ToolPresenter 查得（§6.4、§7.5）。

// PartKind 是轮内一段内容的类型。
type PartKind int

const (
	// PartText 是正文文本，流式增长。
	PartText PartKind = iota
	// PartTools 是连续的若干次工具调用，合成一段。
	PartTools
	// PartReasoning 是思考内容，折叠成默认收起的「思考过程」块（§11.3 已定）。
	PartReasoning
	// PartArtifacts 是生成物元数据，从 artifact_delta 折叠出。
	PartArtifacts
	// PartErrMsg 是错误、用户停止等提示。
	PartErrMsg
	// PartInterrupt 是可恢复的 HITL 审批/输入卡（§5.10、§7.6）。一期不使用。
	PartInterrupt
)

// Part 是一轮里的一段内容。段的顺序就是事件的顺序。
//
// 内容的载体是信号而不是字段：Part 本身只含指针与标量，ui.For 比较 item 时指针相等即相等——
// 正文增长不会重建行。
type Part struct {
	// ID 是段在消息内的稳定身份，按 Kind 派生：
	//
	//	PartText       AG-UI 正文 MessageID（"msg-" + 首个正文事件 ID）
	//	PartReasoning  AG-UI 思考 MessageID（"reason-msg-" + 事件 ID）
	//	PartTools      "tools-" + 该段首张工具卡的 ToolCallID
	//	PartArtifacts  "artifact-delta-" + CustomEvent 的 BaseEvent.ID（无时间戳时用 RunID）
	//	PartErrMsg     "errmsg-<stop|incomplete|error|failed>-" + RunID / InvocationID / 消息 ID
	//
	// ui.For 用它做列表 key；折叠层用 (Kind, ID) 查找、去重和复用段。
	ID        string
	Kind      PartKind               // 段类型
	Text      *ui.Signal[string]     // PartText / PartReasoning
	Tools     *ui.Signal[[]ToolCard] // PartTools
	Artifacts *ui.Signal[[]Artifact] // PartArtifacts
	ErrMsg    *ui.Signal[ErrMsg]     // PartErrMsg
}

// ErrMsg 是一条错误/中断提示：错误码与展示文案。
type ErrMsg struct {
	ErrCode string
	ErrMsg  string
}

// Artifact 是一条生成物元数据。
//
// 生成物的路径、MIME、体积会随文件被删、改名、重新生成而变化，
// 因此它不进 AG-UI 事件流，界面按需另行补全。
type Artifact struct {
	FileName string
	Version  int64
	MimeType string
	Size     int64
	Path     string // 磁盘上的真实路径，卡片用于截断展示与悬浮提示
	Missing  bool   // 用户改名/删除后为 true，卡片显示「文件已丢失」
}

// NewParts 建一个空的 part 列表信号。
//
// []Part 不可比较，所以用 NewSignalFunc：相等判定交给调用方，这里一律唤醒。
func NewParts() *ui.Signal[[]Part] {
	return ui.NewSignalFunc[[]Part](nil, nil)
}

// newTextPart 建一段正文。
func newTextPart(id string) Part {
	return Part{
		ID:   id,
		Kind: PartText,
		Text: ui.NewSignal(""),
	}
}

// newReasoningPart 建一段思考。
func newReasoningPart(id string) Part {
	p := newTextPart(id)
	p.Kind = PartReasoning
	return p
}

// newToolsPart 建一段工具。
func newToolsPart(cards []ToolCard) Part {
	return Part{
		ID:    "tools-" + firstCardID(cards),
		Kind:  PartTools,
		Tools: ui.NewSignalFunc[[]ToolCard](cards, nil),
	}
}

// newArtifactsPart 建一段生成物占位。
func newArtifactsPart(id string, entries []Artifact) Part {
	return Part{
		ID:        id,
		Kind:      PartArtifacts,
		Artifacts: ui.NewSignalFunc[[]Artifact](entries, nil),
	}
}

func newErrMsgPart(id, code, msg string) Part {
	return Part{
		ID:     id,
		Kind:   PartErrMsg,
		ErrMsg: ui.NewSignal(ErrMsg{ErrCode: code, ErrMsg: msg}),
	}
}

// firstCardID 取第一张卡的 ID，用来给工具段派生稳定 ID。
func firstCardID(cards []ToolCard) string {
	if len(cards) == 0 {
		return "empty"
	}
	return cards[0].ID
}

// partView 把纯状态的段包成可渲染的 Part（新建叶子信号）。
func partView(sp *turnPart) Part {
	p := Part{ID: sp.id, Kind: sp.kind}
	switch sp.kind {
	case PartText, PartReasoning:
		p.Text = ui.NewSignal(sp.text)
	case PartTools:
		p.Tools = ui.NewSignalFunc[[]ToolCard](append([]ToolCard(nil), sp.tools...), nil)
	case PartArtifacts:
		p.Artifacts = ui.NewSignalFunc[[]Artifact](append([]Artifact(nil), sp.artifacts...), nil)
	case PartErrMsg:
		p.ErrMsg = ui.NewSignal(sp.err)
	}
	return p
}

// applyTurnEvent 把一条事件归约进纯状态，并只把变化写进对应信号。
//
// st 是该轮持久的归约状态；parts 是它投影出的 MyGo 信号列表。
// 更新类事件只 Set 发生变化的叶子信号，只有段数变化时才替换 parts 切片
// （且总是传入新切片，不在原切片上原地改）。
func applyTurnEvent(st *turnState, parts *ui.Signal[[]Part], ev events.Event) {
	if st == nil || parts == nil || ev == nil {
		return
	}
	oldLen := len(st.parts)
	ch := st.apply(ev)
	syncParts(parts, st, oldLen, ch)
}

// projectParts 把纯状态完整投影成信号列表，用于历史恢复等整表初始化。
func projectParts(parts *ui.Signal[[]Part], st *turnState) {
	if parts == nil {
		return
	}
	if st == nil {
		parts.Set(nil)
		return
	}
	out := make([]Part, 0, len(st.parts))
	for i := range st.parts {
		out = append(out, partView(&st.parts[i]))
	}
	parts.Set(out)
}

// syncParts 把归约增量写进信号：新增段追加到列表，已有段只更新自己的叶子信号。
func syncParts(parts *ui.Signal[[]Part], st *turnState, oldLen int, ch turnChange) {
	cur := parts.Peek()
	if len(cur) != oldLen {
		// 视图和归约状态不同步（例如信号被外部直接替换），以归约状态为准重建。
		projectParts(parts, st)
		return
	}
	if len(st.parts) > oldLen {
		next := make([]Part, 0, len(st.parts))
		next = append(next, cur...)
		for i := oldLen; i < len(st.parts); i++ {
			next = append(next, partView(&st.parts[i]))
		}
		parts.Set(next)
		cur = next
	}
	for idx := range ch.touched {
		if idx < 0 || idx >= oldLen || idx >= len(st.parts) || idx >= len(cur) {
			continue
		}
		sp := &st.parts[idx]
		p := cur[idx]
		switch sp.kind {
		case PartText, PartReasoning:
			if p.Text != nil {
				p.Text.Set(sp.text)
			}
		case PartTools:
			if p.Tools != nil {
				p.Tools.Set(append([]ToolCard(nil), sp.tools...))
			}
		case PartArtifacts:
			if p.Artifacts != nil {
				p.Artifacts.Set(append([]Artifact(nil), sp.artifacts...))
			}
		case PartErrMsg:
			if p.ErrMsg != nil {
				p.ErrMsg.Set(sp.err)
			}
		}
	}
}

// appendPart 追加一段内容。连续的工具段并进上一段。
//
// 只给不走事件流的本地示例/降级路径直接建视图用；事件流请走 applyTurnEvent。
func appendPart(parts *ui.Signal[[]Part], p Part) {
	list := parts.Peek()
	if p.Kind == PartTools && len(list) > 0 && list[len(list)-1].Kind == PartTools {
		last := list[len(list)-1]
		merged := append([]ToolCard(nil), last.Tools.Peek()...)
		merged = append(merged, p.Tools.Peek()...)
		last.Tools.Set(merged)
		return
	}
	parts.Set(append(append([]Part(nil), list...), p))
}
