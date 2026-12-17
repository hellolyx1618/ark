package chat

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent/agui"
	"ark/internal/service"
	"ark/internal/store"
)

// draftThreadID 是尚未落库的新对话占位 ID；严格对齐 adk-web：点击“新对话”只重置 UI，
// 首问发送时才创建 ADK session 并换成真实 UUID。
const draftThreadID = ""

// collapsedThreadLimit 是“最近”列表折叠时显示的会话数量。
const collapsedThreadLimit = 6

// threadState 是 Shell 创建时需要的会话初值。
// 这些值用于创建信号，不在视图构建过程中写信号。
type threadState struct {
	threads []Thread
	active  string
}

// loadThreadState 从本机数据库恢复会话列表与消息；没有历史时建一个空会话。
func loadThreadState(svc *app.Service) threadState {
	ctx := context.Background()
	stored, err := svc.ListConversations(ctx)
	if err != nil || len(stored) == 0 {
		blank := newLocalThread(draftThreadID, "新对话")
		return threadState{threads: []Thread{blank}, active: blank.ID}
	}

	threads := make([]Thread, 0, len(stored))
	for _, c := range stored {
		msgs, err := svc.RecentMessages(ctx, c.ID, 200)
		if err != nil {
			continue
		}
		threads = append(threads, Thread{
			ID:    c.ID,
			Title: c.Title,
			Group: "最近",
			Msgs:  ui.NewSignalFunc(messagesFromStore(msgs), nil),
		})
	}
	if len(threads) == 0 {
		blank := newLocalThread(draftThreadID, "新对话")
		return threadState{threads: []Thread{blank}, active: blank.ID}
	}
	return threadState{threads: threads, active: threads[0].ID}
}

func newLocalThread(id, title string) Thread {
	return Thread{ID: id, Title: title, Group: "最近", Msgs: ui.NewSignalFunc([]Message{}, nil)}
}

// newDraftThread 创建一个还没落库的空会话；首问发出时才创建 ADK session。
func (m *Model) newDraftThread(title string) Thread {
	return newLocalThread(draftThreadID, title)
}

// OpenThread 切换到某个会话并恢复它的过程数据；侧栏与 app 的跨模块跳转都走这里。
func (m *Model) OpenThread(id string) { m.openThread(id) }

// RestoreInitialThread 恢复启动时的活动会话：只拉这一个会话的历史，不为全部会话拉事件。
func (m *Model) RestoreInitialThread() { m.loadThreadSteps(m.initialThreadID) }

// openThread 切换当前会话，并按需加载这个会话的步骤、依据与生成物。
func (m *Model) openThread(id string) {
	if m.Thread.Peek() != id {
		m.Thread.Set(id)
		m.navigate()
	}
	// 再次点击当前会话也要重新恢复：重启或从别的页面回来时，内存里的过程数据可能还是空的。
	m.loadThreadSteps(id)
}

// loadThreadSteps 在进入某个会话时从 ADK 事件恢复一轮对话的过程数据。
//
// 历史恢复走「转换 → 折叠」两步（§8.3）：按 invocationID 分组，组内逐条转成官方
// AG-UI 事件再折叠成 part 列表，最后写回对应的 Message。
//
// 启动时不会为所有会话拉事件；切走后的迟到结果也不会覆盖当前会话。
func (m *Model) loadThreadSteps(threadID string) {
	if threadID == draftThreadID || m.svc == nil {
		return
	}
	var msgs *ui.Signal[[]Message]
	for _, thread := range m.Threads.Peek() {
		if thread.ID == threadID {
			msgs = thread.Msgs
			break
		}
	}
	if msgs == nil {
		return
	}
	c := ui.Current()
	go func() {
		ctx := context.Background()
		events, err := m.svc.SessionEvents(ctx, threadID)
		if err != nil {
			return
		}
		turns := buildHistoryTurns(events)
		c.Post(func() {
			if m.Thread.Peek() != threadID {
				return
			}
			m.applyHistoryTurns(msgs, turns, threadID)
		})
	}()
}

// historyTurn 是一轮历史对话：按 invocationID 分出来的一组事件。
type historyTurn struct {
	InvocationID string
	UserText     string     // 组内首条 user 文本
	UserAt       time.Time  // 组内首条事件时间
	Assistant    bool       // 组内有没有助手侧事件
	AssistantID  string     // 助手最终回答那条事件的事件 ID：助手消息的行身份
	state        *turnState // 纯 Go 归约结果；UI 投影留到主线程写信号
	Usage        []events.TokenUsage
	At           time.Time // 组内最后一条事件时间
}

// buildHistoryTurns 把历史事件按 invocationID 分组，每组折叠成一段内容。
//
// 历史事件已经是完整事件，不补 RUN_STARTED / RUN_FINISHED 等流式生命周期；
// 每组直接构造折叠层需要的最小事件，再走同一个 applyTurnEvent。
func buildHistoryTurns(events []*session.Event) []historyTurn {
	groups := groupEventsByInvocation(events)
	turns := make([]historyTurn, 0, len(groups))
	for _, group := range groups {
		turns = append(turns, buildHistoryTurn(group))
	}
	return turns
}

// invocationGroup 是按 invocationID 分出来的一组事件。
type invocationGroup struct {
	InvocationID string
	Events       []*session.Event
}

// groupEventsByInvocation 按 invocationID 分组，保留首次出现的顺序。
//
// 空 invocationID 的事件单独成组：它们不属于任何一轮，不参与归并。
func groupEventsByInvocation(events []*session.Event) []invocationGroup {
	groups := make([]invocationGroup, 0)
	index := make(map[string]int)
	for _, ev := range events {
		if ev == nil {
			continue
		}
		id := ev.InvocationID
		pos, ok := index[id]
		if !ok {
			pos = len(groups)
			index[id] = pos
			groups = append(groups, invocationGroup{InvocationID: id})
		}
		groups[pos].Events = append(groups[pos].Events, ev)
	}
	return groups
}

// buildHistoryTurn 把一组历史事件直接归约成纯 Go 状态。
//
// 历史不带流式增量，也不走 Converter 的生命周期状态：正文/思考/生成物构造
// 内容事件，工具调用与结果直接调用归约层 helper。错误提示和未完成工具卡在这里收口。
// 这里不碰任何 ui.Signal，可在 goroutine 里运行。
func buildHistoryTurn(group invocationGroup) historyTurn {
	turn := historyTurn{InvocationID: group.InvocationID}
	if len(group.Events) == 0 {
		return turn
	}
	turn.UserAt = group.Events[0].Timestamp
	turn.At = group.Events[len(group.Events)-1].Timestamp

	st := newTurnState()
	for _, ev := range group.Events {
		if ev == nil {
			continue
		}
		if ev.Author == "user" {
			if turn.UserText == "" {
				turn.UserText = eventText(ev)
			}
		} else {
			turn.Assistant = true
			// 助手可见正文的那条事件就是最终回答：它的 ID 做助手消息的行身份，
			// 实时流与历史重放得到同一条消息。
			if text := eventText(ev); text != "" {
				turn.AssistantID = ev.ID
			}
		}
		turn.Usage = agui.AddUsage(turn.Usage, ev)
		if ev.ErrorMessage != "" || ev.ErrorCode != "" {
			message := ev.ErrorMessage
			if message == "" {
				message = ev.ErrorCode
			}
			st.closeToolCards("error", nil)
			st.appendErrMsg("errmsg-error-"+group.InvocationID, ev.ErrorCode, message)
			break
		}
		if ev.Author == "user" {
			continue
		}
		applyHistoryContent(st, ev)
	}
	// 历史终态按正常结束收口：没有结果的工具卡标成 interrupted，与实时 RUN_FINISHED 一致。
	if len(st.parts) > 0 {
		st.closeToolCards("interrupted", nil)
	}
	turn.state = st
	// 与实时收口同口径：没有模型名的用量不展示，收口时置空（§7.6）。
	if usageModel(turn.Usage) == "" {
		turn.Usage = nil
	}
	return turn
}

// applyHistoryContent 把一条完整的历史 ADK 事件归约进纯状态。
//
// 不伪造 AG-UI 事件流：正文/思考只发内容事件；生成物发 artifact_delta 自定义事件；
// 工具调用与结果直接调用归约层 helper，不经过 START/ARGS/END 生命周期事件。
func applyHistoryContent(st *turnState, ev *session.Event) {
	if st == nil || ev == nil || ev.Partial {
		return
	}
	if ev.Content != nil {
		for _, part := range ev.Content.Parts {
			if part == nil {
				continue
			}
			if part.Thought && part.Text != "" {
				st.apply(events.NewReasoningMessageContentEvent("reason-msg-"+ev.ID, part.Text))
				continue
			}
			if part.Text != "" {
				st.apply(events.NewTextMessageContentEvent("msg-"+ev.ID, part.Text))
			}
			if part.FunctionCall != nil && len(part.FunctionCall.PartialArgs) == 0 {
				st.applyToolCall("tool-"+part.FunctionCall.ID, part.FunctionCall.Name,
					part.FunctionCall.Args, ev.Timestamp)
			}
			if content, ok := historyToolResultContent(part.FunctionResponse); ok {
				st.applyToolResult("tool-"+part.FunctionResponse.ID, content, ev.Timestamp)
			}
		}
	}
	if len(ev.Actions.ArtifactDelta) > 0 {
		names := make([]string, 0, len(ev.Actions.ArtifactDelta))
		for name := range ev.Actions.ArtifactDelta {
			names = append(names, name)
		}
		sort.Strings(names)
		entries := make([]agui.ArtifactDeltaEntry, 0, len(names))
		for _, name := range names {
			entries = append(entries, agui.ArtifactDeltaEntry{Name: name, Version: ev.Actions.ArtifactDelta[name]})
		}
		st.apply(events.NewCustomEvent("artifact_delta", events.WithValue(entries)))
	}
}

// historyToolResultContent 把 FunctionResponse 序列化成工具结果文案。
// 无 ID 或序列化失败时返回 false，不建结果。
func historyToolResultContent(resp *genai.FunctionResponse) (string, bool) {
	if resp == nil || resp.ID == "" {
		return "", false
	}
	raw, err := json.Marshal(resp.Response)
	if err != nil {
		return "", false
	}
	content := string(raw)
	if content == "" {
		content = "(empty)"
	}
	return content, true
}

// eventText 取一条事件里的正文文本，跳过思考内容。
func eventText(ev *session.Event) string {
	if ev == nil || ev.Content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range ev.Content.Parts {
		if part == nil || part.Thought {
			continue
		}
		b.WriteString(part.Text)
	}
	return b.String()
}

// applyHistoryTurns 把历史重建出的每一轮写回会话消息列表。
//
// 组内没有助手侧事件时不建助手消息：零事件轮在库里是「user 组 + fallback 组」，
// user 组只有提问，不该出现一条空的助手气泡（§8.3）。
func (m *Model) applyHistoryTurns(msgs *ui.Signal[[]Message], turns []historyTurn, threadID string) {
	if msgs == nil || len(turns) == 0 {
		return
	}
	out := make([]Message, 0, len(turns)*2)
	for _, turn := range turns {
		if turn.UserText != "" {
			ask := newUserMessage(threadID, turn.UserText)
			ask.CreatedAt = turn.UserAt
			out = append(out, ask)
		}
		if !turn.Assistant {
			continue
		}
		reply := newAssistantMessage(threadID, true)
		if turn.AssistantID != "" {
			reply.ID = turn.AssistantID
		}
		reply.turn = turn.state
		projectParts(reply.Parts, turn.state)
		if turn.InvocationID != "" {
			reply.RunID.Set(turn.InvocationID)
		}
		reply.Usage.Set(turn.Usage)
		reply.Found.Set(true)
		reply.Done.Set(true)
		reply.Complete.Set(true)
		reply.FinishedAt.Set(turn.At)
		out = append(out, reply)
		m.loadHistoryEvidence(turn, threadID)
	}
	msgs.Set(out)
}

// loadHistoryEvidence 把历史里的照片命中与生成物缩略图预加载出来。
func (m *Model) loadHistoryEvidence(turn historyTurn, threadID string) {
	if turn.state == nil {
		return
	}
	for i := range turn.state.parts {
		p := &turn.state.parts[i]
		if p.kind == PartTools {
			for _, card := range p.tools {
				for _, hit := range card.Evidence {
					m.thumbs.Load(hit.OriginPath)
				}
			}
		}
		if p.kind == PartArtifacts {
			for _, artifact := range p.artifacts {
				if !artifact.Missing && strings.HasPrefix(artifact.MimeType, "image/") {
					m.thumbs.LoadArtifact(threadID, artifact.FileName, artifact.Version)
				}
			}
		}
	}
}

// startNewChat 对齐 adk-web 的 onNewSessionClick：只重置 UI，不创建服务端 session。
func (m *Model) startNewChat() {
	threads := slices.Clone(m.Threads.Peek())
	for i := range threads {
		if threads[i].ID == draftThreadID {
			threads[i] = m.newDraftThread("新对话")
			m.Threads.Set(threads)
			m.Thread.Set(draftThreadID)
			return
		}
	}
	blank := m.newDraftThread("新对话")
	m.Threads.Set(append([]Thread{blank}, threads...))
	m.Thread.Set(blank.ID)
}

// deleteThread 从侧栏和本机库删除会话；只能在主线程的事件处理中调用。
func (m *Model) deleteThread(id string) {
	c := ui.Current()
	go func() {
		var err error
		if id != draftThreadID && m.svc != nil {
			err = m.svc.DeleteConversation(context.Background(), id)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("删除失败：" + err.Error())
				return
			}
			if m.Thread.Peek() == id {
				m.Stop()
			}
			m.removeThread(id)
			c.Toast("已删除会话")
		})
	}()
}

// beginThreadRename 进入某个会话的内联重命名状态；草稿会话的标题由首问自动定稿，不提供手动输入。
func (m *Model) beginThreadRename(id, title string) {
	if id == draftThreadID {
		return
	}
	m.RenamingThreadID.Set(id)
	m.RenameDraft.Set(title)
}

// cancelThreadRename 退出内联重命名，不改动标题。
func (m *Model) cancelThreadRename() {
	m.RenamingThreadID.Set("")
	m.RenameDraft.Set("")
}

// commitThreadRename 把内联输入的标题写入服务和侧栏；只能在主线程的事件处理中调用。
func (m *Model) commitThreadRename(id string) {
	if id == draftThreadID {
		return
	}
	title := strings.TrimSpace(m.RenameDraft.Peek())
	if title == "" {
		m.cancelThreadRename()
		return
	}
	c := ui.Current()
	go func() {
		var err error
		if id != draftThreadID && m.svc != nil {
			err = m.svc.RenameConversation(context.Background(), id, title)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("重命名失败：" + err.Error())
				return
			}
			m.renameThread(id, title)
			m.cancelThreadRename()
			c.Toast("已重命名")
		})
	}()
}

// removeThread 只更新内存里的侧栏状态；删除失败时不会被调用。
func (m *Model) removeThread(id string) {
	threads := slices.Clone(m.Threads.Peek())
	kept := make([]Thread, 0, len(threads))
	for _, thread := range threads {
		if thread.ID != id {
			kept = append(kept, thread)
		}
	}
	if len(kept) == 0 {
		kept = append(kept, m.newDraftThread("新对话"))
	}
	m.Threads.Set(kept)
	if m.Thread.Peek() == id {
		m.openThread(kept[0].ID)
	}
}

// adoptThread 把占位会话替换成显式创建的会话 ID，并保留已经显示的消息。
// 只能在主线程调用（通过 c.Post）。
func (m *Model) adoptThread(id, title string) {
	threads := slices.Clone(m.Threads.Peek())
	for i := range threads {
		if threads[i].ID != draftThreadID {
			continue
		}
		threads[i].ID = id
		if title != "" {
			threads[i].Title = title
		}
		m.Threads.Set(threads)
		if m.Thread.Peek() == draftThreadID {
			m.Thread.Set(id)
		}
		return
	}
	for i := range threads {
		if threads[i].ID == id {
			if title != "" {
				threads[i].Title = title
			}
			m.Threads.Set(threads)
			return
		}
	}
}

func (m *Model) renameThread(id, title string) {
	threads := slices.Clone(m.Threads.Peek())
	for i := range threads {
		if threads[i].ID == id {
			threads[i].Title = title
			m.Threads.Set(threads)
			return
		}
	}
}

func messagesFromStore(msgs []store.Message) []Message {
	out := make([]Message, 0, len(msgs))
	var lastUserAt time.Time
	for _, m := range msgs {
		if m.Role == "user" {
			lastUserAt = m.CreatedAt
			ask := newUserMessage(m.ConvID, m.Content)
			ask.ID = m.ID
			ask.CreatedAt = m.CreatedAt
			out = append(out, ask)
			continue
		}
		elapsed := time.Duration(0)
		if !lastUserAt.IsZero() && m.CreatedAt.After(lastUserAt) {
			elapsed = m.CreatedAt.Sub(lastUserAt)
		}
		reply := newAssistantMessage(m.ConvID, true)
		reply.ID = m.ID
		reply.StartedAt = m.CreatedAt
		reply.Found.Set(true)
		reply.Done.Set(true)
		reply.Complete.Set(true)
		reply.Elapsed.Set(elapsed)
		reply.FinishedAt.Set(m.CreatedAt)
		// 历史事件加载完之前，先摆一段正文：内容与折叠出来的结果一致，
		// 切换会话时不会出现「回答消失」。
		appendPart(reply.Parts, newTextPart("msg-"+m.ID))
		for _, p := range reply.Parts.Peek() {
			if p.Kind == PartText && p.Text != nil {
				p.Text.Set(m.Content)
			}
		}
		out = append(out, reply)
	}
	return out
}
