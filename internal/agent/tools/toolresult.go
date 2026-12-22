package tools

import (
	"encoding/json"

	"github.com/hellolyx1618/ark/internal/model"
)

// 这里是**工具契约**：工具叫什么、返回什么结构。
//
// 这一层不含任何展示文案——标题、参数摘要、结果摘要、图标类别都是「怎么显示」，
// 归 gui 包（internal/gui/toolcard.go）。分界判据：「结果是什么」归 agent，
// 「怎么显示」归 gui。改字段只动这里，改文案只动 gui。
//
// 工具名用常量导出：gui 包的 ToolPresenter 注册表用它们做 key，
// 这样 internal/gui 下搜不到任何工具名字面串。

// 工具名常量。
const (
	ToolQueryPhotosByContent = "query_photos_by_content"
	ToolQueryPhotosByTime    = "query_photos_by_time"
	ToolQueryPhotosByPeople  = "query_photos_by_people"
	ToolQueryPhotosByPlace   = "query_photos_by_place"
	ToolReadFile             = "read_file"
	ToolWriteFile            = "write_file"
	ToolEditFile             = "edit_file"
	ToolMemory               = "memory"
	ToolGenerateImage        = "generate_image"
	ToolCreateImportTask     = "create_import_task"
	ToolGetImportTask        = "get_import_task"
	ToolListImportTasks      = "list_import_tasks"
	ToolCancelImportTask     = "cancel_import_task"
	ToolRetryImportTask      = "retry_import_task"
	ToolListArtifacts        = "list_artifacts"
	ToolLoadArtifacts        = "load_artifacts"
)

// PhotoHit 是工具返回给模型看的精简照片字段；避免把整条记录和时间指针都塞进 prompt。
//
// 它同时是界面上的证据条目：检索类工具的命中直接挂在工具卡上，
// 不再有一层重复的证据投影。
//
// 注意 People 是切片，**类型不可比较**：gui 里比较证据要按 ID 逐项比。
type PhotoHit struct {
	ID         int64    `json:"id"`
	Caption    string   `json:"caption,omitempty"`
	PlaceName  string   `json:"placeName,omitempty"`
	TsStart    string   `json:"tsStart,omitempty"`
	People     []string `json:"people,omitempty"`
	OriginPath string   `json:"originPath,omitempty"`
}

// PhotoHits 把照片库记录转成给模型看的精简命中。
func PhotoHits(items []model.Photo) []PhotoHit {
	out := make([]PhotoHit, 0, len(items))
	for _, it := range items {
		hit := PhotoHit{
			ID:         it.ID,
			Caption:    it.Caption,
			PlaceName:  it.PlaceName,
			People:     it.People,
			OriginPath: it.OriginPath,
		}
		if it.TsStart != nil {
			hit.TsStart = it.TsStart.Local().Format("2006-01-02 15:04")
		}
		out = append(out, hit)
	}
	return out
}

// PhotoHitsFromResult 从工具返回的原始 JSON 里解出照片命中。
//
// 工具结果有三种形状：直接数组、包在 result 里的数组、包在 output 里的数组。
// 解码在 agent 层做：结果结构体改了，gui 侧在编译期就能看到。
func PhotoHitsFromResult(raw []byte) []PhotoHit {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		Result []PhotoHit `json:"result"`
		Output []PhotoHit `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		if items := cleanPhotoHits(wrapped.Result); len(items) > 0 {
			return items
		}
		if items := cleanPhotoHits(wrapped.Output); len(items) > 0 {
			return items
		}
	}
	var direct []PhotoHit
	if err := json.Unmarshal(raw, &direct); err == nil {
		return cleanPhotoHits(direct)
	}
	return nil
}

// cleanPhotoHits 丢掉空条目。
func cleanPhotoHits(items []PhotoHit) []PhotoHit {
	out := make([]PhotoHit, 0, len(items))
	for _, item := range items {
		if item.ID == 0 && item.OriginPath == "" && item.Caption == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// ReadFileResult 是 read_file 的返回结构。
type ReadFileResult struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Size       int64  `json:"size"`
	TotalSize  int64  `json:"total_size,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	NextOffset int64  `json:"next_offset,omitempty"`
}

// WriteFileResult 是 write_file 的返回结构。
type WriteFileResult struct {
	Path   string `json:"path"`
	FileID string `json:"fileId,omitempty"`
	Size   int64  `json:"size"`
}

// EditFileResult 是 edit_file 的返回结构。
type EditFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	Size         int64  `json:"size"`
	FileID       string `json:"fileId,omitempty"`
}

// ImportItemSummary 是导入任务里单个文件的状态。
type ImportItemSummary struct {
	ID    int64  `json:"id"`
	Path  string `json:"path"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// ImportTaskSummary 是导入任务的概览。
type ImportTaskSummary struct {
	TaskID  string `json:"taskId"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
	Message string `json:"message,omitempty"`
}

// ImportTaskDetail 是导入任务的详情。
type ImportTaskDetail struct {
	ImportTaskSummary
	SourceKind    string              `json:"sourceKind"`
	SourceRef     string              `json:"sourceRef,omitempty"`
	Skipped       int                 `json:"skipped"`
	CurrentPath   string              `json:"currentPath,omitempty"`
	Error         string              `json:"error,omitempty"`
	RecentFailure []ImportItemSummary `json:"recentFailures,omitempty"`
}
