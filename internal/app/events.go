package app

import "github.com/egoist/mygo"

// 事件在包级用 mygo.NewEvent 声明。
//
// 注意：MyGo 事件面向应用里的网页。Ark 的界面是原生 UI（internal/gui），窗口里没有网页，
// 所以这些事件目前没有订阅方。界面需要进度时直接用回调：例如 ImportPaths 的 onProgress 参数，
// 导入页用它拿到每个文件的结果（载荷类型与本文件的 ImportProgressPayload 相同）。
var (
	// AgentToken 流式推送对话回复的增量文本与状态。
	AgentToken = mygo.NewEvent[AgentTokenPayload]("agent:token")

	// SidecarStateChanged 在本地 Python 服务状态变化时广播。
	SidecarStateChanged = mygo.NewEvent[SidecarInfo]("sidecar:state")

	// PipelineProgress 在建库任务推进时广播。
	PipelineProgress = mygo.NewEvent[PipelineProgressPayload]("pipeline:progress")

	// ImportProgress 在单个文件加工完成时广播。
	ImportProgress = mygo.NewEvent[ImportProgressPayload]("import:progress")
)

// AgentEvidence 是一条检索命中，供界面显示缩略图与文字描述。
type AgentEvidence struct {
	ID      int64  `json:"id"`
	Caption string `json:"caption,omitempty"`
	Path    string `json:"originPath,omitempty"`
}

// AgentTokenPayload.Kind 的取值。它们是无类型字符串常量，
// 作为 Stream 载荷的判别标签，决定 GUI 从载荷的哪个字段取数据。
const (
	// PayloadKindDelta 表示回答正文的一段增量文本，内容在 Delta 字段。
	PayloadKindDelta = "delta"

	// PayloadKindEvidence 表示一条检索命中证据，内容在 Evidence 字段。
	// 目前检索命中主要随 PayloadKindStep 回填，这里保留独立的分发入口。
	PayloadKindEvidence = "evidence"

	// PayloadKindStep 表示一次归一化的步骤事件，内容在 Step 字段；
	// 执行过程、证据与生成物都从这里更新。
	PayloadKindStep = "step"

	// PayloadKindDone 表示本轮回复正常结束，MsgID 携带落库后的回复消息 ID。
	PayloadKindDone = "done"

	// PayloadKindError 表示本轮回复失败并结束，可读错误信息在 Error 字段。
	PayloadKindError = "error"
)

// TokenUsage 是一轮回复累计的模型用量；由 ADK 事件的 usageMetadata 归一化而来。
type TokenUsage struct {
	Prompt     int32  `json:"prompt,omitempty"`     // 输入提示 token
	Candidates int32  `json:"candidates,omitempty"` // 生成结果 token
	Total      int32  `json:"total,omitempty"`      // 本轮总 token
	Model      string `json:"model,omitempty"`      // 事件回报的模型版本；为空时用当前设置兜底
}

// AgentTokenPayload 是一次对话流式输出中的一个事件。
type AgentTokenPayload struct {
	ConvID   string          `json:"convId"`             // 本轮使用的会话 ID
	Kind     string          `json:"kind,omitempty"`     // PayloadKind* 之一：载荷类型
	Delta    string          `json:"delta"`              // 本增量文本
	Done     bool            `json:"done"`               // 本轮回复是否结束
	Error    string          `json:"error,omitempty"`    // 出错时的可读信息
	Evidence []AgentEvidence `json:"evidence,omitempty"` // 检索命中；与文本增量分开推送
	Step     *StepEvent      `json:"step,omitempty"`     // 归一化步骤事件
	MsgID    string          `json:"msgId,omitempty"`    // Done 载荷携带保存后的消息 ID
	Usage    *TokenUsage     `json:"usage,omitempty"`    // Done / Error 载荷携带的本轮模型用量
}

// PipelineProgressPayload 描述建库队列的整体进度。
type PipelineProgressPayload struct {
	Done   int `json:"done"`
	Total  int `json:"total"`
	Failed int `json:"failed"`
}

// ImportProgressPayload 描述单个文件的加工结果。
type ImportProgressPayload struct {
	Path    string `json:"path"`
	ItemID  int64  `json:"itemId"`
	State   string `json:"state"`             // done | failed | skipped
	Error   string `json:"error,omitempty"`   // 失败原因，state 为 failed 时有值
	Caption string `json:"caption,omitempty"` // 入库的画面描述，state 为 done 时有值
}
