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

// AgentTokenPayload 是一次对话流式输出中的一个事件。
type AgentTokenPayload struct {
	ConvID   string          `json:"convId"`             // 本轮使用的会话 ID
	Delta    string          `json:"delta"`              // 本增量文本
	Done     bool            `json:"done"`               // 本轮回复是否结束
	Error    string          `json:"error,omitempty"`    // 出错时的可读信息
	Evidence []AgentEvidence `json:"evidence,omitempty"` // 检索命中；与文本增量分开推送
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
