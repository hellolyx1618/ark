package service

import "github.com/egoist/mygo"

// 事件在包级用 mygo.NewEvent 声明。
//
// 注意：MyGo 事件面向应用里的网页。Ark 的界面是原生 UI（internal/gui），窗口里没有网页，
// 所以这些事件目前没有订阅方。界面需要进度时直接用回调：例如 ImportPaths 的 onProgress 参数，
// 导入页用它拿到每个文件的结果（载荷类型与本文件的 ImportProgressPayload 相同）。
var (
	// SidecarStateChanged 在本地 Python 服务状态变化时广播。
	SidecarStateChanged = mygo.NewEvent[SidecarInfo]("sidecar:state")

	// ImportProgress 在单个文件加工完成时广播。
	ImportProgress = mygo.NewEvent[ImportProgressPayload]("import:progress")
)

// ImportProgressPayload 描述单个文件的加工结果。
type ImportProgressPayload struct {
	Path    string `json:"path"`
	ItemID  int64  `json:"itemId"`
	State   string `json:"state"`             // done | failed | skipped
	Error   string `json:"error,omitempty"`   // 失败原因，state 为 failed 时有值
	Caption string `json:"caption,omitempty"` // 入库的画面描述，state 为 done 时有值
}
