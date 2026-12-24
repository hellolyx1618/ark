package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// 设置键：连接列表与当前使用的连接。
//
// 早先的版本只保存一套连接，直接写在 SettingProvider / SettingAPIKey /
// SettingBaseURL / SettingModel 四个键里。现在这组旧键仍作为「当前连接」
// 的镜像写入，因此对话构建、评测和尚未更新的读取方都继续拿到生效的配置。
const (
	SettingConnections      = "llm.connections"
	SettingActiveConnection = "llm.activeConnection"
	// DefaultConnectionID 是从旧版单套配置迁移出来的默认连接 ID。
	DefaultConnectionID = "default"
)

// Connection 是一套可保存、可命名的对话模型连接。
type Connection struct {
	ID       string     `json:"id"`
	Name     string     `json:"name,omitempty"`
	Provider ProviderID `json:"provider"`
	Model    string     `json:"model,omitempty"`
	BaseURL  string     `json:"baseURL,omitempty"`
	APIKey   string     `json:"apiKey,omitempty"`
}

// ConnectionStore 是本包读写连接配置所需的最小设置接口，
// 由本机设置服务实现。
type ConnectionStore interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
}

// providerLabels 是内置供应商的静态名称表，供连接标题与摘要使用。
var providerLabels = NewRegistry()

// ProviderLabel 返回供应商的输出名称；未知 ID 原样返回，空 ID 显示为
// 「未命名连接」。
func ProviderLabel(id ProviderID) string {
	if preset, ok := providerLabels.Get(id); ok {
		if label := strings.TrimSpace(preset.Label); label != "" {
			return label
		}
	}
	if value := strings.TrimSpace(string(id)); value != "" {
		return value
	}
	return "未命名连接"
}

// Title 是连接在界面上的名称：用户填写的名称优先，否则显示供应商，
// 未填写名称时再带上模型。
func (c Connection) Title() string {
	if name := strings.TrimSpace(c.Name); name != "" {
		return name
	}
	label := ProviderLabel(c.Provider)
	if model := strings.TrimSpace(c.Model); model != "" {
		label += " · " + model
	}
	return label
}

// Summary 是连接行下方的说明：供应商、模型与自定义接口地址的域名。
func (c Connection) Summary() string {
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = "未填写模型"
	}
	parts := make([]string, 0, 3)
	if provider := ProviderLabel(c.Provider); provider != "" {
		parts = append(parts, provider)
	}
	parts = append(parts, model)
	if host := connectionHost(c.BaseURL); host != "" {
		parts = append(parts, host)
	}
	return strings.Join(parts, " · ")
}

// connectionHost 返回接口地址的域名（含端口）；解析失败时原样返回地址，
// 方便用户在列表里区分同供应商的多个网关。
func connectionHost(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return ""
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return raw
}

// LoadConnections 读取已保存的连接列表与当前连接 ID。
//
// 列表键不存在时，从旧版四个设置键合成一条 ID 为 default 的连接，并让
// stored 为 false。调用方据此可以区分「还没升级过」和「保存了空列表」。
func LoadConnections(ctx context.Context, s ConnectionStore) (connections []Connection, activeID string, stored bool, err error) {
	raw, err := s.GetSetting(ctx, SettingConnections)
	if err != nil {
		return nil, "", false, fmt.Errorf("读取对话模型连接：%w", err)
	}
	if raw = strings.TrimSpace(raw); raw != "" {
		if err := json.Unmarshal([]byte(raw), &connections); err != nil {
			return nil, "", false, fmt.Errorf("解析对话模型连接：%w", err)
		}
		activeID, err = s.GetSetting(ctx, SettingActiveConnection)
		if err != nil {
			return nil, "", false, fmt.Errorf("读取当前对话模型连接：%w", err)
		}
		return normalizeConnections(connections), strings.TrimSpace(activeID), true, nil
	}
	conn, err := legacyConnection(ctx, s)
	if err != nil {
		return nil, "", false, err
	}
	return []Connection{conn}, conn.ID, false, nil
}

// legacyConnection 把旧版单套配置读成一条连接。未保存过供应商时使用默认
// 供应商及其默认模型与地址；已保存供应商时只回退到该供应商自己的默认值，
// 不会把 DeepSeek 的默认模型或地址带给别的供应商。
func legacyConnection(ctx context.Context, s ConnectionStore) (Connection, error) {
	registry := NewRegistry()
	conn := Connection{ID: DefaultConnectionID}
	provider, err := s.GetSetting(ctx, SettingProvider)
	if err != nil {
		return Connection{}, fmt.Errorf("读取对话模型供应商：%w", err)
	}
	provider = strings.TrimSpace(provider)
	preset, ok := registry.Get(ProviderID(provider))
	if provider == "" || !ok {
		preset = registry.Default()
	}
	conn.Provider = preset.ID
	conn.Model = preset.DefaultModel
	conn.BaseURL = preset.DefaultBaseURL
	if !ok && provider != "" {
		// 未知供应商也保留，交给 Build 报出可诊断的错误。
		conn.Provider = ProviderID(provider)
		conn.Model = ""
		conn.BaseURL = ""
	}
	for _, field := range []struct {
		key string
		dst *string
	}{
		{SettingModel, &conn.Model},
		{SettingBaseURL, &conn.BaseURL},
		{SettingAPIKey, &conn.APIKey},
	} {
		value, err := s.GetSetting(ctx, field.key)
		if err != nil {
			return Connection{}, fmt.Errorf("读取对话模型设置 %s：%w", field.key, err)
		}
		if value = strings.TrimSpace(value); value != "" {
			*field.dst = value
		}
	}
	return conn, nil
}

// normalizeConnections 去掉首尾空白，补齐缺失的供应商与连接 ID。
func normalizeConnections(in []Connection) []Connection {
	out := make([]Connection, 0, len(in))
	used := make(map[string]bool, len(in))
	for _, conn := range in {
		conn.ID = strings.TrimSpace(conn.ID)
		conn.Name = strings.TrimSpace(conn.Name)
		conn.Provider = ProviderID(strings.TrimSpace(string(conn.Provider)))
		conn.Model = strings.TrimSpace(conn.Model)
		conn.BaseURL = strings.TrimSpace(conn.BaseURL)
		conn.APIKey = strings.TrimSpace(conn.APIKey)
		if conn.Provider == "" {
			conn.Provider = DefaultProvider
		}
		if conn.ID == "" || used[conn.ID] {
			conn.ID = nextConnectionID(used)
		}
		used[conn.ID] = true
		out = append(out, conn)
	}
	return out
}

// nextConnectionID 返回一个当前列表里没用过的连接 ID。只用于缺失或重复
// 的 ID，正常流程由设置页在新增连接时给出 ID。
func nextConnectionID(used map[string]bool) string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("conn-%d", i)
		if !used[id] {
			return id
		}
	}
}

// SaveConnections 保存连接列表与当前连接 ID。
func SaveConnections(ctx context.Context, s ConnectionStore, connections []Connection, activeID string) error {
	data, err := json.Marshal(connections)
	if err != nil {
		return fmt.Errorf("编码对话模型连接：%w", err)
	}
	if err := s.SetSetting(ctx, SettingConnections, string(data)); err != nil {
		return fmt.Errorf("写入对话模型连接：%w", err)
	}
	if err := s.SetSetting(ctx, SettingActiveConnection, activeID); err != nil {
		return fmt.Errorf("写入当前对话模型连接：%w", err)
	}
	return nil
}

// SaveActiveSettings 把一条连接写入旧版的四个设置键。对话构建只读取这组
// 键，因此保存或切换当前连接后必须调用它，避免两套配置不一致。
func SaveActiveSettings(ctx context.Context, s ConnectionStore, conn Connection) error {
	for _, pair := range []struct {
		key   string
		value string
	}{
		{SettingProvider, string(conn.Provider)},
		{SettingModel, conn.Model},
		{SettingBaseURL, conn.BaseURL},
		{SettingAPIKey, conn.APIKey},
	} {
		if err := s.SetSetting(ctx, pair.key, pair.value); err != nil {
			return fmt.Errorf("写入对话模型设置 %s：%w", pair.key, err)
		}
	}
	return nil
}
