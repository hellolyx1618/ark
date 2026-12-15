package gui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// draftConvID 是尚未落库的新对话占位 ID；严格对齐 adk-web：点击“新对话”只重置 UI，
// 首问发送时才创建 ADK session 并换成真实 UUID。
const draftConvID = ""

// collapsedConversationLimit 是“最近”列表折叠时显示的会话数量。
const collapsedConversationLimit = 6

// conversationState 是 Shell 创建时需要的会话初值。
// 这些值用于创建信号，不在视图构建过程中写信号。
type conversationState struct {
	convs  []Conv
	active string
}

// loadConversationState 从本机数据库恢复会话列表与消息；没有历史时建一个空会话。
func loadConversationState(svc *app.Service) conversationState {
	ctx := context.Background()
	stored, err := svc.ListConversations(ctx)
	if err != nil || len(stored) == 0 {
		blank := newLocalConversation(draftConvID, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID}
	}

	convs := make([]Conv, 0, len(stored))
	for _, c := range stored {
		msgs, err := svc.RecentMessages(ctx, c.ID, 200)
		if err != nil {
			continue
		}
		convs = append(convs, Conv{
			ID:    c.ID,
			Title: c.Title,
			Group: "最近",
			Msgs:  ui.NewSignalFunc(messagesFromStore(msgs), nil),
		})
	}
	if len(convs) == 0 {
		blank := newLocalConversation(draftConvID, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID}
	}
	return conversationState{convs: convs, active: convs[0].ID}
}

func newLocalConversation(id, title string) Conv {
	return Conv{ID: id, Title: title, Group: "最近", Msgs: ui.NewSignalFunc([]Msg{}, nil)}
}

// newLocalConv 创建一个还没落库的空会话；首问发出时才创建 ADK session。
func (sh *Shell) newLocalConv(title string) Conv {
	return newLocalConversation(draftConvID, title)
}

// openConversation 切换当前会话，并按需加载这个会话的步骤、依据与生成物。
func (sh *Shell) openConversation(id string) {
	if sh.Conv.Peek() != id {
		sh.Conv.Set(id)
		sh.Page.Set("chat")
	}
	// 再次点击当前会话也要重新恢复：重启或从别的页面回来时，内存里的过程数据可能还是空的。
	sh.loadConversationSteps(id)
}

// loadConversationSteps 在进入某个会话时从 ADK 事件恢复一轮对话的过程数据。
// 启动时不会为所有会话拉事件；切走后的迟到结果也不会覆盖当前会话。
func (sh *Shell) loadConversationSteps(convID string) {
	if convID == draftConvID || sh.Svc == nil {
		return
	}
	var msgs *ui.Signal[[]Msg]
	for _, conv := range sh.Convs.Peek() {
		if conv.ID == convID {
			msgs = conv.Msgs
			break
		}
	}
	if msgs == nil {
		return
	}
	c := ui.Current()
	go func() {
		ctx := context.Background()
		events, err := sh.Svc.SessionEvents(ctx, convID)
		if err != nil {
			return
		}
		turns := app.Steps(events, sh.Svc.ArtifactMetaLookup(ctx, convID))
		invocationTurn := make(map[string]int, len(turns))
		eventTurn := make(map[string]int)
		for i, turn := range turns {
			invocationTurn[turn.InvocationID] = i
			for _, eventID := range turn.AnchorEventIDs {
				eventTurn[eventID] = i
			}
		}
		// 正文事件的 ID 才是历史消息的 Msg.ID；它不一定带工具 part，
		// 所以再按 invocation_id 把会话内所有事件都映射到对应 turn。
		for _, ev := range events {
			if ev == nil || ev.ID == "" {
				continue
			}
			if idx, ok := invocationTurn[ev.InvocationID]; ok {
				eventTurn[ev.ID] = idx
			}
		}
		c.Post(func() {
			if sh.Conv.Peek() != convID {
				return
			}
			items := slices.Clone(msgs.Peek())
			changed := false
			for i := range items {
				if items[i].User {
					continue
				}
				turnIdx, ok := eventTurn[items[i].ID]
				if !ok {
					continue
				}
				turn := turns[turnIdx]
				items[i].Steps.Set(turn.Steps)
				applyTurnSegments(items[i], turn)
				items[i].EvidenceItems.Set(turn.Evidence)
				items[i].EvidenceSig.Set(len(turn.Evidence))
				groups := make([]stepEvidenceGroup, 0, len(turn.Steps))
				for _, step := range turn.Steps {
					if evidence := turn.EvidenceByStep[step.ID]; len(evidence) > 0 {
						groups = append(groups, stepEvidenceGroup{StepID: step.ID, Items: evidence})
					}
				}
				items[i].StepEvidence.Set(groups)
				items[i].Artifacts.Set(turn.Artifacts)
				usage := turn.Usage
				if usage.Model == "" {
					usage.Model = sh.LLMModel.Peek()
				}
				items[i].Usage.Set(usage)
				for _, hit := range turn.Evidence {
					sh.loadThumb(hit.Path)
				}
				for _, artifact := range turn.Artifacts {
					if !artifact.Missing && strings.HasPrefix(artifact.MimeType, "image/") {
						sh.loadArtifact(convID, artifact.FileName, artifact.Version)
					}
				}
				changed = true
			}
			if changed {
				msgs.Set(items)
			}
		})
	}()
}

// applyTurnSegments 按事件顺序把这一轮重建成分段：正文段与工具卡片段交错。
// 事件顺序来自 app.TurnSteps 的锚点事件列表，正文与步骤都带事件 ID，靠它对齐，
// 于是预叙文本在工具卡片之前、最终回答在工具卡片之后，与实时流一致。
// 工具段之间没有正文隔开就并成同一段（appendStepSegment 的规则），
// 与实时流 appendSegmentStep 一致：同一轮的步骤不会被拆成多个「执行过程」面板。
func applyTurnSegments(m Msg, turn app.TurnSteps) {
	if m.Segments == nil || m.Body == nil {
		return
	}
	m.Body.reset()
	texts := map[string][]string{}
	for _, text := range turn.Texts {
		texts[text.EventID] = append(texts[text.EventID], text.Text)
	}
	steps := map[string][]string{}
	for _, step := range turn.Steps {
		if step.EventID == "" {
			continue
		}
		steps[step.EventID] = append(steps[step.EventID], step.ID)
	}
	segs := make([]MsgSegment, 0, len(texts)+len(steps))
	doneText := map[string]bool{}
	doneStep := map[string]bool{}
	for _, eventID := range turn.AnchorEventIDs {
		if items := texts[eventID]; len(items) > 0 {
			index := m.Body.addText(strings.Join(items, ""))
			segs = append(segs, MsgSegment{Index: index, Kind: SegmentText})
			doneText[eventID] = true
		}
		if ids := steps[eventID]; len(ids) > 0 {
			segs = appendStepSegment(m, segs, ids...)
			doneStep[eventID] = true
		}
	}
	// 兜底：没有锚点事件的正文与步骤按原顺序补在末尾，别把内容丢了。
	for _, text := range turn.Texts {
		if doneText[text.EventID] {
			continue
		}
		index := m.Body.addText(text.Text)
		segs = append(segs, MsgSegment{Index: index, Kind: SegmentText})
		doneText[text.EventID] = true
	}
	// 步骤按事件聚合后一次挂上：同一事件可能有多个步骤（并行调用），
	// 逐个处理会漏掉后面的。
	leftover := map[string][]string{}
	var order []string
	for _, step := range turn.Steps {
		if step.EventID == "" || doneStep[step.EventID] {
			continue
		}
		if _, ok := leftover[step.EventID]; !ok {
			order = append(order, step.EventID)
		}
		leftover[step.EventID] = append(leftover[step.EventID], step.ID)
	}
	for _, eventID := range order {
		segs = appendStepSegment(m, segs, leftover[eventID]...)
		doneStep[eventID] = true
	}
	m.Segments.Set(segs)
}

// appendStepSegment 把步骤挂到工具片段。上一段就是工具片段时并进去，
// 与实时流 appendSegmentStep 的规则一致：工具段之间没有正文隔开就并成一段。
func appendStepSegment(m Msg, segs []MsgSegment, stepIDs ...string) []MsgSegment {
	if n := len(segs); n > 0 && segs[n-1].Kind == SegmentSteps {
		for _, id := range stepIDs {
			m.Body.addStepID(segs[n-1].Index, id)
		}
		return segs
	}
	index := m.Body.addSteps(stepIDs...)
	return append(segs, MsgSegment{Index: index, Kind: SegmentSteps})
}

// displayNameFromQuery 生成不超过 20 字的兜底标题：超过 20 字取前 17 字加省略号。
// 首问超过 20 字时先让 LLM 总结；总结失败才用这个兜底值创建 session。
func displayNameFromQuery(query string) string {
	text := strings.TrimSpace(query)
	runes := []rune(text)
	if len(runes) <= 20 {
		return text
	}
	return string(runes[:17]) + "..."
}

// startNewChat 对齐 adk-web 的 onNewSessionClick：只重置 UI，不创建服务端 session。
func (sh *Shell) startNewChat() {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID == draftConvID {
			convs[i] = sh.newLocalConv("新对话")
			sh.Convs.Set(convs)
			sh.Conv.Set(draftConvID)
			return
		}
	}
	blank := sh.newLocalConv("新对话")
	sh.Convs.Set(append([]Conv{blank}, convs...))
	sh.Conv.Set(blank.ID)
}

// deleteConversation 从侧栏和本机库删除会话；只能在主线程的事件处理中调用。
func (sh *Shell) deleteConversation(id string) {
	c := ui.Current()
	go func() {
		var err error
		if id != draftConvID && sh.Svc != nil {
			err = sh.Svc.DeleteConversation(context.Background(), id)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("删除失败：" + err.Error())
				return
			}
			if sh.Conv.Peek() == id {
				sh.Stop()
			}
			sh.removeConversation(id)
			c.Toast("已删除会话")
		})
	}()
}

// beginConversationRename 进入某个会话的内联重命名状态；草稿会话的标题由首问自动定稿，不提供手动输入。
func (sh *Shell) beginConversationRename(id, title string) {
	if id == draftConvID {
		return
	}
	sh.RenamingConvID.Set(id)
	sh.RenameDraft.Set(title)
}

// cancelConversationRename 退出内联重命名，不改动标题。
func (sh *Shell) cancelConversationRename() {
	sh.RenamingConvID.Set("")
	sh.RenameDraft.Set("")
}

// commitConversationRename 把内联输入的标题写入服务和侧栏；只能在主线程的事件处理中调用。
func (sh *Shell) commitConversationRename(id string) {
	if id == draftConvID {
		return
	}
	title := strings.TrimSpace(sh.RenameDraft.Peek())
	if title == "" {
		sh.cancelConversationRename()
		return
	}
	c := ui.Current()
	go func() {
		var err error
		if id != draftConvID && sh.Svc != nil {
			err = sh.Svc.RenameConversation(context.Background(), id, title)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("重命名失败：" + err.Error())
				return
			}
			sh.renameConversation(id, title)
			sh.cancelConversationRename()
			c.Toast("已重命名")
		})
	}()
}

// removeConversation 只更新内存里的侧栏状态；删除失败时不会被调用。
func (sh *Shell) removeConversation(id string) {
	convs := slices.Clone(sh.Convs.Peek())
	kept := make([]Conv, 0, len(convs))
	for _, conv := range convs {
		if conv.ID != id {
			kept = append(kept, conv)
		}
	}
	if len(kept) == 0 {
		kept = append(kept, sh.newLocalConv("新对话"))
	}
	sh.Convs.Set(kept)
	if sh.Conv.Peek() == id {
		sh.openConversation(kept[0].ID)
	}
}

// adoptConversation 把占位会话替换成显式创建的会话 ID，并保留已经显示的消息。
// 只能在主线程调用（通过 c.Post）。
func (sh *Shell) adoptConversation(id, title string) {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID != draftConvID {
			continue
		}
		convs[i].ID = id
		if title != "" {
			convs[i].Title = title
		}
		sh.Convs.Set(convs)
		if sh.Conv.Peek() == draftConvID {
			sh.Conv.Set(id)
		}
		return
	}
	for i := range convs {
		if convs[i].ID == id {
			if title != "" {
				convs[i].Title = title
			}
			sh.Convs.Set(convs)
			return
		}
	}
}

func (sh *Shell) renameConversation(id, title string) {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID == id {
			convs[i].Title = title
			sh.Convs.Set(convs)
			return
		}
	}
}

func messagesFromStore(msgs []store.Message) []Msg {
	out := make([]Msg, 0, len(msgs))
	var lastUserAt time.Time
	for _, m := range msgs {
		if m.Role == "user" {
			lastUserAt = m.CreatedAt
			out = append(out, Msg{ID: m.ID, User: true, Text: ui.NewSignal(m.Content), CreatedAt: m.CreatedAt})
			continue
		}
		elapsed := time.Duration(0)
		if !lastUserAt.IsZero() && m.CreatedAt.After(lastUserAt) {
			elapsed = m.CreatedAt.Sub(lastUserAt)
		}
		out = append(out, Msg{
			ID:            m.ID,
			ConvID:        m.ConvID,
			Text:          ui.NewSignal(m.Content),
			Found:         ui.NewSignal(true),
			Done:          ui.NewSignal(true),
			Complete:      ui.NewSignal(true),
			Steps:         ui.NewSignalFunc([]app.AgentStep(nil), sameSteps),
			EvidenceSig:   ui.NewSignal(0),
			EvidenceItems: ui.NewSignalFunc([]app.AgentEvidence(nil), sameEvidence),
			StepEvidence:  ui.NewSignalFunc([]stepEvidenceGroup(nil), sameStepEvidence),
			Artifacts:     ui.NewSignalFunc([]app.AgentArtifact(nil), sameArtifacts),
			Segments:      ui.NewSignalFunc([]MsgSegment(nil), sameSegments),
			Body:          newMsgBody(),
			Real:          true,
			Elapsed:       ui.NewSignal(elapsed),
			Usage:         ui.NewSignal(app.TokenUsage{}),
			FinishedAt:    ui.NewSignal(m.CreatedAt),
		})
	}
	return out
}
