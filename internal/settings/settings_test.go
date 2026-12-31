package settings

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/skill"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestLocalDownloadJobForModelPrefersDownloading(t *testing.T) {
	jobs := map[string]service.LocalDownloadJob{
		"old": {JobID: "old", ModelID: "Qwen3-VL-4B-Instruct-4bit", Status: service.DownloadCancelled},
		"new": {JobID: "new", ModelID: "Qwen3-VL-4B-Instruct-4bit", Status: "downloading"},
	}
	got, ok := downloadJobForModel(jobs, "Qwen3-VL-4B-Instruct-4bit")
	if !ok || got.JobID != "new" {
		t.Fatalf("当前下载任务 = %+v, ok=%v", got, ok)
	}
}

func TestLocalMemoryUsage(t *testing.T) {
	const mb = 1024 * 1024
	cases := []struct {
		stats sidecar.MemoryStats
		want  float64
	}{
		{stats: sidecar.MemoryStats{}, want: 0},
		{stats: sidecar.MemoryStats{RSSBytes: 128 * mb, PeakBytes: 256 * mb}, want: 0.5},
		{stats: sidecar.MemoryStats{RSSBytes: 300 * mb, PeakBytes: 256 * mb}, want: 1},
	}
	for _, tc := range cases {
		if got := memoryUsage(tc.stats); got != tc.want {
			t.Errorf("memoryUsage(%+v) = %v, want %v", tc.stats, got, tc.want)
		}
	}
}

// TestMCPToolRowsSameWidthAcrossCards 确保 OAuth 卡片多出“重新授权”按钮时，
// 工具列表仍与普通卡片等宽。
func TestMCPToolRowsSameWidthAcrossCards(t *testing.T) {
	tool := mcp.ToolView{RawName: "echo", ExposedName: "mcp_echo_echo", Enabled: true}
	m := NewModel(Deps{Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.MCP.Set([]mcp.ServerView{
		{ID: "echo", Enabled: true, Status: mcp.StatusConnected, Tools: []mcp.ToolView{tool}},
		{ID: "github", Enabled: true, OAuth: true, Status: mcp.StatusConnected, Tools: []mcp.ToolView{tool}},
	})
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	defer tt.Close()
	tt.Frame()

	a, ok := tt.Find("MCP 工具 echo echo")
	if !ok {
		t.Fatal("找不到 echo 的工具行")
	}
	b, ok := tt.Find("MCP 工具 github echo")
	if !ok {
		t.Fatal("找不到 github 的工具行")
	}
	if a.W != b.W || a.X != b.X {
		t.Errorf("工具行宽度/起点不一致：echo=%v，github=%v", a, b)
	}
	uitest.CheckClean(t, tt)
}

// TestMCPToolListCollapsesWhenTooMany 验证工具过多的服务默认折叠工具列表，
// 点击标题可展开并再次收起，工具较少的服务保持直接展示。
func TestMCPToolListCollapsesWhenTooMany(t *testing.T) {
	many := make([]mcp.ToolView, 0, 12)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("tool_%02d", i)
		many = append(many, mcp.ToolView{RawName: name, ExposedName: "mcp_github_" + name, Enabled: i < 3})
	}
	few := []mcp.ToolView{{RawName: "echo", ExposedName: "mcp_echo_echo", Enabled: true}}
	m := NewModel(Deps{Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.MCP.Set([]mcp.ServerView{
		{ID: "github", Enabled: true, Status: mcp.StatusConnected, Tools: many},
		{ID: "echo", Enabled: true, Status: mcp.StatusConnected, Tools: few},
	})
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("MCP 工具 echo echo"); !ok {
		t.Fatal("工具较少的服务应直接展示工具行")
	}
	if _, ok := tt.Find("MCP 工具 github tool_00"); ok {
		t.Fatal("工具过多的服务默认应折叠工具列表")
	}
	if !tt.HasText("12 个工具 · 3 个启用") {
		t.Errorf("折叠时仍应显示工具统计，当前文本：%v", tt.Texts())
	}
	if err := tt.Click("展开或收起 MCP 工具列表 github"); err != nil {
		t.Fatalf("展开 MCP 工具列表：%v", err)
	}
	if _, ok := tt.Find("MCP 工具 github tool_00"); !ok {
		t.Fatal("展开后应显示工具行")
	}
	if !tt.HasExactText("收起") {
		t.Error("展开后操作文案应变为「收起」")
	}
	if err := tt.Click("展开或收起 MCP 工具列表 github"); err != nil {
		t.Fatalf("收起 MCP 工具列表：%v", err)
	}
	if _, ok := tt.Find("MCP 工具 github tool_00"); ok {
		t.Fatal("再次点击标题应收起工具列表")
	}
	uitest.CheckClean(t, tt)
}

// TestRescanExtensionsShowsBusyState 验证“刷新状态”点击后按钮进入进行中状态，
// 后台完成后恢复并给出 Toast 提示。
func TestRescanExtensionsShowsBusyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	m := NewModel(Deps{MCP: mcp.NewManager(path, testGuard(t)), Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	var sawBusy bool
	tt := ui.NewTester(func() {
		ui.Watch(func() bool { return m.ExtRefreshing.Get() }, func(v, _ bool) {
			if v {
				sawBusy = true
			}
		})
		View(m)
	}, 1100, 760)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("刷新状态"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return !m.ExtRefreshing.Peek() })
	if !sawBusy {
		t.Error("点击刷新后应进入进行中状态")
	}
	if !tt.HasText("状态已刷新") {
		t.Error("刷新完成应给出 Toast 提示")
	}
	uitest.CheckClean(t, tt)
}

// TestExtensionScrollbarAtWindowRightEdge 验证扩展页滚动区铺到窗口最右侧，
// 使滚动条贴窗口右边缘，而卡片内容仍留有避让间距。
func TestExtensionScrollbarAtWindowRightEdge(t *testing.T) {
	const windowWidth = 1180
	m := NewModel(Deps{Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	tt := ui.NewTester(func() { View(m) }, windowWidth, 760)
	defer tt.Close()
	tt.Frame()

	r, ok := tt.Find("扩展滚动区")
	if !ok {
		t.Fatal("找不到扩展滚动区")
	}
	if right := r.X + r.W; right < windowWidth-1 || right > windowWidth+1 {
		t.Errorf("扩展滚动区右边缘 = %v，应贴窗口右边缘 %v", right, windowWidth)
	}
	if btn, ok := tt.Find("添加 MCP 服务"); ok {
		if right, want := btn.X+btn.W, float32(windowWidth-48); right > want+0.1 || right < want-0.1 {
			t.Errorf("工具栏右侧按钮右边缘 = %v，期望与卡片右边缘 %v 对齐", right, want)
		}
	}
	uitest.CheckClean(t, tt)
}

// TestExtensionToolbarAlignsWithCard 验证顶部按钮与卡片/统计提示右边缘对齐。
func TestExtensionToolbarAlignsWithCard(t *testing.T) {
	tool := mcp.ToolView{RawName: "echo", ExposedName: "mcp_echo_echo", Enabled: true,
		Description: "Add a comment and/or a reaction to an issue comment in a GitHub repository. Use this tool with pull requests as well (in this case pass pull request number..."}
	m := NewModel(Deps{Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.MCP.Set([]mcp.ServerView{
		{ID: "echo", Name: "显示 MCP", Enabled: true, Status: mcp.StatusConnected, Tools: []mcp.ToolView{tool}},
	})
	tt := ui.NewTester(func() { View(m) }, 1180, 760)
	defer tt.Close()
	tt.Frame()

	btn, ok := tt.Find("添加 MCP 服务")
	if !ok {
		t.Fatal("找不到添加 MCP 服务按钮")
	}
	hint, ok := tt.Find("修改在下一轮对话生效")
	if !ok {
		t.Fatal("找不到统计提示")
	}
	row, ok := tt.Find("MCP 工具 echo echo")
	if !ok {
		t.Fatal("找不到工具行")
	}
	if diff := (btn.X + btn.W) - (hint.X + hint.W); diff > 0.1 || diff < -0.1 {
		t.Errorf("工具栏按钮右边缘 %v 与统计提示右边缘 %v 未对齐（差 %v）", btn.X+btn.W, hint.X+hint.W, diff)
	}
	// 卡片内容相对边框正常内缩：边框 1 + 内边距 16。
	if diff := (btn.X + btn.W) - (row.X + row.W); diff > 17.1 || diff < 16.9 {
		t.Errorf("工具行应比卡片右边缘内缩 17px，实际差 %v", diff)
	}
	uitest.CheckClean(t, tt)
}

// TestSkillCardShowsDependencyDetails 验证依赖全部可用与缺少依赖时
// 卡片都逐个列出依赖项及状态，而不是只给一行汇总。
func TestSkillCardShowsDependencyDetails(t *testing.T) {
	m := NewModel(Deps{Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(0)
	m.Skills.Set([]skill.View{
		{
			Name: "weekly-report", Description: "整理周报", Enabled: true, Valid: true, Available: true,
			Requirements: []skill.Requirement{
				{Token: "read_file", OK: true},
				{Token: "write_file", OK: true},
				{Token: "mcp:github", OK: true},
			},
		},
		{
			Name: "daily-brief", Description: "晨间简报", Enabled: true, Valid: true, Available: false,
			Requirements: []skill.Requirement{
				{Token: "bash", OK: true},
				{Token: "mcp:mail", OK: false},
			},
		},
	})
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	defer tt.Close()
	tt.Frame()

	for _, want := range []string{
		"依赖 3 项 · 全部可用",
		"read_file · 可用",
		"write_file · 可用",
		"github · 已连接",
		"依赖 2 项 · 缺少 1 项",
		"bash · 可用",
		"mail · 未连接",
	} {
		if !tt.HasText(want) {
			t.Errorf("缺少依赖明细文本 %q，当前文本：%v", want, tt.Texts())
		}
	}
	if err := tt.Click("read_file · 可用"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("")
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("技能卡片文本应支持全选和复制")
	}
	copied := tt.Clipboard()
	for _, want := range []string{"weekly-report", "整理周报", "依赖 3 项 · 全部可用", "github · 已连接"} {
		if !strings.Contains(copied, want) {
			t.Errorf("复制内容缺少 %q：%q", want, copied)
		}
	}
	if err := tt.Click("mail · 未连接"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("")
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("缺少依赖的技能卡片文本也应支持全选和复制")
	}
	copied = tt.Clipboard()
	for _, want := range []string{"daily-brief", "晨间简报", "依赖 2 项 · 缺少 1 项", "bash · 可用", "mail · 未连接"} {
		if !strings.Contains(copied, want) {
			t.Errorf("复制内容缺少 %q：%q", want, copied)
		}
	}
	uitest.CheckClean(t, tt)
}
