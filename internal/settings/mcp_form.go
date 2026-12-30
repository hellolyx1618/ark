package settings

import (
	"context"
	"fmt"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/uikit"
)

var (
	mcpFormLabelStyle  = uikit.LabelText
	mcpFormHintStyle   = uikit.HintText
	mcpFormInput       = s.Of(settingsInput, s.Height(38), s.Padding(s.Pad(8, 10)), s.FontSize(13))
	mcpFormTextArea    = s.Of(settingsInput, s.Height(78), s.Padding(s.Pad(9, 10)), s.FontSize(13), s.LineHeight(1.5))
	mcpFormDialogStyle = s.Of(uikit.DialogCard, s.Width(620))
)

// OpenAddMCPDialog 打开新增 MCP 服务表单。
func (m *Model) OpenAddMCPDialog() {
	if m.mcp == nil {
		m.MCPErr.Set("未接入 MCP 服务")
		return
	}
	m.openMCPDialog("", mcp.ServerSpec{Transport: "stdio"})
}

// OpenEditMCPDialog 用现有配置回填编辑表单。
func (m *Model) OpenEditMCPDialog(id string) {
	if m.mcp == nil {
		m.MCPErr.Set("未接入 MCP 服务")
		return
	}
	spec, ok := m.mcp.ServerConfig(id)
	if !ok {
		m.MCPErr.Set("未找到 MCP 服务 " + id)
		return
	}
	m.openMCPDialog(id, spec)
}

func (m *Model) openMCPDialog(editID string, spec mcp.ServerSpec) {
	m.MCPFormEditID.Set(editID)
	m.MCPFormID.Set(editID)
	m.MCPFormName.Set(spec.Name)
	transport := 0
	if spec.Transport == "http" {
		transport = 1
	}
	m.MCPFormTransport.Set(transport)
	m.MCPFormCommand.Set(spec.Command)
	m.MCPFormArgs.Set(strings.Join(spec.Args, "\n"))
	m.MCPFormEnv.Set(formatKeyValues(spec.Env, "="))
	m.MCPFormURL.Set(spec.URL)
	m.MCPFormHeaders.Set(formatKeyValues(spec.Headers, ": "))
	m.MCPFormOAuth.Set(spec.IsOAuthEnabled())
	if spec.Auth != nil {
		m.MCPFormClientID.Set(spec.Auth.ClientID)
		m.MCPFormClientSecret.Set(spec.Auth.ClientSecret)
		m.MCPFormRedirectURI.Set(spec.Auth.RedirectURI)
	} else {
		m.MCPFormClientID.Set("")
		m.MCPFormClientSecret.Set("")
		m.MCPFormRedirectURI.Set("")
	}
	enabled := true
	if spec.Enabled != nil {
		enabled = *spec.Enabled
	}
	m.MCPFormEnabled.Set(enabled)
	m.MCPFormErr.Set("")
	m.MCPDialogOpen.Set(true)
}

func formatKeyValues(values map[string]string, sep string) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+sep+values[key])
	}
	return strings.Join(lines, "\n")
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func parseMCPArgs(text string) []string {
	lines := splitLines(text)
	if len(lines) == 0 {
		return nil
	}
	return lines
}

func parseMCPKeyValues(text, sep, label string) (map[string]string, error) {
	lines := splitLines(text)
	if len(lines) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, sep)
		if !ok {
			return nil, fmt.Errorf("%s 格式应为 %s（遇到 %q）", label, label, line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" {
			return nil, fmt.Errorf("%s 的键不能为空", label)
		}
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("%s 中的 %q 重复", label, key)
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// SaveMCPForm 校验保存 MCP 服务表单。新增成功后更新 mcp.json 并触发连接。
func (m *Model) SaveMCPForm() {
	if m.mcp == nil {
		m.MCPFormErr.Set("未接入 MCP 服务")
		return
	}
	editID := m.MCPFormEditID.Get()
	id := strings.TrimSpace(m.MCPFormID.Get())
	if editID != "" {
		id = editID
	}
	transport := "stdio"
	if m.MCPFormTransport.Get() == 1 {
		transport = "http"
	}
	enabled := m.MCPFormEnabled.Get()
	spec := mcp.ServerSpec{
		Name:      strings.TrimSpace(m.MCPFormName.Get()),
		Transport: transport,
		Enabled:   &enabled,
	}
	if transport == "stdio" {
		spec.Command = strings.TrimSpace(m.MCPFormCommand.Get())
		spec.Args = parseMCPArgs(m.MCPFormArgs.Get())
		env, err := parseMCPKeyValues(m.MCPFormEnv.Get(), "=", "环境变量（KEY=value）")
		if err != nil {
			m.MCPFormErr.Set(err.Error())
			return
		}
		spec.Env = env
	} else {
		spec.URL = strings.TrimSpace(m.MCPFormURL.Get())
		headers, err := parseMCPKeyValues(m.MCPFormHeaders.Get(), ":", "请求头（Header: value）")
		if err != nil {
			m.MCPFormErr.Set(err.Error())
			return
		}
		spec.Headers = headers
		if m.MCPFormOAuth.Get() {
			spec.Auth = &mcp.AuthSpec{
				ClientID:     strings.TrimSpace(m.MCPFormClientID.Get()),
				ClientSecret: strings.TrimSpace(m.MCPFormClientSecret.Get()),
				RedirectURI:  strings.TrimSpace(m.MCPFormRedirectURI.Get()),
			}
		}
	}
	if err := m.mcp.SaveServer(context.Background(), id, spec, editID == ""); err != nil {
		m.MCPFormErr.Set(err.Error())
		return
	}
	m.MCPFormErr.Set("")
	m.MCPDialogOpen.Set(false)
	m.MCPErr.Set("")
	m.refreshExtensionsNow()
	if editID == "" {
		ui.Current().Toast("已添加 MCP 服务")
	} else {
		ui.Current().Toast("已保存 MCP 服务")
	}
}

func mcpFormDialog(m *Model) {
	ui.Dialog(m.MCPDialogOpen, func(panel ui.Element) {
		panel.Style(mcpFormDialogStyle)
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text(func() string {
				if m.MCPFormEditID.Get() == "" {
					return "添加 MCP 服务"
				}
				return "编辑 MCP 服务"
			}).Style(s.FontSize(18), s.FontWeight(s.Semibold))

			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					ui.Text("Server ID").Style(mcpFormLabelStyle)
					ui.TextInput(m.MCPFormID).Placeholder("例如 echo（小写字母/数字/下划线）").Disabled(func() bool { return m.MCPFormEditID.Get() != "" }).Style(mcpFormInput)
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					ui.Text("显示名（可选）").Style(mcpFormLabelStyle)
					ui.TextInput(m.MCPFormName).Placeholder("例如 我的笔记").Style(mcpFormInput)
				})
			})

			ui.Column().Style(s.Gap(5)).Children(func() {
				ui.Text("连接方式").Style(mcpFormLabelStyle)
				ui.Segmented(m.MCPFormTransport, "stdio", "HTTP").Label("MCP 连接方式")
			})

			ui.Show(func() bool { return m.MCPFormTransport.Get() == 0 }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Column().Style(s.Gap(5)).Children(func() {
						ui.Text("启动命令").Style(mcpFormLabelStyle)
						ui.TextInput(m.MCPFormCommand).Placeholder("例如 npx 或 /abs/path/to/server").Style(mcpFormInput)
					})
					ui.Column().Style(s.Gap(5)).Children(func() {
						ui.Text("参数（每行一个）").Style(mcpFormLabelStyle)
						ui.TextArea(m.MCPFormArgs).Placeholder("每行一个参数，例如：\n-y\n@modelcontextprotocol/server-everything").Style(mcpFormTextArea)
					})
					ui.Column().Style(s.Gap(5)).Children(func() {
						ui.Text("环境变量（每行一个 KEY=value）").Style(mcpFormLabelStyle)
						ui.TextArea(m.MCPFormEnv).Placeholder("API_KEY=${env:MY_API_KEY}").Style(mcpFormTextArea)
					})
				})
			})
			ui.Show(func() bool { return m.MCPFormTransport.Get() == 1 }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Column().Style(s.Gap(5)).Children(func() {
						ui.Text("服务地址").Style(mcpFormLabelStyle)
						ui.TextInput(m.MCPFormURL).Placeholder("https://example.com/mcp").Style(mcpFormInput)
					})
					ui.Column().Style(s.Gap(5)).Children(func() {
						ui.Text("请求头（每行一个 Header: value）").Style(mcpFormLabelStyle)
						ui.TextArea(m.MCPFormHeaders).Placeholder("Authorization: Bearer ${env:MY_TOKEN}").Style(mcpFormTextArea)
						ui.Text("API Key / PAT 写在这里，支持 ${env:变量名} 或明文。").Style(mcpFormHintStyle)
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10),
						s.Padding(s.Pad(10, 12)), s.Radius(10), s.Background(uikit.SubtleBg)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("OAuth 浏览器授权").Style(mcpFormLabelStyle)
							ui.Text("保存后在服务卡片点“授权登录”。").Style(mcpFormHintStyle)
						})
						extensionSwitch(m.MCPFormOAuth, "mcp-form-oauth", "启用 OAuth 授权", nil)
					})
					ui.Show(func() bool { return m.MCPFormOAuth.Get() }, func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(s.Pad(10, 12)),
							s.Radius(10), s.Background(uikit.SubtleBg)).Children(func() {
							ui.Text("客户端凭据（可选，留空自动注册）").Style(mcpFormLabelStyle)
							ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
									ui.Text("Client ID").Style(mcpFormLabelStyle)
									ui.TextInput(m.MCPFormClientID).Placeholder("OAuth App 的 Client ID").Style(mcpFormInput)
								})
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
									ui.Text("Client Secret（可选）").Style(mcpFormLabelStyle)
									ui.TextInput(m.MCPFormClientSecret).Placeholder("保密客户端填写").Password(true).Style(mcpFormInput)
								})
							})
							ui.Column().Style(s.Gap(5)).Children(func() {
								ui.Text("固定回调地址（可选）").Style(mcpFormLabelStyle)
								ui.TextInput(m.MCPFormRedirectURI).Placeholder("http://127.0.0.1:39271/callback").Style(mcpFormInput)
							})
						})
					})
				})
			})

			ui.Show(func() bool { return m.MCPFormErr.Get() != "" }, func() {
				ui.Text(m.MCPFormErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text("立即连接").Style(mcpFormLabelStyle)
					extensionSwitch(m.MCPFormEnabled, "mcp-form-enabled", "启用 MCP 服务", nil)
				})
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
				ui.Button("编辑 mcp.json").Key("mcp-form-open-file").Label("编辑 mcp.json").Style(settingsQuietBtn).
					OnClick(func() { m.OpenMCPFile() })
				ui.Button("取消").Key("mcp-form-cancel").Label("取消编辑 MCP 服务").Style(settingsTestBtn).
					OnClick(func() { m.MCPDialogOpen.Set(false) })
				ui.PrimaryButton("保存").Key("mcp-form-save").Label("保存 MCP 服务").Style(settingsSaveBtn).
					OnClick(func() { m.SaveMCPForm() })
			})
		})
	})
}
