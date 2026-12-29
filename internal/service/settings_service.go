package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/store"
)

// hfEndpointSetter 由 sidecar.Manager 实现。用可选接口避免测试替身必须实现进程管理之外的能力。
type hfEndpointSetter interface {
	SetHFEndpoint(endpoint string)
}

func setManagerHFEndpoint(manager LocalServiceManager, endpoint string) {
	setter, ok := manager.(hfEndpointSetter)
	if !ok {
		return
	}
	setter.SetHFEndpoint(endpoint)
}

// SettingsService 负责本机设置的读取与校验。
type SettingsService struct {
	settings    *store.SettingsStore
	connections *store.ConnectionStore
	manager     LocalServiceManager
}

// NewSettingsService 创建设置服务并应用已保存的本地模型端点。
func NewSettingsService(st *store.Store, manager LocalServiceManager) (*SettingsService, error) {
	s := &SettingsService{settings: st.Settings, connections: st.Connections, manager: manager}
	endpoint, err := s.settings.GetSetting(context.Background(), SettingHFEndpoint)
	if err != nil {
		return nil, fmt.Errorf("ark/service: 读取本地模型端点设置：%w", err)
	}
	value, err := normalizeHFEndpoint(endpoint)
	if err != nil {
		return nil, fmt.Errorf("ark/service: 本地模型端点设置无效：%w", err)
	}
	setManagerHFEndpoint(manager, value)
	return s, nil
}

// GetSetting 读取本机设置。
func (s *SettingsService) GetSetting(ctx context.Context, key string) (string, error) {
	return s.settings.GetSetting(ctx, key)
}

// SetSetting 写入本机设置。
func (s *SettingsService) SetSetting(ctx context.Context, key, value string) error {
	return s.settings.SetSetting(ctx, key, value)
}

// ListConnections 按保存顺序读取全部对话模型连接。
func (s *SettingsService) ListConnections(ctx context.Context) ([]llm.Connection, error) {
	return s.connections.List(ctx)
}

// GetConnection 读取一条对话模型连接。
func (s *SettingsService) GetConnection(ctx context.Context, id string) (llm.Connection, bool, error) {
	return s.connections.Get(ctx, id)
}

// SaveConnection 新增或更新一条对话模型连接。
func (s *SettingsService) SaveConnection(ctx context.Context, conn llm.Connection) error {
	return s.connections.Upsert(ctx, conn)
}

// DeleteConnection 删除一条对话模型连接。
func (s *SettingsService) DeleteConnection(ctx context.Context, id string) error {
	return s.connections.Delete(ctx, id)
}

// ActiveConnectionID 读取当前生效的连接 ID。
func (s *SettingsService) ActiveConnectionID(ctx context.Context) (string, error) {
	return s.connections.ActiveID(ctx)
}

// SetActiveConnectionID 设置当前生效的连接 ID。
func (s *SettingsService) SetActiveConnectionID(ctx context.Context, id string) error {
	return s.connections.SetActiveID(ctx, id)
}

// DeleteAndActivateConnection 原子删除一条连接并把另一条设为当前。
func (s *SettingsService) DeleteAndActivateConnection(ctx context.Context, deleteID, activeID string) error {
	return s.connections.DeleteAndActivate(ctx, deleteID, activeID)
}

// HFEndpoint 返回当前保存的模型下载端点；空串表示直连 Hugging Face。
func (s *SettingsService) HFEndpoint(ctx context.Context) (string, error) {
	value, err := s.settings.GetSetting(ctx, SettingHFEndpoint)
	if err != nil {
		return "", err
	}
	return normalizeHFEndpoint(value)
}

// SetHFEndpoint 校验并保存模型下载端点。非空值会覆盖 sidecar 继承的 HF_ENDPOINT，
// 但只对下次启动的 sidecar 生效。
func (s *SettingsService) SetHFEndpoint(ctx context.Context, endpoint string) error {
	value, err := normalizeHFEndpoint(endpoint)
	if err != nil {
		return err
	}
	if err := s.settings.SetSetting(ctx, SettingHFEndpoint, value); err != nil {
		return err
	}
	setManagerHFEndpoint(s.manager, value)
	return nil
}

func normalizeHFEndpoint(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("镜像地址必须是 http 或 https URL")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("镜像地址不能包含用户名或密码")
	}
	return strings.TrimRight(value, "/"), nil
}
