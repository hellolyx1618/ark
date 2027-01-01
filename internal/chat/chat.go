package chat

import (
	"context"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/usage"
)

/**
State
 └─ Sessions *ui.Signal[[]*Session]
     └─ Session
         ├─ Title *ui.Signal[string]
         ├─ Turns *ui.Signal[[]*Turn]          // 只管理增删和顺序
         ├─ Files *ui.Signal[[]*GeneratedFile] // 当前会话生成物索引，无版本
         └─ Running *ui.Signal[bool]
             └─ Turn
                 ├─ Prompt / Started（不可变）
                ├─ Final *ui.Signal[string]       // 最终输出
                ├─ Complete *ui.Signal[bool]      // 完成后折叠 Steps
                ├─ Compaction *ui.Signal[bool]    // 本轮是否发生过上下文压缩
                ├─ Steps *ui.Signal[[]*StepState] // 只管理增删和顺序
                 └─ FileIDs *ui.Signal[[]string]   // 本轮引用的生成物文件 ID
                     └─ StepState
                         ├─ Kind StepKind          // Message / Think / Tools
                         ├─ Title *ui.Signal[string]
                         ├─ Message *ui.Signal[string]
                         └─ Activities *ui.Signal[[]*ActivityState] // 只管理增删和顺序
                             └─ ActivityState
                                 ├─ Action string   // Think / Read / Run / Generate
                                 ├─ Detail *ui.Signal[string] // 流式内容
                                 ├─ Done *ui.Signal[bool]
                                 └─ FileIDs *ui.Signal[[]string] // 该活动产生的生成物文件 ID
*/

// ---------- 枚举 ----------

type StepKind int

const (
	StepMessage  StepKind = iota // 中间文本
	StepThink                    // 思考活动组
	StepTools                    // 工具调用活动组
	StepApproval                 // 审批活动组
)

type ApprovalDecision int

const (
	ApprovalPending ApprovalDecision = iota
	ApprovalApproved
	ApprovalRejected
)

type TurnStatus int

const (
	TurnRunning         TurnStatus = iota // 正在运行
	TurnWaitingApproval                   // 等待人工审批
	TurnCompleted                         // 正常完成
	TurnFailed                            // 出错
	TurnCancelled                         // 用户取消/用户中断
)

type ActivityStatus int

const (
	ActivityRunning ActivityStatus = iota
	ActivityCompleted
	ActivityFailed
	ActivityTimeout
)

// FileKind 是生成物文件的展示类别。FileUnknown 是零值。
type FileKind int

const (
	FileUnknown FileKind = iota
	FileDocument
	FileImage
	FileCode
	FileDiff
	FileLink
)

// FileStatus 是生成物文件的当前可用状态。
type FileStatus int

const (
	FileComplete FileStatus = iota
	FileFailed
)

// ---------- Activity 模型：Detail / Done 各自成信号 ----------

type ActivityState struct {
	ID         string
	Action     string             // 原始动作/方法名，如 "query_photos_by_content"、"Think"
	Name       string             // 展示给用户的名称，如 "照片检索"；非工具活动可留空
	Args       *ui.Signal[string] // 工具调用参数原文；展开详情时格式化成 JSON
	Result     *ui.Signal[string] // 工具返回原文；展开详情时格式化成 JSON
	Detail     *ui.Signal[string] // 思考活动的推理文本或审批活动的说明；工具行展示由 toolPresenter 从 Args/Result 派生
	Status     *ui.Signal[ActivityStatus]
	Decision   *ui.Signal[ApprovalDecision]  // 仅审批 Activity 使用
	FileIDs    *ui.Signal[[]string]          // 该活动产生的生成物文件 ID
	Photos     *ui.Signal[[]domain.PhotoHit] // 照片检索命中的证据；只由结果事件写入
	FileDiff   *ui.Signal[*agui.FileDiff]    // write/edit 的结构化文件差异；审批与工具详情共用
	ToolCallID string                        // 审批 Activity 对应的原始工具调用 ID
	// ApprovalScopes 是审批请求支持的授权范围；nil 表示旧式审批，仅支持单次批准。
	ApprovalScopes []approval.Scope
	// ApprovalConstraints 是本会话允许/始终允许将落盘的参数约束，仅用于卡片展示。
	ApprovalConstraints *approval.Constraints
	// ApprovalScope 是用户最终选择的授权范围，供恢复请求回传给审批守卫。
	ApprovalScope approval.Scope
	// diffView 是 FileDiff 对应的只读差分视图状态，diffViewShown 记录它当前
	// 展示的差异指针；重复渲染时复用同一份，避免展开与滚动状态丢失。
	diffView      *editor.DiffState
	diffViewShown *agui.FileDiff
	// readFileEditor 是 read_file 详情里只读代码编辑器的状态，readFileShown
	// 记录当前已载入的正文；结果刷新与重复渲染时复用同一份状态。
	readFileEditor *editor.State
	readFileShown  string
}

func NewActivity(id, action string) *ActivityState {
	return &ActivityState{
		ID:       id,
		Action:   action,
		Args:     ui.NewSignal(""),
		Result:   ui.NewSignal(""),
		Detail:   ui.NewSignal(""),
		Status:   ui.NewSignal(ActivityRunning),
		Decision: ui.NewSignal(ApprovalPending),
		FileIDs:  ui.NewSignalFunc([]string{}, nil),
		Photos:   ui.NewSignalFunc([]domain.PhotoHit{}, nil),
		FileDiff: ui.NewSignal[*agui.FileDiff](nil),
	}
}

// ---------- Step 模型：Title / Message / Activities 各自成信号 ----------

type StepState struct {
	ID         string
	Kind       StepKind
	Title      *ui.Signal[string]
	Message    *ui.Signal[string]
	Activities *ui.Signal[[]*ActivityState]
}

func NewStep(id string, kind StepKind, title string) *StepState {
	return &StepState{
		ID:         id,
		Kind:       kind,
		Title:      ui.NewSignal(title),
		Message:    ui.NewSignal(""),
		Activities: ui.NewSignalFunc([]*ActivityState{}, nil),
	}
}

// ---------- Turn 模型：Final / Steps / Complete 各自成信号 ----------

// TurnError 是一轮运行失败时的错误信息和错误码；零值表示没有错误。
// Limit / Used 是护栏类错误的上限与已用量，单位随错误码而定。
type TurnError struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Used    int    `json:"used,omitempty"`
}

// ReplyFeedback 是用户对一条助手回答的本地评价，两位互斥为单选。
type ReplyFeedback int

const (
	ReplyFeedbackNone ReplyFeedback = iota
	ReplyFeedbackUp
	ReplyFeedbackDown
)

type Turn struct {
	ID      string
	Prompt  string
	Started time.Time
	Ended   time.Time
	// Thinking 是本轮发送时的思考模式；审批恢复沿用同一设置。
	Thinking agent.ThinkingMode

	Attachments *ui.Signal[[]ImageAttachment] // 本轮用户附带的图片
	FileIDs     *ui.Signal[[]string]          // 最终输出附带的生成物文件 ID
	Final       *ui.Signal[string]            // 最终文本
	Error       *ui.Signal[TurnError]         // 本轮运行错误；零值表示没有错误
	// Compaction 表示本轮发生过上下文压缩；界面据此显示压缩分割线。
	Compaction *ui.Signal[bool]
	Steps      *ui.Signal[[]*StepState]
	Status     *ui.Signal[TurnStatus]
	Usage      *ui.Signal[[]aguiev.TokenUsage] // 助手专有：终态写入
	// ContextUsed 是终态事件携带的当前上下文占用（最近实测输入 + 未测尾部估算）。
	ContextUsed int64
	// ContextEstimated 表示 ContextUsed 含尚未被请求实测的估算尾部。
	ContextEstimated bool
	// Feedback 是当前运行内对回答的赞 / 踩标记；不写库。
	Feedback *ui.Signal[ReplyFeedback]
	// PendingInterrupts 是当前等待用户决定的 interrupt ID，按请求顺序保存。
	PendingInterrupts *ui.Signal[[]string]
}

func NewTurn(id, prompt string) *Turn {
	return &Turn{
		ID:                id,
		Prompt:            prompt,
		Started:           time.Now(),
		Attachments:       ui.NewSignalFunc([]ImageAttachment{}, attachmentsEqual),
		FileIDs:           ui.NewSignalFunc([]string{}, nil),
		Final:             ui.NewSignal(""),
		Error:             ui.NewSignal(TurnError{}),
		Compaction:        ui.NewSignal(false),
		Steps:             ui.NewSignalFunc([]*StepState{}, nil),
		Status:            ui.NewSignal(TurnRunning),
		Usage:             ui.NewSignalFunc([]aguiev.TokenUsage{}, nil),
		Feedback:          ui.NewSignal(ReplyFeedbackNone),
		PendingInterrupts: ui.NewSignalFunc([]string{}, nil),
	}
}

// finish 把轮次置为终态并记录结束时间。Ended 用于处理过程的用时统计；
// 先记时间再改状态，界面在状态变化时重新计算摘要就能读到它。
func (t *Turn) finish(status TurnStatus) {
	if terminalStatus(status) && t.Ended.IsZero() {
		t.Ended = time.Now()
	}
	t.Status.Set(status)
}

// GeneratedFile 是当前会话生成物索引在界面里的表示。它指向一个真实文件，
// 没有版本号；内容始终从磁盘读取。
type GeneratedFile struct {
	ID       string
	Path     string
	Name     string
	Kind     *ui.Signal[FileKind]
	MimeType *ui.Signal[string]
	Size     *ui.Signal[int64]
	Content  *ui.Signal[string]
	Status   *ui.Signal[FileStatus]

	revision int64 // 每次重新载入索引递增，用于重新读取真实文件预览
	// codeEditor 是代码文件侧栏预览按需创建的只读编辑器状态；Markdown 与
	// 普通文本不创建。同一文件重复预览时复用，保留滚动位置和折叠。
	codeEditor *editor.State
}

func NewGeneratedFile(id, path, name, mime string, size int64, missing bool) *GeneratedFile {
	status := FileComplete
	if missing {
		status = FileFailed
	}
	return &GeneratedFile{
		ID:       id,
		Path:     path,
		Name:     name,
		Kind:     ui.NewSignal(fileKindFromMime(mime)),
		MimeType: ui.NewSignal(mime),
		Size:     ui.NewSignal(size),
		Content:  ui.NewSignal(""),
		Status:   ui.NewSignal(status),
	}
}

// ---------- 会话模型 ----------

type Session struct {
	ID      string
	Title   *ui.Signal[string]
	Turns   *ui.Signal[[]*Turn]
	Running *ui.Signal[bool]
	// UpdatedAt 是最近一次活动时间，侧栏“最近”列表按它显示相对时间；零值表示还没有时间可显示。
	UpdatedAt *ui.Signal[time.Time]
	// Files 是 agent_session_files 索引的当前生成物，每个文件一行，无版本。
	Files *ui.Signal[[]*GeneratedFile]
	// ContextBreakdown 是最近一次模型请求的三部分上下文估算；nil 表示无分项。
	ContextBreakdown *usage.ContextUsageBreakdown
	cancel           context.CancelFunc
}

func NewSession(id, title string) *Session {
	return &Session{
		ID:        id,
		Title:     ui.NewSignal(title),
		Turns:     ui.NewSignalFunc([]*Turn{}, nil),
		Running:   ui.NewSignal(false),
		UpdatedAt: ui.NewSignal(time.Time{}),
		Files:     ui.NewSignalFunc([]*GeneratedFile{}, nil),
	}
}

// ---------- 应用级模型 ----------

type State struct {
	Sessions *ui.Signal[[]*Session]
	ActiveID *ui.Signal[string]

	activeTurns *ui.Memo[[]*Turn]
	// activeFiles 是当前会话由 agent_session_files 索引提供的生成物（每个文件一行，无版本）。
	activeFiles *ui.Memo[[]*GeneratedFile]

	// 非响应式索引
	sessionsByID map[string]*Session
	sessionRt    map[string]*sessionRuntime
}

func NewState() *State {
	m := &State{
		Sessions:     ui.NewSignalFunc([]*Session{}, nil),
		ActiveID:     ui.NewSignal(""),
		sessionsByID: make(map[string]*Session),
		sessionRt:    make(map[string]*sessionRuntime),
	}
	m.activeTurns = ui.NewMemoFunc(func() []*Turn {
		s := m.sessionsByID[m.ActiveID.Get()]
		if s == nil {
			return nil
		}
		return s.Turns.Get()
	}, nil)
	m.activeFiles = ui.NewMemoFunc(func() []*GeneratedFile {
		s := m.sessionsByID[m.ActiveID.Get()]
		if s == nil {
			return nil
		}
		return s.Files.Get()
	}, nil)
	return m
}

func (m *State) session(id string) *Session {
	return m.sessionsByID[id] // 用索引，不线性查找
}

// ---------- 运行时索引（非响应式） ----------

type turnRuntime struct {
	// turn 是这条运行期记录对应的轮次，步骤和活动都写回这个 Turn。
	turn *Turn
	// thinkStep 是最近生成的思考步骤。
	thinkStep *StepState
	// toolStep 是最近生成的工具步骤。
	toolStep *StepState
	// thinkAct 是最近生成的思考活动。
	thinkAct *ActivityState
	// stepByID 按步骤 ID 索引本轮的步骤。
	stepByID map[string]*StepState
	// actByID 按活动 ID 索引本轮的活动。
	actByID map[string]*ActivityState
	// textMessageID 是当前正在流式接收的助手正文消息 ID。
	textMessageID string
	// logged 表示本轮结束快照是否已写入 sessions 目录，避免重复写。
	logged bool
}

func newTurnRuntime(t *Turn) *turnRuntime {
	return &turnRuntime{
		turn:     t,
		stepByID: make(map[string]*StepState),
		actByID:  make(map[string]*ActivityState),
	}
}

func (rt *turnRuntime) addStep(s *StepState) {
	rt.stepByID[s.ID] = s
	switch s.Kind {
	case StepThink:
		rt.thinkStep = s
	case StepTools:
		rt.toolStep = s
	}
}

func (rt *turnRuntime) addActivity(s *StepState, a *ActivityState) {
	rt.actByID[a.ID] = a
	if s != nil && s.Kind == StepThink {
		rt.thinkAct = a
	}
}

type sessionRuntime struct {
	sess   *Session
	turns  map[string]*Turn
	turnRt map[string]*turnRuntime // turnID → turnRuntime
}

func newSessionRuntime(s *Session) *sessionRuntime {
	rt := &sessionRuntime{
		sess:   s,
		turns:  make(map[string]*Turn),
		turnRt: make(map[string]*turnRuntime),
	}
	for _, t := range s.Turns.Get() {
		rt.turns[t.ID] = t
		rt.turnRt[t.ID] = turnRuntimeFromTurn(t)
	}
	return rt
}

// turnRuntimeFromTurn 从已恢复的轮次重建运行期索引。历史加载后审批恢复会继续
// 复用同一个轮次，后续事件要能找到原有的步骤和活动，不能从空索引开始。
func turnRuntimeFromTurn(t *Turn) *turnRuntime {
	trt := newTurnRuntime(t)
	if t == nil {
		return trt
	}
	for _, step := range t.Steps.Peek() {
		if step == nil {
			continue
		}
		trt.addStep(step)
		for _, act := range step.Activities.Peek() {
			if act != nil {
				trt.addActivity(step, act)
			}
		}
	}
	return trt
}

func (rt *sessionRuntime) addTurn(t *Turn) *turnRuntime {
	rt.turns[t.ID] = t
	trt := newTurnRuntime(t)
	rt.turnRt[t.ID] = trt
	return trt
}
