package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"google.golang.org/adk/v2/plugin"

	"ark/internal/config"
	"github.com/achetronic/adk-utils-go/plugin/langfuse"
)

// langfuseFileConfig 是 ~/.myark/langfuse.json 的配置结构。凭据缺失时追踪被
// 静默禁用，不影响应用本身。
type langfuseFileConfig struct {
	PublicKey   string `json:"publicKey"`
	SecretKey   string `json:"secretKey"`
	BaseURL     string `json:"baseUrl"`
	Environment string `json:"environment"`
	ServiceName string `json:"serviceName"`
}

// langfuseConfigPath 返回配置文件路径：~/.myark/langfuse.json。
func langfuseConfigPath() (string, error) {
	paths, err := config.Load()
	if err != nil {
		return "", err
	}
	return paths.LangfuseConfigFile(), nil
}

// setupLangfuse 从 ~/.myark/langfuse.json 读取 Langfuse 凭据。文件不存在或
// 公钥/密钥为空时返回 nil，表示未接入、静默禁用。
func setupLangfuse() ([]*plugin.Plugin, func(context.Context) error, error) {
	path, err := langfuseConfigPath()
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("ark/agent: 读取 Langfuse 配置：%w", err)
	}
	var fileCfg langfuseFileConfig
	if err := json.Unmarshal(data, &fileCfg); err != nil {
		return nil, nil, fmt.Errorf("ark/agent: 解析 Langfuse 配置：%w", err)
	}
	cfg := &langfuse.Config{
		PublicKey:   fileCfg.PublicKey,
		SecretKey:   fileCfg.SecretKey,
		Host:        strings.TrimRight(fileCfg.BaseURL, "/"),
		Environment: fileCfg.Environment,
		ServiceName: fileCfg.ServiceName,
	}
	if !cfg.IsEnabled() {
		return nil, nil, nil
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "ark"
	}
	if cfg.Environment == "" {
		cfg.Environment = "development"
	}
	// 自建实例若走纯 HTTP（非 HTTPS）必须关闭 TLS；云端 https 保持默认。
	if strings.HasPrefix(cfg.Host, "http://") {
		cfg.Insecure = true
	}
	pluginCfg, shutdown, err := langfuse.Setup(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("ark/agent: 接入 Langfuse 失败：%w", err)
	}
	return pluginCfg.Plugins, shutdown, nil
}

// enableLangfuse 在构造 Runner 时按配置文件接入 Langfuse 追踪。凭据未配置时是
// 空操作；接入成功后才把追踪插件并入每轮对话的 runner。NewRunner 只调用一次，
// 因为 Setup 会启动批量导出协程并注册全局 OTel 提供者。
func (r *Runner) enableLangfuse() error {
	if r == nil {
		return nil
	}
	plugs, shutdown, err := setupLangfuse()
	if err != nil {
		return err
	}
	r.langfusePlugins = plugs
	r.langfuseShutdown = shutdown
	return nil
}

// Shutdown 刷新并关闭 Langfuse 追踪导出；未接入时是空操作。
func (r *Runner) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.snapshotsMu.Lock()
	r.snapshots = nil
	r.snapshotsMu.Unlock()
	if r.langfuseShutdown == nil {
		return nil
	}
	return r.langfuseShutdown(ctx)
}
