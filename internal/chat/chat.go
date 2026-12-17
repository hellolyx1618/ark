package chat

import (
	"context"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
)

/**
State
 └─ Sessions *ui.Signal[[]*Session]
     └─ Session
         ├─ Title *ui.Signal[string]
         ├─ Turns *ui.Signal[[]*Turn]          // 只管理增删和顺序
         ├─ Artifacts *ui.Signal[[]*Artifact]  // 只管理增删和顺序
         └─ Running *ui.Signal[bool]
             └─ Turn
                 ├─ Prompt / Started（不可变）
                 ├─ Final *ui.Signal[string]       // 最终输出
                 ├─ Complete *ui.Signal[bool]      // 完成后折叠 Steps
                 ├─ Steps *ui.Signal[[]*StepState] // 只管理增删和顺序
                 └─ ArtifactIDs []string           // 最终输出附带的生成物引用
                     └─ StepState
                         ├─ Kind StepKind          // Message / Think / Tools
                         ├─ Title *ui.Signal[string]
                         ├─ Message *ui.Signal[string]
                         └─ Activities *ui.Signal[[]*ActivityState] // 只管理增删和顺序
                             └─ ActivityState
                                 ├─ Action string   // Think / Read / Run / Generate
                                 ├─ Detail *ui.Signal[string] // 流式内容
                                 ├─ Done *ui.Signal[bool]
                                 └─ ArtifactIDs []string      // 该活动产生的生成物引用
                                     └─ Artifact
                                         ├─ Name / Version（不可变）
                                         ├─ Kind *ui.Signal[ArtifactKind]  // 元信息加载前为 Unknown
                                         ├─ MimeType *ui.Signal[string]    // 元信息加载前为空
                                         ├─ Path *ui.Signal[string]
                                         ├─ Content *ui.Signal[string]
                                         ├─ Status *ui.Signal[ArtifactStatus]
                                         └─ Size *ui.Signal[int64]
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

type ArtifactKind int

const (
	// ArtifactUnknown 必须是零值：事件里只有 name/version，元信息加载前先用未知占位。
	ArtifactUnknown ArtifactKind = iota
	ArtifactFile
	ArtifactImage
	ArtifactCode
	ArtifactDiff
	ArtifactLink
)

type ArtifactStatus int

const (
	ArtifactGenerating ArtifactStatus = iota
	ArtifactComplete
	ArtifactFailed
)

// ---------- Activity 模型：Detail / Done 各自成信号 ----------

type ActivityState struct {
	ID          string
	Action      string // 原始动作/方法名，如 "search_photos"、"Think"
	ActionName  string // 展示给用户的名称，如 "照片检索"；非工具活动可留空
	Detail      *ui.Signal[string]
	Status      *ui.Signal[ActivityStatus]   // 替代 Done
	Decision    *ui.Signal[ApprovalDecision] // 仅审批 Activity 使用
	ArtifactIDs []string                     // 该活动产生的生成物引用
}

func NewActivity(id, action string) *ActivityState {
	return &ActivityState{
		ID:       id,
		Action:   action,
		Detail:   ui.NewSignal(""),
		Status:   ui.NewSignal(ActivityRunning),
		Decision: ui.NewSignal(ApprovalPending),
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
type TurnError struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

type Turn struct {
	ID          string
	Prompt      string
	Started     time.Time
	ArtifactIDs []string // 最终输出附带的生成物引用

	Final  *ui.Signal[string]    // 最终文本
	Error  *ui.Signal[TurnError] // 本轮运行错误；零值表示没有错误
	Steps  *ui.Signal[[]*StepState]
	Status *ui.Signal[TurnStatus]
	Usage  *ui.Signal[[]events.TokenUsage] // 助手专有：终态写入
}

func NewTurn(id, prompt string) *Turn {
	return &Turn{
		ID:      id,
		Prompt:  prompt,
		Started: time.Now(),
		Final:   ui.NewSignal(""),
		Error:   ui.NewSignal(TurnError{}),
		Steps:   ui.NewSignalFunc([]*StepState{}, nil),
		Status:  ui.NewSignal(TurnRunning),
		Usage:   ui.NewSignalFunc([]events.TokenUsage{}, nil),
	}
}

// ---------- Artifact 模型：内部字段各自成信号 ----------

type Artifact struct {
	ID      string
	Version int64 // 同一文件的历史版本号；由 artifact.Service.Save 返回
	Name    string

	Kind     *ui.Signal[ArtifactKind] // 元信息加载前为 ArtifactUnknown
	MimeType *ui.Signal[string]       // 元信息加载前为空

	Path    *ui.Signal[string]
	Content *ui.Signal[string]
	Status  *ui.Signal[ArtifactStatus]
	Size    *ui.Signal[int64]
}

func NewArtifact(id string, kind ArtifactKind, name, mime string) *Artifact {
	return &Artifact{
		ID:       id,
		Kind:     ui.NewSignal(kind),
		Name:     name,
		MimeType: ui.NewSignal(mime),
		Path:     ui.NewSignal(""),
		Content:  ui.NewSignal(""),
		Status:   ui.NewSignal(ArtifactGenerating),
		Size:     ui.NewSignal(int64(0)),
	}
}

// ---------- 会话模型 ----------

type Session struct {
	ID      string
	Title   *ui.Signal[string]
	Turns   *ui.Signal[[]*Turn]
	Running *ui.Signal[bool]
	// Artifacts 保存该会话的全部生成物版本（含历史版本），按到达顺序追加；
	// 某一轮只通过 Turn.ArtifactIDs 引用当时版本，不在这里按文件名去重。
	Artifacts *ui.Signal[[]*Artifact]
	cancel    context.CancelFunc
}

func NewSession(id, title string) *Session {
	return &Session{
		ID:        id,
		Title:     ui.NewSignal(title),
		Turns:     ui.NewSignalFunc([]*Turn{}, nil),
		Running:   ui.NewSignal(false),
		Artifacts: ui.NewSignalFunc([]*Artifact{}, nil),
	}
}

// ---------- 应用级模型 ----------

type State struct {
	Sessions *ui.Signal[[]*Session]
	ActiveID *ui.Signal[string]

	activeTurns *ui.Memo[[]*Turn]
	// activeArtifacts 是当前会话生成物的只读派生视图：按文件名归并、只保留最新版本，
	// 供右侧当前文件列表使用；不会删除或覆盖 Session.Artifacts 中的历史版本。
	activeArtifacts *ui.Memo[[]*Artifact]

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
	m.activeArtifacts = ui.NewMemoFunc(func() []*Artifact {
		s := m.sessionsByID[m.ActiveID.Get()]
		if s == nil {
			return nil
		}
		// 会话侧栏展示当前文件：按名称取最新版本；Session.Artifacts 仍保留全部历史。
		return latestArtifacts(s.Artifacts.Get())
	}, nil)
	return m
}

func (m *State) session(id string) *Session {
	return m.sessionsByID[id] // 用索引，不线性查找
}

func (m *State) artifact(sessID, id string) *Artifact {
	if rt := m.sessionRt[sessID]; rt != nil {
		return rt.artifacts[id]
	}
	return nil
}

//
//func (m *State) session(id string) *Session {
//	for _, s := range m.Sessions.Get() {
//		if s.ID == id {
//			return s
//		}
//	}
//	return nil
//}
//
//func (m *State) turn(sess *Session, id string) *Turn {
//	for _, t := range sess.Turns.Get() {
//		if t.ID == id {
//			return t
//		}
//	}
//	return nil
//}
//
//func (m *State) artifact(sess *Session, id string) *Artifact {
//	for _, a := range sess.Artifacts.Get() {
//		if a.ID == id {
//			return a
//		}
//	}
//	return nil
//}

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
	sess      *Session
	turns     map[string]*Turn
	artifacts map[string]*Artifact
	turnRt    map[string]*turnRuntime // turnID → turnRuntime
}

func newSessionRuntime(s *Session) *sessionRuntime {
	rt := &sessionRuntime{
		sess:      s,
		turns:     make(map[string]*Turn),
		artifacts: make(map[string]*Artifact),
		turnRt:    make(map[string]*turnRuntime),
	}
	for _, t := range s.Turns.Get() {
		rt.turns[t.ID] = t
		rt.turnRt[t.ID] = newTurnRuntime(t)
	}
	for _, a := range s.Artifacts.Get() {
		rt.artifacts[a.ID] = a
	}
	return rt
}

func (rt *sessionRuntime) addTurn(t *Turn) *turnRuntime {
	rt.turns[t.ID] = t
	trt := newTurnRuntime(t)
	rt.turnRt[t.ID] = trt
	return trt
}

func (rt *sessionRuntime) addArtifact(a *Artifact) {
	rt.artifacts[a.ID] = a
}
