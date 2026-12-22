package chat

import (
	"testing"
)

func TestSummarizeTruncatedReadFile(t *testing.T) {
	raw := []byte(`{"path":"/Users/example/notes.md","content":"abc","size":40960,"total_size":1048576,"truncated":true,"next_offset":40960}`)
	if got, want := summarizeReadFileResult(raw), "notes.md · 已读取 40.0 KB / 共 1.0 MB（已截断）"; got != want {
		t.Errorf("truncated read summary = %q, want %q", got, want)
	}
}

func TestSummarizeStructuredToolError(t *testing.T) {
	raw := []byte(`{"error":{"code":"invalid_argument","retryable":false,"message":"参数不合法","hint":"修正参数后再试"}}`)
	if got, want := summarizeReadFileResult(raw), "错误：参数不合法；修正参数后再试"; got != want {
		t.Errorf("structured error summary = %q, want %q", got, want)
	}
}

func TestFileToolResultsShowFileNameThenOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, tool, raw, want string
	}{
		{
			name: "read",
			tool: "read_file",
			raw:  `{"path":"/Users/example/MyArk/2026-12-21-notes.md","content":"abc","size":3}`,
			want: "2026-12-21-notes.md · 已读取 3 字符",
		},
		{
			name: "edit",
			tool: "edit_file",
			raw:  `{"path":"/Users/example/MyArk/2026-12-21-notes.md","replacements":1,"size":8}`,
			want: "2026-12-21-notes.md · 已编辑 1 处",
		},
		{
			name: "write",
			tool: "write_file",
			raw:  `{"path":"/Users/example/MyArk/report.md","size":8}`,
			want: "report.md · 已保存",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeToolResult(tc.tool, tc.raw); got != tc.want {
				t.Errorf("result summary = %q, want %q", got, tc.want)
			}
		})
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

func TestLegacyPhotoToolResultSummary(t *testing.T) {
	// 旧会话保存的是 search_photos。它必须走照片摘要，不能落到
	// summarizeResult 把 map[caption:...] 整段塞进工具行。
	raw := `{"result":[{"id":2,"caption":"一对新人在庭院里","tsStart":"2026-12-10 03:25","people":["人物 A"],"originPath":"/photos/2.jpg"}]}`
	for _, name := range []string{"search_photos", "query_timeline", "query_people"} {
		if got := summarizeToolResult(name, raw); got != "找到 1 张照片" {
			t.Fatalf("旧照片工具 %s 的结果摘要 = %q，想要 %q", name, got, "找到 1 张照片")
		}
	}
	if got := summarizeToolResult("search_photos", `{"result":[]}`); got != "没有找到照片" {
		t.Fatalf("空照片结果摘要 = %q", got)
	}
	if got := summarizeToolResult("search_photos", `{"result":[{"id":"不是数字"}]}`); got != "已完成照片检索" {
		t.Fatalf("无法解析的照片结果应使用固定短文案，实际 %q", got)
	}
}
