package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"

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
	settings *store.SettingsStore
	manager  LocalServiceManager
}

// NewSettingsService 创建设置服务并应用已保存的本地模型端点。
func NewSettingsService(st *store.Store, manager LocalServiceManager) (*SettingsService, error) {
	s := &SettingsService{settings: st.Settings, manager: manager}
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
