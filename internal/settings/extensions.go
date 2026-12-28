package settings

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/skill"
)

func sameDeep[T any](a, b T) bool {
	return reflect.DeepEqual(a, b)
}

func (m *Model) SetExtensionPaths(mcpPath, skillsDir string) {
	m.mcpPath = mcpPath
	m.skillsDir = skillsDir
}

// OpenSkillsDir 在系统文件管理器中打开技能目录；目录不存在时先创建。
func (m *Model) OpenSkillsDir() {
	if m.skillsDir == "" {
		m.SkillsErr.Set("技能目录未配置")
		return
	}
	if err := os.MkdirAll(m.skillsDir, 0o755); err != nil {
		m.SkillsErr.Set("创建技能目录失败：" + err.Error())
		return
	}
	if err := openLocalPath(m.skillsDir); err != nil {
		m.SkillsErr.Set("打开技能目录失败：" + err.Error())
	}
}

// OpenMCPFile 在应用内打开 mcp.json 编辑器；文件不存在时先创建空配置。
func (m *Model) OpenMCPFile() {
	if m.mcpPath == "" {
		m.MCPErr.Set("MCP 配置路径未配置")
		return
	}
	if _, err := os.Stat(m.mcpPath); errors.Is(err, os.ErrNotExist) {
		cfg := &mcp.Config{Version: 1, Servers: map[string]mcp.ServerSpec{}}
		if err := mcp.SaveConfig(m.mcpPath, cfg); err != nil {
			m.MCPErr.Set("创建 mcp.json 失败：" + err.Error())
			return
		}
	} else if err != nil {
		m.MCPErr.Set("读取 mcp.json 失败：" + err.Error())
		return
	}
	data, err := os.ReadFile(m.mcpPath)
	if err != nil {
		m.MCPErr.Set("读取 mcp.json 失败：" + err.Error())
		return
	}
	m.MCPFileText.Set(string(data))
	m.MCPFileErr.Set("")
	m.MCPFormErr.Set("")
	m.MCPDialogOpen.Set(false)
	m.MCPFileOpen.Set(true)
}

func openLocalPath(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func pickSkillFolder() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "添加技能",
		Message:     "选择包含 SKILL.md 的技能文件夹",
		ButtonLabel: "添加",
		Directory:   true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// AddSkill 弹出文件夹选择框并把选中的技能安装到技能目录。
func (m *Model) AddSkill() {
	if m.skills == nil {
		m.SkillsErr.Set("未接入技能服务")
		return
	}
	pick := m.PickSkillFolder
	if pick == nil {
		pick = pickSkillFolder
	}
	c := ui.Current()
	go func() {
		src, err := pick()
		if err != nil {
			c.Post(func() {
				m.SkillsErr.Set("选择技能文件夹失败：" + err.Error())
			})
			return
		}
		if src == "" {
			return
		}
		installErr := m.skills.Install(context.Background(), src)
		c.Post(func() {
			if installErr != nil {
				m.SkillsErr.Set(installErr.Error())
				return
			}
			m.SkillsErr.Set("")
			m.refreshExtensionsNow()
			c.Toast("已添加技能")
		})
	}()
}

// startExtensionsRefresh 在技能/MCP 页面渲染时启动后台刷新；离开页面时由
// ui.OnCleanup 停止。
func (m *Model) startExtensionsRefresh() {
	if m.skills == nil && m.mcp == nil {
		return
	}
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	go func() {
		m.refreshExtensions(c)
		ticker := time.NewTicker(extensionsRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				m.refreshExtensions(c)
			}
		}
	}()
}

// refreshExtensions 在后台轮询 MCP 状态和技能列表；调用方负责把结果 Post 回 UI。
func (m *Model) refreshExtensions(c *ui.Context) {
	if m.skills == nil && m.mcp == nil {
		return
	}
	ctx := context.Background()

	var servers []mcp.ServerView
	var mcpErr string
	if m.mcp != nil {
		if err := m.mcp.RefreshIfChanged(ctx); err != nil {
			mcpErr = err.Error()
		}
		servers = m.mcp.Snapshot().Servers()
	}

	var views []skill.View
	var skillsErr string
	if m.skills != nil {
		var err error
		views, err = m.skills.List(ctx, m.skillCapabilities())
		if err != nil {
			skillsErr = err.Error()
		}
	}

	c.Post(func() {
		if m.mcp != nil {
			m.MCP.Set(servers)
			m.MCPErr.Set(mcpErr)
		}
		if m.skills != nil {
			m.Skills.Set(views)
			m.SkillsErr.Set(skillsErr)
		}
	})
}

func (m *Model) skillCapabilities() skill.Capabilities {
	if m.skillCaps != nil {
		return m.skillCaps()
	}
	var caps skill.Capabilities
	if m.mcp != nil {
		snap := m.mcp.Snapshot()
		caps.MCPServer = snap.ServerAvailable
	}
	return caps
}

// refreshExtensionsNow 在 UI 操作完成后立即刷新信号，不等后台轮询。
func (m *Model) refreshExtensionsNow() {
	ctx := context.Background()
	if m.mcp != nil {
		if err := m.mcp.RefreshIfChanged(ctx); err != nil {
			m.MCPErr.Set(err.Error())
		}
		m.MCP.Set(m.mcp.Snapshot().Servers())
	}
	if m.skills != nil {
		views, err := m.skills.List(ctx, m.skillCapabilities())
		if err != nil {
			m.SkillsErr.Set(err.Error())
		} else {
			m.SkillsErr.Set("")
			m.Skills.Set(views)
		}
	}
}

func (m *Model) ToggleSkill(name string, enabled bool) error {
	if m.skills == nil {
		err := errors.New("未接入技能服务")
		m.SkillsErr.Set(err.Error())
		return err
	}
	if err := m.skills.SetEnabled(context.Background(), name, enabled); err != nil {
		m.SkillsErr.Set(err.Error())
		return err
	}
	m.SkillsErr.Set("")
	m.refreshExtensionsNow()
	return nil
}

func (m *Model) ToggleMCPServer(id string, enabled bool) error {
	if m.mcp == nil {
		err := errors.New("未接入 MCP 服务")
		m.MCPErr.Set(err.Error())
		return err
	}
	if err := m.mcp.SetServerEnabled(context.Background(), id, enabled); err != nil {
		m.MCPErr.Set(err.Error())
		return err
	}
	m.MCPErr.Set("")
	m.refreshExtensionsNow()
	return nil
}

func (m *Model) ToggleMCPTool(serverID, rawTool string, enabled bool) error {
	if m.mcp == nil {
		err := errors.New("未接入 MCP 服务")
		m.MCPErr.Set(err.Error())
		return err
	}
	if err := m.mcp.SetToolEnabled(context.Background(), serverID, rawTool, enabled); err != nil {
		m.MCPErr.Set(err.Error())
		return err
	}
	m.MCPErr.Set("")
	m.refreshExtensionsNow()
	return nil
}

func (m *Model) ReconnectMCPServer(id string) error {
	if m.mcp == nil {
		err := errors.New("未接入 MCP 服务")
		m.MCPErr.Set(err.Error())
		return err
	}
	if err := m.mcp.Reconnect(context.Background(), id); err != nil {
		m.MCPErr.Set(err.Error())
		return err
	}
	m.MCPErr.Set("")
	m.refreshExtensionsNow()
	return nil
}

// RescanExtensions 供“重新扫描”按钮使用：立即刷新 MCP 配置和技能列表。
func (m *Model) RescanExtensions() {
	if m.mcp != nil {
		if err := m.mcp.RefreshIfChanged(context.Background()); err != nil {
			m.MCPErr.Set(err.Error())
		}
	}
	m.refreshExtensionsNow()
}
