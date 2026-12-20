package chat

import (
	"strings"
	"testing"
)

func TestSummarizeTruncatedReadFile(t *testing.T) {
	raw := []byte(`{"path":"/Users/flyme/notes.md","content":"abc","size":40960,"total_size":1048576,"truncated":true,"next_offset":40960}`)
	got := summarizeReadFileResult(raw)
	for _, want := range []string{"已读取", "notes.md", "已截断", "40.0 KB", "1.0 MB"} {
		if !strings.Contains(got, want) {
			t.Errorf("truncated read summary = %q, want %q", got, want)
		}
	}
}

func TestPlacePhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_place"); got != "按地点找照片" {
		t.Errorf("query_photos_by_place 展示名 = %q，想要 %q", got, "按地点找照片")
	}
	if got := summarizeToolResult("query_photos_by_place", `[{"id":1,"caption":"西安"}]`); got != "找到 1 张照片" {
		t.Errorf("query_photos_by_place 结果摘要 = %q", got)
	}
}

func TestPeoplePhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_people"); got != "按人物找照片" {
		t.Errorf("query_photos_by_people 展示名 = %q，想要 %q", got, "按人物找照片")
	}
	// 旧会话历史里存过 query_people，展示兼容别直接露内部名。
	if got := toolDisplayName("query_people"); got != "查询人物" {
		t.Errorf("旧 query_people 展示名 = %q，想要 %q", got, "查询人物")
	}
}

func TestTimelinePhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_time"); got != "按时间查照片" {
		t.Errorf("query_photos_by_time 展示名 = %q，想要 %q", got, "按时间查照片")
	}
	if got := summarizeToolResult("query_photos_by_time", `[{"id":1,"caption":"早晨"}]`); got != "找到 1 张照片" {
		t.Errorf("query_photos_by_time 结果摘要 = %q", got)
	}
	// 旧会话历史里存过的名字，只为展示兼容。
	if got := toolDisplayName("query_timeline"); got != "按时间查照片" {
		t.Errorf("旧 query_timeline 展示名 = %q，想要 %q", got, "按时间查照片")
	}
}

func TestContentPhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_content"); got != "照片检索" {
		t.Errorf("query_photos_by_content 展示名 = %q，想要 %q", got, "照片检索")
	}
	if got := summarizeToolResult("query_photos_by_content", `[{"id":1,"caption":"海边"}]`); got != "找到 1 张照片" {
		t.Errorf("query_photos_by_content 结果摘要 = %q", got)
	}
	if got := toolDisplayName("search_photos"); got != "照片检索" {
		t.Errorf("旧 search_photos 展示名 = %q，想要 %q", got, "照片检索")
	}
}
