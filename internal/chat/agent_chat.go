package chat

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
)

/**
Model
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
                                         ├─ Kind / Name / MimeType（不可变）
                                         ├─ Path *ui.Signal[string]
                                         ├─ Content *ui.Signal[string]
                                         ├─ Status *ui.Signal[ArtifactStatus]
                                         └─ Size *ui.Signal[int64]
*/

// ---------- 枚举 ----------

type StepKind int

const (
	StepMessage StepKind = iota // 中间文本
	StepThink                   // 思考活动组
	StepTools                   // 工具调用活动组
)

type ArtifactKind int

const (
	ArtifactFile ArtifactKind = iota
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
	Action      string // "Think" / "Read" / "Run" / "Generate" ...
	Detail      *ui.Signal[string]
	Done        *ui.Signal[bool]
	ArtifactIDs []string // 该活动产生的生成物引用
}

func NewActivity(id, action string) *ActivityState {
	return &ActivityState{
		ID:     id,
		Action: action,
		Detail: ui.NewSignal(""),
		Done:   ui.NewSignal(false),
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

type TurnState struct {
	ID      string
	Prompt  string
	Started time.Time

	Final    *ui.Signal[string] // 最终文本
	Steps    *ui.Signal[[]*StepState]
	Complete *ui.Signal[bool]

	ArtifactIDs []string // 最终输出附带的生成物引用
}

func NewTurn(id, prompt string) *TurnState {
	return &TurnState{
		ID:       id,
		Prompt:   prompt,
		Started:  time.Now(),
		Final:    ui.NewSignal(""),
		Steps:    ui.NewSignalFunc([]*StepState{}, nil),
		Complete: ui.NewSignal(false),
	}
}

// ---------- Artifact 模型：内部字段各自成信号 ----------

type Artifact struct {
	ID       string
	Kind     ArtifactKind
	Name     string
	MimeType string

	Path    *ui.Signal[string]
	Content *ui.Signal[string]
	Status  *ui.Signal[ArtifactStatus]
	Size    *ui.Signal[int64]
}

func NewArtifact(id string, kind ArtifactKind, name, mime string) *Artifact {
	return &Artifact{
		ID:       id,
		Kind:     kind,
		Name:     name,
		MimeType: mime,
		Path:     ui.NewSignal(""),
		Content:  ui.NewSignal(""),
		Status:   ui.NewSignal(ArtifactGenerating),
		Size:     ui.NewSignal(int64(0)),
	}
}

// ---------- 会话模型 ----------

type Session struct {
	ID        string
	Title     *ui.Signal[string]
	Turns     *ui.Signal[[]*TurnState] // 只管理增删和顺序
	Running   *ui.Signal[bool]
	Artifacts *ui.Signal[[]*Artifact] // 只管理增删和顺序
	cancel    context.CancelFunc
}

func NewSession(id, title string) *Session {
	return &Session{
		ID:        id,
		Title:     ui.NewSignal(title),
		Turns:     ui.NewSignalFunc([]*TurnState{}, nil),
		Running:   ui.NewSignal(false),
		Artifacts: ui.NewSignalFunc([]*Artifact{}, nil),
	}
}

// ---------- 应用级模型 ----------

type Model struct {
	Sessions *ui.Signal[[]*Session]
	ActiveID *ui.Signal[string]

	activeTurns     *ui.Memo[[]*TurnState]
	activeArtifacts *ui.Memo[[]*Artifact]

	// 非响应式索引
	sessionsByID map[string]*Session
	sessionRt    map[string]*sessionRuntime
}

func NewModel() *Model {
	m := &Model{
		Sessions:     ui.NewSignalFunc([]*Session{}, nil),
		ActiveID:     ui.NewSignal(""),
		sessionsByID: make(map[string]*Session),
		sessionRt:    make(map[string]*sessionRuntime),
	}
	m.activeTurns = ui.NewMemoFunc(func() []*TurnState {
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
		return s.Artifacts.Get()
	}, nil)
	return m
}

func (m *Model) session(id string) *Session {
	return m.sessionsByID[id] // 用索引，不线性查找
}

func (m *Model) artifact(sessID, id string) *Artifact {
	if rt := m.sessionRt[sessID]; rt != nil {
		return rt.artifacts[id]
	}
	return nil
}

//
//func (m *Model) session(id string) *Session {
//	for _, s := range m.Sessions.Get() {
//		if s.ID == id {
//			return s
//		}
//	}
//	return nil
//}
//
//func (m *Model) turn(sess *Session, id string) *Turn {
//	for _, t := range sess.Turns.Get() {
//		if t.ID == id {
//			return t
//		}
//	}
//	return nil
//}
//
//func (m *Model) artifact(sess *Session, id string) *Artifact {
//	for _, a := range sess.Artifacts.Get() {
//		if a.ID == id {
//			return a
//		}
//	}
//	return nil
//}

// ---------- 运行时索引（非响应式） ----------

type turnRuntime struct {
	turn      *TurnState
	thinkStep *StepState
	toolStep  *StepState
	thinkAct  *ActivityState
	stepByID  map[string]*StepState
	actByID   map[string]*ActivityState
}

func newTurnRuntime(t *TurnState) *turnRuntime {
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
	_ = s
}

type sessionRuntime struct {
	sess      *Session
	turns     map[string]*TurnState
	artifacts map[string]*Artifact
	turnRt    map[string]*turnRuntime // turnID → turnRuntime
}

func newSessionRuntime(s *Session) *sessionRuntime {
	rt := &sessionRuntime{
		sess:      s,
		turns:     make(map[string]*TurnState),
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

func (rt *sessionRuntime) addTurn(t *TurnState) *turnRuntime {
	rt.turns[t.ID] = t
	trt := newTurnRuntime(t)
	rt.turnRt[t.ID] = trt
	return trt
}

func (rt *sessionRuntime) addArtifact(a *Artifact) {
	rt.artifacts[a.ID] = a
}
