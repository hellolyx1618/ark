package chat

import (
	"encoding/json"
	"strings"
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

func TestFileSearchToolPresentation(t *testing.T) {
	for tool, want := range map[string]string{
		"list_directory": "查看目录",
		"glob":     "按文件名查找",
		"grep":     "按内容检索",
	} {
		if got := toolDisplayName(tool); got != want {
			t.Errorf("%s 展示名 = %q，期望 %q", tool, got, want)
		}
	}
	for _, tc := range []struct {
		name, tool, raw, want string
	}{
		{"list", "list_directory", `{"path":"/x/docs","entries":[{"name":"a","path":"/x/docs/a","is_dir":false},{"name":"sub","path":"/x/docs/sub","is_dir":true}],"count":2}`, "2 项 · 1 个目录"},
		{"list truncated", "list_directory", `{"path":"/x/docs","entries":[],"count":200,"truncated":true}`, "200 项（已截断）"},
		{"glob", "glob", `{"path":"/x","pattern":"*.md","paths":["/x/a.md"],"count":1}`, "找到 1 个文件"},
		{"glob empty", "glob", `{"path":"/x","pattern":"*.md","paths":[],"count":0}`, "找到 0 个文件"},
		{"grep", "grep", `{"path":"/x","pattern":"TODO","matches":[],"count":3,"files_searched":5}`, "3 处匹配"},
		{"grep empty", "grep", `{"path":"/x","pattern":"TODO","matches":[],"count":0,"files_searched":5}`, "没有匹配"},
		{"grep truncated", "grep", `{"path":"/x","pattern":"TODO","matches":[],"count":50,"files_searched":5,"truncated":true}`, "50 处匹配（结果已截断）"},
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
}

func TestTimelinePhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_time"); got != "按时间查照片" {
		t.Errorf("query_photos_by_time 展示名 = %q，想要 %q", got, "按时间查照片")
	}
	if got := summarizeToolResult("query_photos_by_time", `[{"id":1,"caption":"早晨"}]`); got != "找到 1 张照片" {
		t.Errorf("query_photos_by_time 结果摘要 = %q", got)
	}
}

func TestContentPhotoToolPresentation(t *testing.T) {
	if got := toolDisplayName("query_photos_by_content"); got != "照片语义检索" {
		t.Errorf("query_photos_by_content 展示名 = %q，想要 %q", got, "照片语义检索")
	}
	if got := summarizeToolResult("query_photos_by_content", `[{"id":1,"caption":"海边"}]`); got != "找到 1 张照片" {
		t.Errorf("query_photos_by_content 结果摘要 = %q", got)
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

func TestProvenanceDoesNotPolluteResultSummary(t *testing.T) {
	raw := `{"artifacts":[{"name":"a.md","versions":[1]}],"_provenance":{"source":"tool","tool":"list_artifacts","trust":"untrusted"}}`
	got := summarizeToolResult("list_artifacts", raw)
	if got == "" {
		t.Fatal("来源标注不应让结果摘要变空")
	}
	if strings.Contains(got, "_provenance") || strings.Contains(got, "untrusted") {
		t.Errorf("宿主来源标注不应出现在工具行摘要：%q", got)
	}
}

func TestSkillToolPresentation(t *testing.T) {
	xmlResult := `<available_skills>
<skill>
<name>
weekly-report
</name>
<description>
整理周报。当用户要求总结本周工作时使用
</description>
</skill>
<skill>
<name>
escape
</name>
<description>
描述里有 &lt;script&gt; 标签
</description>
</skill>
</available_skills>`
	wrapped, err := json.Marshal(map[string]string{"result": xmlResult})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"wrapped XML", string(wrapped), "2 个技能"},
		{"plain XML", xmlResult, "2 个技能"},
		{"empty", `{"result":"<available_skills></available_skills>"}`, "没有可用技能"},
		{"error", `{"error":{"message":"扫描失败"}}`, "错误：扫描失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeToolResult("list_skills", tc.raw); got != tc.want {
				t.Errorf("list_skills 摘要 = %q，想要 %q", got, tc.want)
			}
		})
	}
	skills, ok := parseSkillsXML(wrapped)
	if !ok || len(skills) != 2 || skills[0].Name != "weekly-report" ||
		skills[1].Description != "描述里有 <script> 标签" {
		t.Fatalf("技能清单解析结果 = %+v, ok=%v", skills, ok)
	}
	if got := summarizeToolResult("load_skill", `{"result":{"skill_name":"weekly-report","instructions":"..."}}`); got != "已加载 weekly-report" {
		t.Errorf("load_skill 摘要 = %q", got)
	}
	if got := summarizeToolResult("load_skill_resource",
		`{"result":{"skill_name":"weekly-report","path":"references/template.md","content":"..."}}`); got != "已读取 references/template.md" {
		t.Errorf("load_skill_resource 摘要 = %q", got)
	}
}

func TestRunCommandPresentation(t *testing.T) {
	if got := toolDisplayName("run_command"); got != "运行命令" {
		t.Fatalf("run_command 展示名 = %q，想要 %q", got, "运行命令")
	}
	for _, tc := range []struct {
		name, raw, want string
	}{
		{
			name: "success",
			raw:  `{"cwd":"/tmp/work","exit_code":0,"stdout":"ok","stdout_bytes":2,"stderr_bytes":0,"duration_ms":4}`,
			want: "退出码 0",
		},
		{
			name: "nonzero exit",
			raw:  `{"cwd":"/tmp/work","exit_code":2,"stderr":"bad","stdout_bytes":0,"stderr_bytes":3,"duration_ms":4}`,
			want: "退出码 2",
		},
		{
			name: "timeout",
			raw:  `{"cwd":"/tmp/work","exit_code":-1,"stdout_bytes":0,"stderr_bytes":0,"timed_out":true,"duration_ms":120004}`,
			want: "运行超时",
		},
		{
			name: "truncated",
			raw:  `{"cwd":"/tmp/work","exit_code":0,"stdout":"…省略…","stdout_bytes":40000,"stderr_bytes":0,"stdout_truncated":true,"duration_ms":4}`,
			want: "退出码 0 · 输出已截断",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeToolResult("run_command", tc.raw); got != tc.want {
				t.Fatalf("run_command 结果摘要 = %q，想要 %q", got, tc.want)
			}
		})
	}
}
