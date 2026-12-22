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

// Paths 是 Ark 使用的一组目录。除 WorkspaceDir 外，其余子目录由方法从
// RootDir 派生，避免各模块各自拼 ~/.myark/... 的路径。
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

// LangfuseConfigFile 返回 Langfuse 凭据文件：RootDir/langfuse.json。
func (p Paths) LangfuseConfigFile() string { return filepath.Join(p.RootDir, "langfuse.json") }

// PolicyFile 返回 Agent 运行策略文件：RootDir/policy.json。
func (p Paths) PolicyFile() string { return filepath.Join(p.RootDir, "policy.json") }
