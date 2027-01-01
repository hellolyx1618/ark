package chat

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/thumbs"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/usage"
	"github.com/hellolyx1618/ark/internal/utils"
)

// draftSessionID 是尚未落库的新对话占位 ID。
const draftSessionID = ""

// collapsedSessionLimit 是“最近”列表折叠时显示的会话数量。
const collapsedSessionLimit = 6

// 最终回答的流式显示节奏。比 MyGo 默认的 250ms / 300ms 更慢一点，
// 让网络分块到达时文字仍以连续、柔和的节奏出现。
const (
	chatStreamRevealCatchUp = 600 * time.Millisecond
	chatStreamRevealFade    = 450 * time.Millisecond
)

// sidebarTab 是右侧内容侧栏当前激活的页签。文件和照片共用这一层。
type sidebarTab int

const (
	sidebarTabFiles sidebarTab = iota
	sidebarTabPhotos
)

// ModelSwitcher 是对话输入框获取模型/连接状态与切换连接的唯一入口。
// 由设置模块实现，app 装配时注入一次；chat 因此不依赖设置模块的内部信号布局。
// 编译期一致性断言放在 app 包（装配层），避免模块间互相引用。
type ModelSwitcher interface {
	ActiveModelLabel() *ui.Signal[string]
	ActiveProviderLabel() *ui.Signal[string]
	ConnectionList() *ui.Signal[[]llm.Connection]
	CurrentConnection() *ui.Signal[string]
	ConnectionSaving() *ui.Signal[bool]
	SetActiveConnection(connectionID string)
}

// Model 是 chat 模块对外的模型：它嵌入纯状态 State 保存会话/轮次/步骤，
// 外部依赖（服务、Runner、缩略图）和纯界面状态放在这里，不污染 State。
type Model struct {
	*State
	photos        *service.PhotoService
	conversations *service.ConversationService
	sessions      Sessions
	runner        Runner
	thumbs        *thumbs.Cache
	paths         config.Paths

	// 由 app 构造时注入的跨模块协作。
	navigateFn   func()
	onChatPageFn func() bool
	// modelSwitcher 提供当前模型/提供方标签、连接列表与切换动作；
	// 标签仅供用量明细卡片在历史轮次缺少逐轮值时兜底展示。
	modelSwitcher ModelSwitcher
	// modelPick 是模型选择器的选中值。它跟随真正生效的连接，选择新连接
	// 时等待设置保存成功后才更新。
	modelPick *ui.Signal[string]
	// contextWindow 是当前生效连接配置的上下文窗口（token）；0 表示未知。
	contextWindow *ui.Memo[int]
	// ContextUsed 是当前上下文占用（最近一次实测输入 + 未测尾部估算），
	// 用于计算上下文窗口占比。
	ContextUsed *ui.Signal[int64]
	// ContextEstimated 表示 ContextUsed 含尚未被模型请求实测的估算尾部。
	ContextEstimated *ui.Signal[bool]
	// ContextBreakdown 是最近一次模型请求的三部分上下文估算；nil 表示无分项。
	ContextBreakdown *ui.Signal[*usage.ContextUsageBreakdown]

	Draft       *ui.Signal[string]
	Attachments *ui.Signal[[]ImageAttachment]
	// Thinking 是输入框的思考模式开关，默认开启，与模型默认行为一致；
	// 关闭后本轮请求会带上供应商的关闭思考参数。
	Thinking *ui.Signal[bool]
	// ComposerHeight 是用户拖拽输入框上边缘设置的高度；0 表示按内容自动伸缩。
	ComposerHeight *ui.Signal[float32]

	// pendingFocusBody 是发送后要把焦点移过去的回答正文对应的轮次；
	// 该轮正文第一次挂载时消费。
	pendingFocusBody *Turn
	// focusedTurn 是最近获得键盘焦点的回答正文轮次；turnBodies 记录当前挂载
	// 的各轮正文，pendingRestoreFocus 在点击文件链接展开侧栏后把焦点带回正文。
	focusedTurn         *Turn
	pendingRestoreFocus *Turn
	turnBodies          map[*Turn]ui.Element

	showAll     *ui.Signal[bool]
	visible     *ui.Memo[[]*Session]
	renamingID  *ui.Signal[string]
	renameDraft *ui.Signal[string]

	md     markdown.Options
	loaded map[string]bool

	// feed 指向当前对话列表，点击文件链接展开侧栏时用它保持滚动位置。
	feed *chatFeed

	// 内容侧栏：生成物和照片结果共用同一套页签与内容区。
	sidebarOpen    *ui.Signal[bool]
	sidebarTab     *ui.Signal[sidebarTab]
	sidebarWidth   *ui.Signal[float32]
	fileSelectedID *ui.Signal[string]
	activeFile     *ui.Memo[*GeneratedFile]
	closedFileTabs *ui.Signal[[]string]

	// 照片结果：当前照片页签展示哪一轮检索，以及选中的是哪张照片。
	photoTurnID     *ui.Signal[string]
	photoSelectedID *ui.Signal[int64]
	closedPhotoTurn *ui.Signal[string]

	// fileLoadSeq 保证同一会话较早的异步查询不会覆盖较新的索引结果。
	fileLoadSeq map[string]int
	// fileTabsScroll 保存侧栏文件页签的横向滚动位置。页签超出宽度时
	// 用左右箭头滚动，滚动条本身隐藏。
	fileTabsScroll *ui.ScrollState
	// fileContentAttempted 防止同一文件版本重复读取文本预览。
	fileContentAttempted map[string]bool
}

// Sessions 是会话删除入口，通常由 service.SessionManager 实现。
type Sessions interface {
	Delete(ctx context.Context, sessionID string) error
}

// Deps 是 chat 模块的依赖。Photos、Conversations、Runner、Sessions 都可以为 nil：
// 为 nil 时走示例回答或本地检索降级路径。
type Deps struct {
	Photos        *service.PhotoService
	Conversations *service.ConversationService
	Sessions      Sessions
	Runner        Runner
	Thumbs        *thumbs.Cache
	Paths         config.Paths
	// 跨模块协作由装配层在构造时注入。
	Navigate      func()
	OnChatPage    func() bool
	ModelSwitcher ModelSwitcher
}

// NewModel 创建 chat 模块。
func NewModel(deps Deps) *Model {
	m := &Model{
		State:            NewState(),
		photos:           deps.Photos,
		conversations:    deps.Conversations,
		sessions:         deps.Sessions,
		runner:           deps.Runner,
		thumbs:           deps.Thumbs,
		paths:            deps.Paths,
		navigateFn:       deps.Navigate,
		onChatPageFn:     deps.OnChatPage,
		modelSwitcher:    deps.ModelSwitcher,
		Draft:            ui.NewSignal(""),
		Attachments:      ui.NewSignalFunc([]ImageAttachment{}, attachmentsEqual),
		Thinking:         ui.NewSignal(true),
		ComposerHeight:   ui.NewSignal(float32(0)),
		modelPick:        ui.NewSignal(""),
		ContextUsed:      ui.NewSignal(int64(0)),
		ContextEstimated: ui.NewSignal(false),
		ContextBreakdown: ui.NewSignal[*usage.ContextUsageBreakdown](nil),
		turnBodies:       make(map[*Turn]ui.Element),
		showAll:          ui.NewSignal(false),
		renamingID:       ui.NewSignal(""),
		renameDraft:      ui.NewSignal(""),
		md: markdown.Options{
			Theme: markdown.DefaultTheme(uikit.Theme(false)),
			Reveal: &markdown.Reveal{
				Unit:    markdown.ByWord,
				CatchUp: chatStreamRevealCatchUp,
				Fade:    chatStreamRevealFade,
			},
		},
		loaded:               make(map[string]bool),
		sidebarOpen:          ui.NewSignal(false),
		sidebarTab:           ui.NewSignal(sidebarTabFiles),
		sidebarWidth:         ui.NewSignal(defaultSidebarWidth),
		fileSelectedID:       ui.NewSignal(""),
		closedFileTabs:       ui.NewSignalFunc([]string{}, nil),
		photoTurnID:          ui.NewSignal(""),
		photoSelectedID:      ui.NewSignal(int64(0)),
		closedPhotoTurn:      ui.NewSignal(""),
		fileLoadSeq:          make(map[string]int),
		fileTabsScroll:       ui.NewScrollState(),
		fileContentAttempted: make(map[string]bool),
	}
	m.md.OnLink = m.followLink
	m.md.Preview = m.linkPreview
	m.visible = ui.NewMemoFunc(func() []*Session {
		sessions := m.Sessions.Get()
		if m.showAll.Get() || len(sessions) <= collapsedSessionLimit {
			return sessions
		}
		return sessions[:collapsedSessionLimit]
	}, nil)
	m.activeFile = ui.NewMemoFunc(func() *GeneratedFile {
		files := m.visibleSidebarFiles()
		if len(files) == 0 {
			return nil
		}
		id := m.fileSelectedID.Get()
		for _, f := range files {
			if f.ID == id {
				return f
			}
		}
		return files[0]
	}, nil)
	m.contextWindow = ui.NewMemoFunc(func() int {
		conn, ok := m.activeModelConnection()
		if !ok {
			return 0
		}
		return conn.ContextWindow
	}, nil)
	m.loadSessions()
	return m
}

// loadSessions 从本机数据库恢复会话列表；没有历史时建一个草稿会话。
func (m *Model) loadSessions() {
	var sessions []*Session
	if m.conversations != nil {
		conversations, err := m.conversations.ListConversations(context.Background())
		if err == nil {
			for _, c := range conversations {
				session := NewSession(c.ID, c.Title)
				session.UpdatedAt.Set(c.UpdatedAt)
				sessions = append(sessions, session)
			}
		}
	}
	if len(sessions) == 0 {
		sessions = []*Session{NewSession(draftSessionID, "新对话")}
	}
	for _, s := range sessions {
		m.sessionsByID[s.ID] = s
		m.sessionRt[s.ID] = newSessionRuntime(s)
	}
	m.Sessions.Set(sessions)
	m.ActiveID.Set(sessions[0].ID)
}

// Current 返回当前会话；没有时返回 nil。
func (m *Model) Current() *Session {
	if m == nil || m.State == nil {
		return nil
	}
	return m.sessionsByID[m.ActiveID.Get()]
}

func (m *Model) current() *Session {
	if m == nil || m.State == nil {
		return nil
	}
	return m.sessionsByID[m.ActiveID.Peek()]
}

// syncContextUsage 同步当前会话的上下文占用：取最近一轮终态事件携带的
// 当前上下文占用（含未测尾部估算），并带上最近一次请求的分项估算。
func (m *Model) syncContextUsage(s *Session) {
	if s == nil || s != m.current() {
		return
	}
	var used int64
	var estimated bool
	for _, turn := range s.Turns.Peek() {
		if turn != nil && turn.ContextUsed > 0 {
			used, estimated = turn.ContextUsed, turn.ContextEstimated
		}
	}
	m.ContextUsed.Set(used)
	m.ContextEstimated.Set(estimated)
	m.ContextBreakdown.Set(s.ContextBreakdown)
}

func (m *Model) navigate() {
	if m.navigateFn != nil {
		m.navigateFn()
	}
}

func (m *Model) onChatPage() bool {
	if m.onChatPageFn == nil {
		return true
	}
	return m.onChatPageFn()
}

// ModelSwitcher 返回装配时注入的模型/连接状态入口；未注入时为 nil。
func (m *Model) ModelSwitcher() ModelSwitcher { return m.modelSwitcher }

// runtimeFor 返回会话的运行时索引，不存在时按当前 Turns/Files 建立。
func (m *Model) runtimeFor(s *Session) *sessionRuntime {
	if rt := m.sessionRt[s.ID]; rt != nil {
		return rt
	}
	rt := newSessionRuntime(s)
	m.sessionRt[s.ID] = rt
	return rt
}

func newTurnID() string {
	id, err := utils.NewUUIDv7()
	if err != nil {
		return "turn-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return id
}

// OpenThread 切换到某个会话并恢复它的过程数据；侧栏与 app 的跨模块跳转都走这里。
func (m *Model) OpenThread(id string) { m.openSession(id) }

// RestoreInitialThread 恢复启动时活动会话的历史；启动时 ActiveID 就是初始会话。
func (m *Model) RestoreInitialThread() {
	if s := m.current(); s != nil {
		m.loadSessionTurns(s)
		m.loadSessionFiles(s)
	}
}

func (m *Model) openSession(id string) {
	if m.ActiveID.Peek() != id {
		m.ActiveID.Set(id)
		m.resetPhotoSidebarForSessionChange()
		m.navigate()
	}
	m.loadSessionTurns(m.sessionsByID[id])
	if s := m.sessionsByID[id]; s != nil {
		m.syncContextUsage(s)
		m.loadSessionFiles(s)
	}
}

// touchSession 标记会话刚有活动，并把它移到侧栏“最近”列表顶部。
// 数据库的 update_time 已按事件推进，这里同步内存中的顺序，避免重启前后排序不一致。
func (m *Model) touchSession(s *Session) {
	if s == nil {
		return
	}
	s.UpdatedAt.Set(time.Now())
	sessions := m.Sessions.Peek()
	if len(sessions) < 2 || sessions[0] == s {
		return
	}
	idx := slices.Index(sessions, s)
	if idx <= 0 {
		return
	}
	reordered := make([]*Session, 0, len(sessions))
	reordered = append(reordered, s)
	reordered = append(reordered, sessions[:idx]...)
	reordered = append(reordered, sessions[idx+1:]...)
	m.Sessions.Set(reordered)
}

// startNewChat 创建一个还没有落库的草稿会话；首问发送时才由 agent 创建真实 session。
func (m *Model) startNewChat() {
	// 新会话回到默认两栏布局；侧栏仍可随时从右上角重新打开。
	m.sidebarOpen.Set(false)
	if s := m.sessionsByID[draftSessionID]; s != nil {
		m.resetSession(s)
		m.ActiveID.Set(draftSessionID)
		m.syncContextUsage(s)
		return
	}
	s := NewSession(draftSessionID, "新对话")
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set(append([]*Session{s}, m.Sessions.Peek()...))
	m.ActiveID.Set(draftSessionID)
	m.syncContextUsage(s)
}

func (m *Model) resetSession(s *Session) {
	m.stopSession(s)
	s.Turns.Set(nil)
	s.Files.Set(nil)
	s.ContextBreakdown = nil
	s.Title.Set("新对话")
	s.Running.Set(false)
	s.UpdatedAt.Set(time.Time{})
	m.closedFileTabs.Set(nil)
	m.closedPhotoTurn.Set("")
	m.resetPhotoSidebarForSessionChange()
	m.sessionRt[s.ID] = newSessionRuntime(s)
	delete(m.loaded, s.ID)
	m.syncContextUsage(s)
}

// adoptSession 处理 agent 回传的 session_meta。只有发出这轮运行的会话本身
// 还是草稿时，才把草稿替换成 agent 创建的真实会话；已落库的会话只更新自己
// 的标题。侧栏里没发送过的「新对话」草稿和当前会话同时存在时，不能把它
// 改名成当前会话 ID——那会覆盖 sessionsByID 里的当前会话，界面继续绑定旧
// 对象，而后续消息都写进被改名的草稿，看起来就像发送后没有出现。
func (m *Model) adoptSession(s *Session, id, title string) {
	if s == nil || id == "" {
		return
	}
	if s.ID != draftSessionID {
		if s.ID == id && title != "" {
			s.Title.Set(title)
		}
		return
	}
	// 只有真正挂在草稿 ID 下的那个会话对象才能被提升。
	if m.sessionsByID[draftSessionID] != s {
		return
	}
	delete(m.sessionsByID, draftSessionID)
	rt := m.sessionRt[draftSessionID]
	delete(m.sessionRt, draftSessionID)
	s.ID = id
	if title != "" {
		s.Title.Set(title)
	}
	m.sessionsByID[id] = s
	if rt != nil {
		m.sessionRt[id] = rt
	} else {
		m.sessionRt[id] = newSessionRuntime(s)
	}
	m.Sessions.Set(slices.Clone(m.Sessions.Peek()))
	if m.ActiveID.Peek() == draftSessionID {
		m.ActiveID.Set(id)
	}
	m.loaded[id] = true
}

// deleteSession 从侧栏和本机库删除会话；只能在主线程的事件处理中调用。
func (m *Model) deleteSession(id string) {
	c := ui.Current()
	go func() {
		var err error
		if id != draftSessionID && m.sessions != nil {
			err = m.sessions.Delete(context.Background(), id)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("删除失败：" + err.Error())
				return
			}
			m.removeSession(id)
			c.Toast("已删除会话")
		})
	}()
}

func (m *Model) removeSession(id string) {
	s := m.sessionsByID[id]
	if s != nil {
		m.stopSession(s)
	}
	delete(m.sessionsByID, id)
	delete(m.sessionRt, id)
	delete(m.loaded, id)

	sessions := m.Sessions.Peek()
	remaining := make([]*Session, 0, len(sessions))
	for _, sess := range sessions {
		if sess.ID != id {
			remaining = append(remaining, sess)
		}
	}
	if len(remaining) == 0 {
		draft := NewSession(draftSessionID, "新对话")
		remaining = append(remaining, draft)
		m.sessionsByID[draft.ID] = draft
		m.sessionRt[draft.ID] = newSessionRuntime(draft)
	}
	m.Sessions.Set(remaining)
	if m.ActiveID.Peek() == id {
		m.ActiveID.Set(remaining[0].ID)
		m.resetPhotoSidebarForSessionChange()
		m.syncContextUsage(m.sessionsByID[remaining[0].ID])
	}
}

func (m *Model) beginSessionRename(id, title string) {
	if id == draftSessionID {
		return
	}
	m.renamingID.Set(id)
	m.renameDraft.Set(title)
}

func (m *Model) cancelSessionRename() {
	m.renamingID.Set("")
	m.renameDraft.Set("")
}

func (m *Model) commitSessionRename(id string) {
	if id == draftSessionID {
		return
	}
	title := strings.TrimSpace(m.renameDraft.Peek())
	if title == "" {
		m.cancelSessionRename()
		return
	}
	c := ui.Current()
	go func() {
		var err error
		if m.conversations != nil {
			err = m.conversations.RenameConversation(context.Background(), id, title)
		}
		c.Post(func() {
			if err != nil {
				c.Toast("重命名失败：" + err.Error())
				return
			}
			if s := m.sessionsByID[id]; s != nil {
				s.Title.Set(title)
			}
			m.cancelSessionRename()
			c.Toast("已重命名")
		})
	}()
}

// useInvocationID 把实时轮次的临时 ID 替换成 ADK invocation_id，与历史恢复
// 时使用的 InvocationID 对齐。AG-UI 的 runId 每次 run 都不同，不参与轮次标识。
func (m *Model) useInvocationID(s *Session, turn *Turn, invocationID string) {
	if s == nil || turn == nil || invocationID == "" || turn.ID == invocationID {
		return
	}
	rt := m.runtimeFor(s)
	oldID := turn.ID
	trt := rt.turnRt[oldID]
	delete(rt.turns, oldID)
	delete(rt.turnRt, oldID)
	turn.ID = invocationID
	rt.turns[invocationID] = turn
	if trt != nil {
		rt.turnRt[invocationID] = trt
	}
	// Turn.ID 是列表 key，改变后唤醒一次轮次列表。
	s.Turns.Set(slices.Clone(s.Turns.Peek()))
}

// Send 发送输入框里的文字与图片。接入 Runner 时走真实 Agent；否则走本地检索或示例回答。
func (m *Model) Send(feed *chatFeed) {
	q := strings.TrimSpace(m.Draft.Peek())
	attachments := m.Attachments.Peek()
	if q == "" && len(attachments) == 0 {
		return
	}
	s := m.current()
	if s == nil {
		m.startNewChat()
		s = m.current()
	}
	if s == nil || s.Running.Peek() {
		return
	}
	if hasWaitingTurn(s) {
		ui.Current().Toast("请先处理等待中的人工审批")
		return
	}
	m.Draft.Set("")
	m.Attachments.Set([]ImageAttachment{})
	m.startTurn(s, q, attachments, feed)
}

// continueTurn 在当前会话末尾新开一轮，让模型接着说停下的任务。
// 预算按轮计算，新轮会重新获得额度，同时沿用已落库的会话上下文。
func (m *Model) continueTurn(s *Session, turn *Turn) {
	if !canContinueTurn(s, turn) {
		return
	}
	m.startTurn(s, "继续", nil, m.feed)
}

// canContinueTurn 判断失败轮次是否还能「继续本轮」：只能是会话最后一轮，
// 当前没有在跑的轮次，也没有等待人工审批的轮次。
func canContinueTurn(s *Session, turn *Turn) bool {
	if s == nil || turn == nil {
		return false
	}
	if s.Running.Get() || hasWaitingTurn(s) {
		return false
	}
	turns := s.Turns.Get()
	return len(turns) > 0 && turns[len(turns)-1] == turn && turn.Status.Get() == TurnFailed
}

// startTurn 为一轮新输入建 Turn、挂载到会话并启动回答链路。
func (m *Model) startTurn(s *Session, q string, attachments []ImageAttachment, feed *chatFeed) {
	m.touchSession(s)

	realAgent := m.runner != nil
	// 草稿会话的真实标题由 agent 的 session_meta 回传；其余情况立即用问句兜底。
	if s.Title.Peek() == "新对话" && (!realAgent || s.ID != draftSessionID) {
		fallback := utils.ConversationTitleFromQuery(q)
		if q == "" {
			fallback = "图片提问"
		}
		s.Title.Set(fallback)
	}

	thinking := agent.ThinkingDefault
	if !m.Thinking.Peek() {
		thinking = agent.ThinkingOff
	}
	turn := NewTurn(newTurnID(), q)
	turn.Thinking = thinking
	turn.Attachments.Set(append([]ImageAttachment{}, attachments...))
	// 这一轮的回答正文挂载时自动接住焦点。
	m.pendingFocusBody = turn
	rt := m.runtimeFor(s)
	rt.addTurn(turn)
	s.Turns.Update(func(turns []*Turn) []*Turn {
		return append(slices.Clone(turns), turn)
	})
	s.Running.Set(true)
	// 事件处理里的信号写入会批处理到处理函数结束；先把这一轮写进列表
	// 再做滚动，否则 ScrollToEnd 仍按发送前的轮次数算，只会滚到上一条
	// 旧消息，新提问和回答会落在输入框下面。
	ui.Flush()
	// 发送时把视图带回最新一轮；流式过程中由列表的 FollowEnd 自行跟随，
	// 不再逐批强制滚到底，用户向上查看历史时不会被不断拽回来。
	if feed != nil {
		feed.scrollToEnd()
	}

	c := ui.Current()
	if realAgent {
		parts := make([]agent.InputPart, 0, 1+len(attachments))
		if q != "" {
			parts = append(parts, agent.InputPart{Text: q})
		}
		for _, att := range attachments {
			parts = append(parts, att.inputPart())
		}
		m.realAnswer(c, s, turn, agent.RunInput{Parts: parts, Thinking: thinking})
		return
	}
	if m.photos != nil {
		m.localSearch(c, s, turn, q)
		return
	}
	m.sampleAnswer(s, turn, q)
}

// Stop 结束当前会话正在生成的回答。
func (m *Model) Stop() {
	s := m.current()
	if s == nil {
		return
	}
	m.stopSession(s)
	for _, t := range s.Turns.Peek() {
		if t.Status.Peek() == TurnRunning {
			t.finish(TurnCancelled)
			m.logTurnIfDone(s, t)
		}
	}
}

func (m *Model) stopSession(s *Session) {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.Running.Set(false)
}
