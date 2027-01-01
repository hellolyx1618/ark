package agui

// 本文件是 agent 与界面共享的协议契约：工具名、审批 payload kind、AG-UI 事件
// 扩展元数据键，以及随事件传输的纯值结构。它们不包含行为，供 agent 侧写入、
// 界面侧读取；解析与展示逻辑分别留在各自归属层。

// ---------- 工具名 ----------

// 内置工具名常量：UI 的 ToolPresenter 注册表用它们做 key，
// 工具实现与审批逻辑也引用它们，避免工具名字面串散落各处。
// 工具入参/返回结构与工具实现一起定义在 internal/agent/tools。
const (
	ToolQueryPhotosByContent = "query_photos_by_content"
	ToolQueryPhotosByTime    = "query_photos_by_time"
	ToolQueryPhotosByPeople  = "query_photos_by_people"
	ToolQueryPhotosByPlace   = "query_photos_by_place"
	ToolReadFile             = "read_file"
	ToolWriteFile            = "write_file"
	ToolEditFile             = "edit_file"
	ToolListDirectory        = "list_directory"
	ToolGlob                 = "glob"
	ToolGrep                 = "grep"
	ToolRunCommand           = "run_command"
	ToolMemory               = "memory"
	ToolGenerateImage        = "generate_image"
	ToolCreateImportTask     = "create_import_task"
	ToolGetImportTask        = "get_import_task"
	ToolListImportTasks      = "list_import_tasks"
	ToolCancelImportTask     = "cancel_import_task"
	ToolRetryImportTask      = "retry_import_task"
	ToolListArtifacts        = "list_artifacts"
	ToolLoadArtifacts        = "load_artifacts"
	// ADK skilltoolset 暴露的技能工具名。
	ToolListSkills        = "list_skills"
	ToolLoadSkill         = "load_skill"
	ToolLoadSkillResource = "load_skill_resource"
)

// ToolOutputProvenanceKey 是宿主给每条工具结果添加的来源标注字段。它位于
// 结果对象顶层，和工具原本的字段并列，不改变 result/output 等载荷的形状。
const ToolOutputProvenanceKey = "_provenance"

// ---------- 审批 payload kind ----------

// ApprovalKindCommand 是 run_command 审批 payload 的 kind 值。审批文案本身
// 已经可直接阅读，payload 同时保留结构化字段，方便日后展示或审计。
const ApprovalKindCommand = "command"

// ApprovalKindFileDiff 是 Agent 设定文件审批 payload 的 kind 值；chat 只对
// 这种 payload 解析并渲染结构化 diff。
const ApprovalKindFileDiff = "file_diff"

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

// FileDiffStateKey 是 write/edit 成功后经 ctx.Actions().StateDelta 传给 AG-UI
// 转换层的内部键。转换层把它移到 ToolCallResultEvent.Metadata 后不再下发普通
// state delta，避免它在 UI 状态里多出一项。
const FileDiffStateKey = "ui_file_diff"

// FileDiffMetadataKey 是 ToolCallResultEvent.Metadata 里携带结构化文件 diff
// 的键。它来自 write_file/edit_file 成功后的 StateDelta 旁路，不进入工具结果
// JSON，也不进入模型上下文。
const FileDiffMetadataKey = "fileDiff"

// ---------- 上下文占用 ----------

// ContextBreakdownMetadataKey 是终态事件元数据里携带的最近一次请求三部分估算。
const ContextBreakdownMetadataKey = "contextBreakdown"

// ContextUsedMetadataKey 是终态事件元数据里携带的当前上下文占用：
// 最近一次实测输入加上之后追加内容（本轮回复、工具结果等）的估算尾部。
const ContextUsedMetadataKey = "contextUsed"

// ContextEstimatedMetadataKey 表示上下文占用里包含尚未被模型请求实测的估算部分。
const ContextEstimatedMetadataKey = "contextEstimated"

// ContextBreakdownCustomMetadataKey 是 ADK 事件 CustomMetadata 里保存的一次
// 模型请求分项，随 agent_events 落库，供界面取最近一次请求还原上下文构成。
const ContextBreakdownCustomMetadataKey = "arkContextBreakdown"

// InvocationIDMetadataKey 是 RUN_STARTED 元数据里携带 ADK invocation ID 的键。
// AG-UI 的 runId 标识一次 run，ADK 的 invocation ID 则可能跨审批暂停/恢复复用，
// 两者不是同一个东西：界面用这个值归并逻辑轮次，用 runId 标识当前这一轮流。
const InvocationIDMetadataKey = "invocationId"

// ---------- 运行错误进度 ----------

// RunErrorDetails 是护栏类运行错误的结构化进度：上限与已用量。
// 单位随错误码而定：模型调用次数、token 数、工具调用次数或秒数。
type RunErrorDetails struct {
	Limit int
	Used  int
}

// AG-UI RUN_ERROR 事件元数据里携带的上限与已用量键名。
const (
	RunErrorLimitMetadataKey = "errorLimit"
	RunErrorUsedMetadataKey  = "errorUsed"
)

// ADK 会话事件 CustomMetadata 里持久化的同名进度，历史恢复时还原。
const (
	RunErrorLimitCustomMetadataKey = "arkErrorLimit"
	RunErrorUsedCustomMetadataKey  = "arkErrorUsed"
)
