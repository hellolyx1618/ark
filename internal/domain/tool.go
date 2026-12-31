package domain

// 这里是内置工具的名字常量：UI 的 ToolPresenter 注册表用它们做 key，
// 工具实现与审批逻辑也引用它们，避免工具名字面串散落各处。
// 工具入参/返回结构与工具实现一起定义在 internal/agent/tools。

// 工具名常量。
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
