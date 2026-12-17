// Package chat 是对话模块：会话列表、消息与流式回复。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台投递入口，View 只读 Model。
// 它不持有其它模块的引用：缩略图缓存由组装方注入，路由跳转通过 Model 的回调交给 app。
package chat

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"ark/internal/idutil"
	"ark/internal/service"
	"ark/internal/thumbs"
	"ark/internal/uikit"
)

// ---------- 状态 ----------

// Message 是对话中的一条消息。
//
// 一轮 = 用户条 + 助手条，两条都用这个类型，靠 User 分两路渲染。
// 身份分三层，各归各位（§7.1）：
//
//	Message.ID    UI 行身份，创建后不变，只做 ui.For 的 key
//	Message.RunID 轮身份 = ADK invocationID（AG-UI runId），历史锚点
//	Part.ID       段身份 = AG-UI messageId / toolCallId 派生
//
// 助手条的内容全在 Parts 里：正文、思考、工具卡、生成物、提示都是 part。
// 用户条不进 Parts，用 Prompt——它是用户气泡自己的内容，不是助手正文的副本。
type Message struct {
	ID       string // 纯 UI 行身份：创建后不变
	ThreadID string // 所属会话 = AG-UI threadId = ADK sessionID = Thread.ID
	User     bool   // true = 用户气泡
	Prompt   string // 用户消息专有：本地输入/历史 user 文本；创建后不变

	Found    *ui.Signal[bool]                // 已有内容，可以显示正文
	Done     *ui.Signal[bool]                // 回复不再变化：完整生成，或被用户停止
	Complete *ui.Signal[bool]                // 完整生成（不是被停掉），可以显示用量
	Parts    *ui.Signal[[]Part]              // 有序 part 列表：助手条唯一的渲染视图
	turn     *turnState                      // 纯 Go 归约状态；Parts 由它投影而来
	RunID    *ui.Signal[string]              // 助手专有：invocationID，历史锚点
	Usage    *ui.Signal[[]events.TokenUsage] // 助手专有：终态写入

	Real       bool
	StartedAt  time.Time
	Elapsed    *ui.Signal[time.Duration]
	FinishedAt *ui.Signal[time.Time]
	CreatedAt  time.Time // 用户提问时间；助手条不用
}

// newUserMessage 建一条用户消息：Prompt 一次性写好，之后不变。
func newUserMessage(threadID, prompt string) Message {
	return Message{
		ID:        newMsgID(),
		ThreadID:  threadID,
		User:      true,
		Prompt:    prompt,
		Found:     ui.NewSignal(true),
		Done:      ui.NewSignal(true),
		Complete:  ui.NewSignal(true),
		CreatedAt: time.Now(),
	}
}

// newAssistantMessage 建一条助手消息：空的 part 列表，等事件流往里折叠。
func newAssistantMessage(threadID string, real bool) Message {
	return Message{
		ID:         newMsgID(),
		ThreadID:   threadID,
		Found:      ui.NewSignal(false),
		Done:       ui.NewSignal(false),
		Complete:   ui.NewSignal(false),
		Parts:      NewParts(),
		turn:       newTurnState(),
		RunID:      ui.NewSignal(""),
		Usage:      ui.NewSignalFunc([]events.TokenUsage(nil), nil),
		Real:       real,
		StartedAt:  time.Now(),
		Elapsed:    ui.NewSignal(time.Duration(0)),
		FinishedAt: ui.NewSignal(time.Time{}),
	}
}

// messageText 拼出用户可见的正文：只含 PartText，不含默认收起的思考过程。
func messageText(m Message) string { return messagePartsText(m, false) }

// messageAllText 拼出全部文本，包含思考过程；只在显式「导出全部」时用。
func messageAllText(m Message) string { return messagePartsText(m, true) }

// messagePartsText 按 part 顺序拼正文。
func messagePartsText(m Message, includeReasoning bool) string {
	if m.Parts == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range m.Parts.Get() {
		if p.Text == nil {
			continue
		}
		if p.Kind == PartText || (includeReasoning && p.Kind == PartReasoning) {
			b.WriteString(p.Text.Peek())
		}
	}
	return b.String()
}

// usageTotal 汇总一轮的 token 用量。
func usageTotal(usage []events.TokenUsage) int64 {
	var total int64
	for _, u := range usage {
		if u.TotalTokens != nil {
			total += *u.TotalTokens
			continue
		}
		if u.InputTokens != nil {
			total += *u.InputTokens
		}
		if u.OutputTokens != nil {
			total += *u.OutputTokens
		}
	}
	return total
}

// usageModel 取这一轮用的模型标签；多模型时取第一个非空的。
func usageModel(usage []events.TokenUsage) string {
	for _, u := range usage {
		if u.Model != "" {
			return u.Model
		}
	}
	return ""
}

// Thread 是一次会话。ID 是 ADK session.Service 生成的 UUID 字符串，草稿会话为空串。
type Thread struct {
	ID    string
	Title string
	Group string // "最近" 或 "旧一些"
	Msgs  *ui.Signal[[]Message]
}

// newMsgID 为新消息分配稳定的界面主键；落库后的历史消息使用事件 UUID。
func newMsgID() string {
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return "tmp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return id
}

// Model 是对话模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	svc    *app.Service
	runner Runner
	thumbs *thumbs.Cache

	// Navigate 在需要切页时由 app 注入（例如点开会话要回到对话页）。
	// 为 nil 时模块只改自己的状态，不做路由。
	Navigate func()

	// OnChatPage 由 app 注入：当前是否停在对话页；侧栏靠它决定会话行的高亮。
	// 为 nil 时按「在对话页」处理。
	OnChatPage func() bool

	// ModelLabel 由 app 注入设置页的模型名信号：回复信息栏没有用量模型名时显示它。
	// 为 nil 时显示「未知模型」。
	ModelLabel *ui.Signal[string]

	Thread           *ui.Signal[string] // 当前会话 ID；空串表示尚未落库的新对话
	Threads          *ui.Signal[[]Thread]
	ShowAllThreads   *ui.Signal[bool]
	VisibleThreads   *ui.Memo[[]Thread]
	RenamingThreadID *ui.Signal[string]
	RenameDraft      *ui.Signal[string]
	Draft            *ui.Signal[string]
	Streaming        *ui.Signal[bool]

	md              markdown.Options
	initialThreadID string
	searchCancel    context.CancelFunc
}

// NewModel 创建对话模块。svc 与 runner 都可以为 nil：为 nil 时保留示例数据与模拟回复。
func NewModel(svc *app.Service, runner Runner, cache *thumbs.Cache) *Model {
	state := sampleThreadState()
	if svc != nil {
		state = loadThreadState(svc)
	}
	m := &Model{
		svc:              svc,
		runner:           runner,
		thumbs:           cache,
		Thread:           ui.NewSignal(state.active),
		Threads:          ui.NewSignalFunc(state.threads, nil),
		ShowAllThreads:   ui.NewSignal(false),
		RenamingThreadID: ui.NewSignal(""),
		RenameDraft:      ui.NewSignal(""),
		Draft:            ui.NewSignal(""),
		Streaming:        ui.NewSignal(false),
		md:               markdown.Options{Theme: markdown.DefaultTheme(uikit.Theme(false))},
		initialThreadID:  state.active,
	}
	m.VisibleThreads = ui.NewMemoFunc(func() []Thread {
		threads := m.Threads.Get()
		if m.ShowAllThreads.Get() || len(threads) <= collapsedThreadLimit {
			return threads
		}
		return slices.Clone(threads[:collapsedThreadLimit])
	}, nil)
	return m
}

// SetRunner 注入对话 Runner；app 在组装时设置。
func (m *Model) SetRunner(r Runner) { m.runner = r }

// navigate 把路由交给 app；app 没有注入时什么都不做。
func (m *Model) navigate() {
	if m.Navigate != nil {
		m.Navigate()
	}
}

// onChatPage 报告当前是否停在对话页。
func (m *Model) onChatPage() bool {
	if m.OnChatPage == nil {
		return true
	}
	return m.OnChatPage()
}

// InitialThreadID 返回启动时应当恢复历史的会话 ID。
func (m *Model) InitialThreadID() string { return m.initialThreadID }

// Current 返回当前会话；没有就返回 nil。
func (m *Model) Current() *Thread {
	id := m.Thread.Get()
	for _, t := range m.Threads.Get() {
		if t.ID == id {
			tt := t
			return &tt
		}
	}
	return nil
}
