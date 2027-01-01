package domain

// PhotoHit 是工具返回给模型看的精简照片字段；避免把整条记录和时间指针都塞进 prompt。
//
// 它同时是界面上的证据条目：检索类工具的命中直接挂在工具卡上，
// 不再有一层重复的证据投影。
//
// 注意 People 是切片，**类型不可比较**：比较证据要按 ID 逐项比。
type PhotoHit struct {
	ID         int64    `json:"id"`
	Caption    string   `json:"caption,omitempty"`
	PlaceName  string   `json:"placeName,omitempty"`
	TsStart    string   `json:"tsStart,omitempty"`
	People     []string `json:"people,omitempty"`
	OriginPath string   `json:"originPath,omitempty"`
}
