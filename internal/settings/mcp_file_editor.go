package settings

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/mcp"
)

var (
	mcpFileDialogStyle = s.Of(
		s.Width(780), s.Padding(s.Pad(22)), s.Radius(18),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	mcpFileTextArea = s.Of(
		s.Width(s.Fill), s.Height(380), s.Padding(s.Pad(12)),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.FontSize(12), s.LineHeight(1.55),
	)
)

// SaveMCPFile 把应用内编辑器里的原始 JSON 校验后写回并触发重载。
func (m *Model) SaveMCPFile() {
	if m.mcpPath == "" {
		m.MCPFileErr.Set("MCP 配置路径未配置")
		return
	}
	if err := mcp.SaveConfigText(m.mcpPath, []byte(m.MCPFileText.Get())); err != nil {
		m.MCPFileErr.Set(err.Error())
		return
	}
	m.MCPFileErr.Set("")
	m.MCPFileOpen.Set(false)
	m.MCPErr.Set("")
	m.refreshExtensionsNow()
	ui.Current().Toast("已保存并重载 mcp.json")
}

func mcpFileDialog(m *Model) {
	ui.Dialog(m.MCPFileOpen, func(panel ui.Element) {
		panel.Style(mcpFileDialogStyle)
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text("编辑 mcp.json").Style(s.FontSize(18), s.FontWeight(s.Semibold), s.NoWrap(true))
			ui.Text("文件："+m.mcpPath).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Text("直接编辑原始 JSON。保存前会校验格式和 MCP 配置；校验失败时不会写入。").Style(mcpFormHintStyle)
			ui.TextArea(m.MCPFileText).Key("mcp-file-editor").Style(mcpFileTextArea)
			ui.Show(func() bool { return m.MCPFileErr.Get() != "" }, func() {
				ui.Text(m.MCPFileErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
				ui.Button("取消").Key("mcp-file-cancel").Label("取消编辑 mcp.json").Style(settingsTestBtn).
					OnClick(func() { m.MCPFileOpen.Set(false) })
				ui.PrimaryButton("保存并重载").Key("mcp-file-save").Label("保存并重载 mcp.json").Style(settingsSaveBtn).
					OnClick(func() { m.SaveMCPFile() })
			})
		})
	})
}
