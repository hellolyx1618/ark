package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hellolyx1618/ark/internal/domain"
)

// toolRowDetailText 按界面顺序拼出动作名之外的展示文本。
func toolRowDetailText(row toolRow) string {
	parts := make([]string, 0, 3)
	if row.Arg != "" && row.Arg != fileArgName(row.File) {
		parts = append(parts, row.Arg)
	}
	if name := fileArgName(row.File); name != "" {
		parts = append(parts, name)
	}
	if row.Outcome != "" {
		parts = append(parts, row.Outcome)
	}
	return strings.Join(parts, " · ")
}

func TestMCPToolNamePresentation(t *testing.T) {
	row := presentToolRow("mcp__github__get_me",
		`{"purpose":"查看个人信息","include":"email"}`,
		`{"output":{"login":"hellolyx1618"}}`)
	if row.Name != "MCP · github / get_me" || row.Arg != "查看个人信息" || row.Outcome != "" {
		t.Errorf("MCP 工具行 = %+v，期望只有名称与用途描述", row)
	}
	for _, name := range []string{"", "read_file", "mcp__", "mcp__github__", "mcp_github_get_me"} {
		if strings.HasPrefix(toolDisplayName(name), "MCP · ") {
			t.Errorf("%q 不应显示成 MCP 工具：%q", name, toolDisplayName(name))
		}
	}
}

func TestSummarizeTruncatedReadFile(t *testing.T) {
	raw := `{"path":"/Users/example/notes.md","content":"abc","start_line":1,"end_line":40,"total_lines":120,"size":4096,"total_size":40960,"truncated":true,"next_start_line":41}`
	row := presentToolRow(domain.ToolReadFile, `{"path":"/Users/example/notes.md"}`, raw)
	if got, want := toolRowDetailText(row), "notes.md · 已读取 L1-40 / 共 120 行 · 4.0 KB / 共 40.0 KB（已截断）"; got != want {
		t.Errorf("truncated read row = %q, want %q", got, want)
	}
}

func TestSummarizeReadFileResultShowsLineRangeAndBytes(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{
			name: "full",
			raw:  `{"path":"/x/a.go","content":"a\nb\n","start_line":1,"end_line":2,"total_lines":2,"size":4,"total_size":4}`,
			want: "已读取 L1-2 / 共 2 行 · 4 字节",
		},
		{
			name: "single line",
			raw:  `{"path":"/x/a.go","content":"abc","start_line":1,"end_line":1,"total_lines":1,"size":3,"total_size":3}`,
			want: "已读取 L1 / 共 1 行 · 3 字节",
		},
		{
			name: "middle window",
			raw:  `{"path":"/x/a.go","content":"abc","start_line":3,"end_line":5,"total_lines":10,"size":2048,"total_size":4096,"truncated":true,"next_start_line":6}`,
			want: "已读取 L3-5 / 共 10 行 · 2.0 KB / 共 4.0 KB（已截断）",
		},
		{
			name: "empty file",
			raw:  `{"path":"/x/empty.txt","content":"","size":0,"total_size":0}`,
			want: "已读取 0 行 · 0 字节",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeReadFileResult([]byte(tc.raw)); got != tc.want {
				t.Errorf("read_file 摘要 = %q，想要 %q", got, tc.want)
			}
		})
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
		name, tool, args, raw, want string
	}{
		{
			name: "read",
			tool: domain.ToolReadFile,
			args: `{"path":"/Users/example/MyArk/2026-12-21-notes.md"}`,
			raw:  `{"path":"/Users/example/MyArk/2026-12-21-notes.md","content":"abc","start_line":1,"end_line":1,"total_lines":1,"size":3,"total_size":3}`,
			want: "2026-12-21-notes.md · 已读取 L1 / 共 1 行 · 3 字节",
		},
		{
			name: "edit",
			tool: domain.ToolEditFile,
			args: `{"path":"/Users/example/MyArk/2026-12-21-notes.md"}`,
			raw:  `{"path":"/Users/example/MyArk/2026-12-21-notes.md","replacements":1,"size":8}`,
			want: "2026-12-21-notes.md · 已编辑 1 处",
		},
		{
			name: "write",
			tool: domain.ToolWriteFile,
			args: `{"path":"/Users/example/MyArk/report.md"}`,
			raw:  `{"path":"/Users/example/MyArk/report.md","size":8}`,
			want: "report.md · 已保存",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := presentToolRow(tc.tool, tc.args, tc.raw)
			if got := toolRowDetailText(row); got != tc.want {
				t.Errorf("file row = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFileSearchToolPresentation(t *testing.T) {
	for tool, want := range map[string]string{
		"list_directory": "查看目录",
		"glob":           "按文件名查找",
		"grep":           "按内容检索",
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
			if got := summarizeToolResult(domain.ToolListSkills, tc.raw); got != tc.want {
				t.Errorf("list_skills 摘要 = %q，想要 %q", got, tc.want)
			}
		})
	}
	skills, ok := parseSkillsXML(wrapped)
	if !ok || len(skills) != 2 || skills[0].Name != "weekly-report" ||
		skills[1].Description != "描述里有 <script> 标签" {
		t.Fatalf("技能清单解析结果 = %+v, ok=%v", skills, ok)
	}
	if got := summarizeToolResult(domain.ToolLoadSkill, `{"result":{"skill_name":"weekly-report","instructions":"..."}}`); got != "已加载 weekly-report" {
		t.Errorf("load_skill 摘要 = %q", got)
	}
	if got := summarizeToolResult(domain.ToolLoadSkillResource,
		`{"result":{"skill_name":"weekly-report","path":"references/template.md","content":"..."}}`); got != "已读取 references/template.md" {
		t.Errorf("load_skill_resource 摘要 = %q", got)
	}
}

func TestMCPResultSummaryStaysShort(t *testing.T) {
	// MCP 的结构化结果经 ADK 包在 {"output": ...} 里；大 map、长 URL
	// 和整数 float64 都不应摊到工具行，也不应出现 Go 的 map[...] 或科学计数法。
	raw := `{"output":{"avatar_url":"https://avatars.githubusercontent.com/u/3994437?v=4","details":{"created_at":"2013-03-28T10:03:05Z","followers":1,"following":3,"name":"flyme","owned_private_repos":0,"id":3994437},"id":3994437,"login":"flyme","name":"flyme","node_id":"MDQ6VXNlcjM5OTQ0Mzc=","public_repos":27,"type":"User"}}`
	got := summarizeToolResult("mcp_github_get_me", raw)
	if strings.Contains(got, "map[") || strings.Contains(got, "e+06") || strings.Contains(got, "http") {
		t.Fatalf("MCP 摘要不应包含原始 map、科学计数法或长 URL：%q", got)
	}
	if utf8.RuneCountInString(got) > maxResultSummaryRunes {
		t.Fatalf("MCP 摘要过长（%d 字）：%q", utf8.RuneCountInString(got), got)
	}
	if strings.Contains(got, "=") || strings.Contains(got, "个字段") {
		t.Fatalf("MCP 摘要应是一句短语，不应罗列字段：%q", got)
	}
	if want := "flyme"; got != want {
		t.Errorf("MCP 摘要 = %q，想要 %q", got, want)
	}
}

func TestGenericResultSummaryShapes(t *testing.T) {
	for _, tc := range []struct {
		name, tool, raw, want string
	}{
		{
			name: "message",
			tool: "mcp_notify",
			raw:  `{"output":{"message":"已发送通知","ok":true}}`,
			want: "已发送通知",
		},
		{
			name: "collection",
			tool: "mcp_github_list_repos",
			raw:  `{"output":{"repositories":[{"name":"ark"},{"name":"notes"}],"total_count":2}}`,
			want: "返回 2 项",
		},
		{
			name: "mcp content block",
			tool: "mcp_fetch",
			raw:  `{"output":{"content":[{"type":"text","text":"当前温度 21 度"}]}}`,
			want: "当前温度 21 度",
		},
		{
			name: "city",
			tool: "mcp_weather_current",
			raw:  `{"output":{"city":"西安","temp":21}}`,
			want: "西安",
		},
		{
			name: "json string output",
			tool: "mcp_github_get_me",
			raw:  `{"output":"{\"login\":\"flyme\",\"id\":3994437,\"avatar_url\":\"https://example.com/a\"}"}`,
			want: "flyme",
		},
		{
			name: "array of objects",
			tool: "mcp_github_list_repos",
			raw:  `{"output":[{"name":"ark","private":false},{"name":"notes","private":true}]}`,
			want: "返回 2 项",
		},
		{
			name: "array of short strings",
			tool: "mcp_list_tags",
			raw:  `{"result":["go","swift","rust","c"]}`,
			want: "返回 4 项：go、swift",
		},
		{
			name: "unknown shape",
			tool: "mcp_custom",
			raw:  `{"output":{"alpha":1,"beta":2,"gamma":3}}`,
			want: "返回 3 项结果",
		},
		{
			name: "long plain text",
			tool: "mcp_fetch",
			raw:  `{"output":"` + strings.Repeat("内容", 200) + `"}`,
			want: "内容内容内容内容内容内容内容内容内容内容内容内容内容内容内容内…",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeToolResult(tc.tool, tc.raw); got != tc.want {
				t.Errorf("结果摘要 = %q，想要 %q", got, tc.want)
			}
		})
	}
}

func TestToolRowDescriptionPriorityAndFileQuantification(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args, raw, wantArg, wantFile, wantOutcome string
	}{
		{
			name:    "time photo description",
			tool:    domain.ToolQueryPhotosByTime,
			args:    `{"purpose":"找去年夏天的照片","start":"2024-06-01T00:00:00+08:00","end":"2024-08-31T23:59:00+08:00"}`,
			raw:     `[{"id":1,"caption":"海边"}]`,
			wantArg: "找去年夏天的照片", wantOutcome: "找到 1 张照片",
		},
		{
			name:    "read file with description",
			tool:    domain.ToolReadFile,
			args:    `{"purpose":"查看笔记内容","path":"/Users/example/notes.md"}`,
			raw:     `{"path":"/Users/example/notes.md","content":"abc","start_line":1,"end_line":1,"total_lines":1,"size":3,"total_size":3}`,
			wantArg: "查看笔记内容", wantFile: "/Users/example/notes.md", wantOutcome: "已读取 L1 / 共 1 行 · 3 字节",
		},
		{
			name:    "edit file with description",
			tool:    domain.ToolEditFile,
			args:    `{"purpose":"修正两处标题","path":"/Users/example/notes.md"}`,
			raw:     `{"path":"/Users/example/notes.md","replacements":2,"size":8}`,
			wantArg: "修正两处标题", wantFile: "/Users/example/notes.md", wantOutcome: "已编辑 2 处",
		},
		{
			name:    "write file with description",
			tool:    domain.ToolWriteFile,
			args:    `{"purpose":"写入周报","path":"/Users/example/report.md"}`,
			raw:     `{"path":"/Users/example/report.md","size":8}`,
			wantArg: "写入周报", wantFile: "/Users/example/report.md", wantOutcome: "已保存",
		},
		{
			name:    "unknown tool with description",
			tool:    "custom_tool",
			args:    `{"purpose":"同步数据"}`,
			raw:     `{"output":{"message":"完成"}}`,
			wantArg: "同步数据", wantOutcome: "完成",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := presentToolRow(tc.tool, tc.args, tc.raw)
			if row.Arg != tc.wantArg || row.File != tc.wantFile || row.Outcome != tc.wantOutcome {
				t.Errorf("工具行 = %+v，want Arg=%q File=%q Outcome=%q", row, tc.wantArg, tc.wantFile, tc.wantOutcome)
			}
		})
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
