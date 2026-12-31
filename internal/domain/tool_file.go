package domain

// ---------- 文件改动展示 ----------

// FileDiff 是写入/编辑文件后给界面展示的结构化逐行差异。
// Lines 只保留变化行和前后各两行上下文，空档用 Op=DiffOpGap 的占位行表示。
type FileDiff struct {
	Path    string         `json:"path,omitempty"`
	CallID  string         `json:"callId,omitempty"`
	Added   int            `json:"added"`
	Deleted int            `json:"deleted"`
	Lines   []FileDiffLine `json:"lines,omitempty"`
}

// FileDiffLine 是 FileDiff 里的一行。Op 取 DiffOp* 常量；Gap 行只有 Text。
type FileDiffLine struct {
	Op      string `json:"op"`
	Text    string `json:"text,omitempty"`
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
}

const (
	DiffOpContext = "ctx"
	DiffOpAdded   = "add"
	DiffOpDeleted = "del"
	DiffOpGap     = "gap"
)

// ApprovalKindFileDiff 是 Agent 设定文件审批 payload 的 kind 值；chat 只对
// 这种 payload 解析并渲染结构化 diff。
const ApprovalKindFileDiff = "file_diff"

// FileDiffStateKey 是 write/edit 成功后经 ctx.Actions().StateDelta 传给 AG-UI
// 转换层的内部键。转换层把它移到 ToolCallResultEvent.Metadata 后不再下发普通
// state delta，避免它在 UI 状态里多出一项。
const FileDiffStateKey = "ui_file_diff"

// FileDiffMetadataKey 是 ToolCallResultEvent.Metadata 里携带结构化文件 diff
// 的键。它来自 write_file/edit_file 成功后的 StateDelta 旁路，不进入工具结果
// JSON，也不进入模型上下文。
const FileDiffMetadataKey = "fileDiff"
