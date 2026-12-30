// Package config 集中管理 Ark 的目录配置。
//
// Load 解析 RootDir 与 WorkspaceDir；数据库、persona、memories、sessions、模型
// 等子目录都由 Paths 的方法从 RootDir 派生，各模块不再自行拼接。用户可见的
// 交付文件工作区单独放在 WorkspaceDir，不藏进 ~/.myark。
//
// 环境变量 ARK_ROOT_DIR 覆盖数据根目录，默认 ~/.myark；ARK_WORKSPACE_DIR
// 覆盖 Agent 工作区，默认 ~/MyArk。环境变量只做目录覆盖，供开发与测试使用。
package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	envRootDir      = "ARK_ROOT_DIR"
	envWorkspaceDir = "ARK_WORKSPACE_DIR"
)

// Paths 是 Ark 使用的一组目录。数据子目录从 RootDir 派生，用户可见的
// 照片原件副本从 WorkspaceDir 派生，避免各模块自己拼路径。
type Paths struct {
	RootDir      string // 默认 ~/.myark
	WorkspaceDir string // 默认 ~/MyArk，用户可见的 Agent 交付目录
}

// Load 读取目录配置。它不创建目录；需要落盘前先调用 Ensure。
func Load() (Paths, error) {
	root := strings.TrimSpace(os.Getenv(envRootDir))
	workspace := strings.TrimSpace(os.Getenv(envWorkspaceDir))
	if root == "" || workspace == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, err
		}
		if root == "" {
			root = filepath.Join(home, ".myark")
		}
		if workspace == "" {
			workspace = filepath.Join(home, "MyArk")
		}
	}
	return Paths{
		RootDir:      filepath.Clean(root),
		WorkspaceDir: filepath.Clean(workspace),
	}, nil
}

// Ensure 创建数据根目录。模型、persona 等子目录按需由对应模块创建；
// WorkspaceDir 保持原来的懒创建行为。
func (p Paths) Ensure() error {
	if strings.TrimSpace(p.RootDir) == "" {
		return errors.New("ark/config: 数据根目录不能为空")
	}
	if err := os.MkdirAll(p.RootDir, 0o755); err != nil {
		return err
	}
	return nil
}

// ModelsDir 返回模型权重目录：RootDir/models。
func (p Paths) ModelsDir() string { return filepath.Join(p.RootDir, "models") }

// DBFile 返回 SQLite 媒体库文件：RootDir/ark.db。
func (p Paths) DBFile() string { return filepath.Join(p.RootDir, "ark.db") }

// PersonaDir 返回助手人设目录：RootDir/persona。
func (p Paths) PersonaDir() string { return filepath.Join(p.RootDir, "persona") }

// MemoriesDir 返回用户档案与长期记忆目录：RootDir/memories。
func (p Paths) MemoriesDir() string { return filepath.Join(p.RootDir, "memories") }

// SessionsDir 返回对话快照目录：RootDir/sessions。
func (p Paths) SessionsDir() string { return filepath.Join(p.RootDir, "sessions") }

// SkillsDir 返回用户技能目录：RootDir/skills。
func (p Paths) SkillsDir() string { return filepath.Join(p.RootDir, "skills") }

// MCPFile 返回 MCP 配置文件：RootDir/mcp.json。
func (p Paths) MCPFile() string { return filepath.Join(p.RootDir, "mcp.json") }

// MCPOAuthFile 返回 MCP OAuth 凭据文件：RootDir/mcp-oauth.json（0600）。
func (p Paths) MCPOAuthFile() string { return filepath.Join(p.RootDir, "mcp-oauth.json") }

// AllowlistFile 返回工具审批持久化文件：RootDir/allowlist.json。
func (p Paths) AllowlistFile() string { return filepath.Join(p.RootDir, "allowlist.json") }

// OriginalsDir 返回导入照片的托管原件副本目录：WorkspaceDir/originals。
// 它放在用户可见的工作区下，便于找回；临时来源的照片会复制到这里再入库。
func (p Paths) OriginalsDir() string { return filepath.Join(p.WorkspaceDir, "originals") }

// LangfuseConfigFile 返回 Langfuse 凭据文件：RootDir/langfuse.json。
func (p Paths) LangfuseConfigFile() string { return filepath.Join(p.RootDir, "langfuse.json") }

// PolicyFile 返回 Agent 运行策略文件：RootDir/policy.json。
func (p Paths) PolicyFile() string { return filepath.Join(p.RootDir, "policy.json") }

// ControlFiles 返回 RootDir 下只允许人工维护的控制面文件清单。
// 包含审批规则、运行策略、MCP 配置与凭据、追踪凭据、主数据库及其 WAL/SHM 伴随文件；
// 所有工具（含 MCP 与 shell 命令）均不得借入参访问这些文件。
func (p Paths) ControlFiles() []string {
	if strings.TrimSpace(p.RootDir) == "" {
		return nil
	}
	files := []string{
		p.AllowlistFile(),
		p.PolicyFile(),
		p.MCPFile(),
		p.MCPOAuthFile(),
		p.LangfuseConfigFile(),
		p.DBFile(),
	}
	db := p.DBFile()
	return append(files, db+"-wal", db+"-shm", db+"-journal")
}

// RegionsDir 返回离线行政区划数据目录：RootDir/regions。
func (p Paths) RegionsDir() string { return filepath.Join(p.RootDir, "regions") }

// RegionDataFile 返回离线行政区划边界文件：RootDir/regions/region_boundaries.json。
// 数据不在仓库内，首次使用时从 DataV GeoAtlas 下载。
func (p Paths) RegionDataFile() string {
	return filepath.Join(p.RegionsDir(), "region_boundaries.json")
}
