package llm

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// 当前连接 ID 存在 settings 表里，其余字段在 llm_connections 表中按条保存。
const (
	SettingActiveConnection = "llm.activeConnection"
	// DefaultConnectionID 是首次启动时默认连接的 ID。
	DefaultConnectionID = "default"
)

// Connection 是一套可保存、可命名的对话模型连接。
type Connection struct {
	ID             string     `json:"id"`
	Name           string     `json:"name,omitempty"`
	Provider       ProviderID `json:"provider"`
	Model          string     `json:"model,omitempty"`
	BaseURL        string     `json:"baseURL,omitempty"`
	APIKey         string     `json:"apiKey,omitempty"`
	ContextWindow  int        `json:"contextWindow,omitempty"` // 模型上下文窗口（token）；0 表示未知，由探测或保守默认决定
}

// ConnectionStore 是按条读写对话模型连接的持久化接口，由 service.SettingsService 实现。
type ConnectionStore interface {
	ListConnections(ctx context.Context) ([]Connection, error)
	GetConnection(ctx context.Context, id string) (Connection, bool, error)
	SaveConnection(ctx context.Context, conn Connection) error
	DeleteConnection(ctx context.Context, id string) error
	ActiveConnectionID(ctx context.Context) (string, error)
	SetActiveConnectionID(ctx context.Context, id string) error
	DeleteAndActivateConnection(ctx context.Context, deleteID, activeID string) error
}

// providerLabels 是内置供应商的静态名称表，供连接标题与摘要使用。
var providerLabels = NewRegistry()

// ProviderLabel 返回供应商的输出名称；未知 ID 原样返回，空 ID 显示为「未命名连接」。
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

// DefaultConnection 返回未保存过任何连接时的默认连接。
func DefaultConnection() Connection {
	preset := NewRegistry().Default()
	return Connection{
		ID:       DefaultConnectionID,
		Provider: preset.ID,
		Model:    preset.DefaultModel,
		BaseURL:  preset.DefaultBaseURL,
	}
}

// LoadConnections 读取全部连接与当前连接 ID。
// 表中没有记录时返回默认连接，stored 为 false。
func LoadConnections(ctx context.Context, s ConnectionStore) (connections []Connection, activeID string, stored bool, err error) {
	list, err := s.ListConnections(ctx)
	if err != nil {
		return nil, "", false, fmt.Errorf("读取对话模型连接：%w", err)
	}
	if len(list) == 0 {
		conn := DefaultConnection()
		return []Connection{conn}, conn.ID, false, nil
	}
	activeID, err = s.ActiveConnectionID(ctx)
	if err != nil {
		return nil, "", false, fmt.Errorf("读取当前对话模型连接：%w", err)
	}
	for i := range list {
		conn := normalizeConnection(list[i])
		canonical := CanonicalModelName(conn.Provider, conn.Model)
		if canonical != conn.Model {
			conn.Model = canonical
		}
		if conn != list[i] {
			// 只写回真正变化的单条记录，不重写整张表。
			if err := s.SaveConnection(ctx, conn); err != nil {
				return nil, "", false, fmt.Errorf("升级对话模型连接 %s：%w", conn.ID, err)
			}
			list[i] = conn
		}
	}
	if _, ok := connectionByID(list, strings.TrimSpace(activeID)); !ok {
		activeID = list[0].ID
		if err := s.SetActiveConnectionID(ctx, activeID); err != nil {
			return nil, "", false, fmt.Errorf("修正当前对话模型连接：%w", err)
		}
	}
	return list, strings.TrimSpace(activeID), true, nil
}

// ActiveConnection 读取当前生效的连接；没有保存过时返回默认连接。
func ActiveConnection(ctx context.Context, s ConnectionStore) (Connection, error) {
	list, activeID, _, err := LoadConnections(ctx, s)
	if err != nil {
		return Connection{}, err
	}
	for _, conn := range list {
		if conn.ID == activeID {
			return conn, nil
		}
	}
	return list[0], nil
}

// SaveConnection 规范化并保存单条连接；ID 为空时分配新 ID。
func SaveConnection(ctx context.Context, s ConnectionStore, conn Connection) error {
	list, err := s.ListConnections(ctx)
	if err != nil {
		return fmt.Errorf("读取对话模型连接：%w", err)
	}
	used := make(map[string]bool, len(list))
	for _, existing := range list {
		used[existing.ID] = true
	}
	if strings.TrimSpace(conn.ID) == "" {
		conn.ID = nextConnectionID(used)
	}
	conn = normalizeConnection(conn)
	if err := s.SaveConnection(ctx, conn); err != nil {
		return fmt.Errorf("保存对话模型连接 %s：%w", conn.ID, err)
	}
	return nil
}

// SetActiveConnection 切换当前生效的连接，只改一个键。
func SetActiveConnection(ctx context.Context, s ConnectionStore, id string) error {
	if err := s.SetActiveConnectionID(ctx, strings.TrimSpace(id)); err != nil {
		return fmt.Errorf("切换对话模型连接：%w", err)
	}
	return nil
}

// DeleteConnection 原子删除一条连接并把另一条设为当前。
func DeleteConnection(ctx context.Context, s ConnectionStore, deleteID, activeID string) error {
	if err := s.DeleteAndActivateConnection(ctx, deleteID, activeID); err != nil {
		return fmt.Errorf("删除对话模型连接 %s：%w", deleteID, err)
	}
	return nil
}

func normalizeConnection(conn Connection) Connection {
	conn.ID = strings.TrimSpace(conn.ID)
	conn.Name = strings.TrimSpace(conn.Name)
	conn.Provider = ProviderID(strings.TrimSpace(string(conn.Provider)))
	conn.Model = strings.TrimSpace(conn.Model)
	conn.BaseURL = strings.TrimSpace(conn.BaseURL)
	conn.APIKey = strings.TrimSpace(conn.APIKey)
	if conn.Provider == "" {
		conn.Provider = DefaultProvider
	}
	return conn
}

func nextConnectionID(used map[string]bool) string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("conn-%d", i)
		if !used[id] {
			return id
		}
	}
}

func connectionByID(list []Connection, id string) (Connection, bool) {
	for _, conn := range list {
		if conn.ID == id {
			return conn, true
		}
	}
	return Connection{}, false
}
