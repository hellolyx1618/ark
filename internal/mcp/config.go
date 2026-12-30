package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Config 是 ~/.myark/mcp.json 的结构。
//
// extra 保存 UI 不认识的顶层字段，写回时原样保留，避免设置页保存时抹掉
// 用户手写的其他字段。
type Config struct {
	Version int                   `json:"version"`
	Servers map[string]ServerSpec `json:"servers,omitempty"`

	extra map[string]json.RawMessage
}

// ServerSpec 描述一个 MCP server。Transport 只能是 stdio 或 http。
type ServerSpec struct {
	Enabled   *bool             `json:"enabled,omitempty"` // nil 表示 true
	Name      string            `json:"name,omitempty"`    // 展示名
	Transport string            `json:"transport"`         // "stdio" | "http"
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Auth      *AuthSpec         `json:"auth,omitempty"`

	// nil 表示还没有物化工具白名单；首次连接成功后把发现的全部工具名写入。
	// 非 nil 表示仅列表中的原始工具名启用；空数组表示一个都不启用。
	Tools *[]string `json:"tools,omitempty"`

	extra map[string]json.RawMessage
}

// 预注册 OAuth 的默认固定回调地址，需在授权服务器后台登记为完全一致的值。
const defaultPreregisteredRedirectURI = "http://127.0.0.1:39271/callback"

// AuthSpec 配置 HTTP MCP server 的 OAuth 2.1 授权。
// 出现 auth 即启用 OAuth；未填 client_id 时走 DCR + 本机随机端口，
// 填了 client_id 时走预注册 OAuth + 固定本机回调。设置 enabled: false 可临时关闭。
// 静态 API Key / PAT 不走 auth，直接用 headers 配置。
type AuthSpec struct {
	Enabled      *bool  `json:"enabled,omitempty"`       // nil 表示 true
	ClientID     string `json:"client_id,omitempty"`     // 预注册 OAuth 的 client_id
	ClientSecret string `json:"client_secret,omitempty"` // 预注册 OAuth 的 client_secret，公共客户端可留空
	RedirectURI  string `json:"redirect_uri,omitempty"`  // 预注册 OAuth 的固定回调，默认 defaultPreregisteredRedirectURI
}

func (a *AuthSpec) IsOAuthEnabled() bool { return a != nil && (a.Enabled == nil || *a.Enabled) }

func (a *AuthSpec) IsPreregistered() bool {
	return a != nil && a.IsOAuthEnabled() && strings.TrimSpace(a.ClientID) != ""
}

func (a *AuthSpec) CallbackURI() string {
	if a != nil && strings.TrimSpace(a.RedirectURI) != "" {
		return strings.TrimSpace(a.RedirectURI)
	}
	return defaultPreregisteredRedirectURI
}

func sameAuth(a, b *AuthSpec) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.IsOAuthEnabled() == b.IsOAuthEnabled() &&
		a.ClientID == b.ClientID &&
		a.ClientSecret == b.ClientSecret &&
		a.RedirectURI == b.RedirectURI
}

// validateCallbackURI 校验预注册 OAuth 的固定回调必须是带端口与路径的本机 http 地址。
func validateCallbackURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || !isLoopbackHost(u.Hostname()) {
		return fmt.Errorf("mcp: 回调地址 %q 必须是本机 http 地址（loopback）", raw)
	}
	if u.Port() == "" || !strings.HasPrefix(u.Path, "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("mcp: 回调地址 %q 需要包含端口和路径，且不能带查询参数或用户信息", raw)
	}
	return nil
}

func (s ServerSpec) IsEnabled() bool      { return s.Enabled == nil || *s.Enabled }
func (s ServerSpec) IsOAuthEnabled() bool { return s.Auth.IsOAuthEnabled() }

func (s ServerSpec) IsToolEnabled(raw string) bool {
	if s.Tools == nil {
		return true
	}
	return slices.Contains(*s.Tools, raw)
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*c = Config(p)

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	delete(raw, "version")
	delete(raw, "servers")
	if len(raw) > 0 {
		c.extra = raw
	} else {
		c.extra = nil
	}
	return nil
}

func (c Config) MarshalJSON() ([]byte, error) {
	type plain Config
	body, err := json.Marshal(plain(c))
	if err != nil {
		return nil, err
	}
	if len(c.extra) == 0 {
		return body, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	for k, v := range c.extra {
		if _, ok := raw[k]; !ok {
			raw[k] = v
		}
	}
	return json.Marshal(raw)
}

func (s *ServerSpec) UnmarshalJSON(data []byte) error {
	type plain ServerSpec
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*s = ServerSpec(p)

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, key := range []string{
		"enabled", "name", "transport", "command", "args", "env", "url", "headers", "auth", "tools",
	} {
		delete(raw, key)
	}
	if len(raw) > 0 {
		s.extra = raw
	} else {
		s.extra = nil
	}
	return nil
}

func (s ServerSpec) MarshalJSON() ([]byte, error) {
	type plain ServerSpec
	body, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	if len(s.extra) == 0 {
		return body, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	for k, v := range s.extra {
		if _, ok := raw[k]; !ok {
			raw[k] = v
		}
	}
	return json.Marshal(raw)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var serverIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func (s ServerSpec) Validate(id string) error {
	if !serverIDPattern.MatchString(id) {
		return fmt.Errorf("mcp: server ID %q 非法：需要匹配 [a-z][a-z0-9_]{0,31}", id)
	}
	switch s.Transport {
	case "stdio":
		if strings.TrimSpace(s.Command) == "" {
			return fmt.Errorf("mcp: server %q: stdio 需要 command", id)
		}
		if s.URL != "" {
			return fmt.Errorf("mcp: server %q: stdio 不能同时设置 url", id)
		}
		if s.Auth != nil {
			return fmt.Errorf("mcp: server %q: auth 只能用于 http transport", id)
		}
	case "http":
		if strings.TrimSpace(s.URL) == "" {
			return fmt.Errorf("mcp: server %q: http 需要 url", id)
		}
		if s.Command != "" {
			return fmt.Errorf("mcp: server %q: http 不能同时设置 command", id)
		}
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("mcp: server %q: url 必须是 http 或 https 地址", id)
		}
		if s.IsOAuthEnabled() {
			if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
				return fmt.Errorf("mcp: server %q: 启用 oauth 时 url 必须是 https（或本机 loopback）", id)
			}
			for k := range s.Headers {
				if strings.EqualFold(k, "Authorization") {
					return fmt.Errorf("mcp: server %q: 启用 oauth 时不能同时设置 Authorization 请求头", id)
				}
			}
			if s.Auth != nil {
				if s.Auth.ClientSecret != "" && s.Auth.ClientID == "" {
					return fmt.Errorf("mcp: server %q: client_secret 需要同时提供 client_id", id)
				}
				if s.Auth.RedirectURI != "" && s.Auth.ClientID == "" {
					return fmt.Errorf("mcp: server %q: redirect_uri 只在预注册 OAuth（client_id）时使用", id)
				}
				if s.Auth.ClientID != "" {
					if err := validateCallbackURI(s.Auth.CallbackURI()); err != nil {
						return fmt.Errorf("mcp: server %q: %w", id, err)
					}
				}
			}
		}
	case "":
		return fmt.Errorf("mcp: server %q: transport 必须是 stdio 或 http", id)
	default:
		return fmt.Errorf("mcp: server %q: 未知 transport %q", id, s.Transport)
	}

	if s.Tools != nil {
		seen := make(map[string]bool, len(*s.Tools))
		for _, name := range *s.Tools {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("mcp: server %q: tools 不能包含空工具名", id)
			}
			if seen[name] {
				return fmt.Errorf("mcp: server %q: tools 重复列出 %q", id, name)
			}
			seen[name] = true
		}
	}
	return nil
}

func (c *Config) Validate() error {
	if c.Version != 0 && c.Version != 1 {
		return fmt.Errorf("mcp: 不支持的配置版本 %d", c.Version)
	}
	for id, spec := range c.Servers {
		if err := spec.Validate(id); err != nil {
			return err
		}
	}
	return nil
}

// ParseConfig 解析并校验 mcp.json 的内容，不读写文件。
func ParseConfig(data []byte) (*Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("ark/mcp: 解析配置：%w", err)
	}
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if cfg.Servers == nil {
		cfg.Servers = map[string]ServerSpec{}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("ark/mcp: 校验配置：%w", err)
	}
	return &cfg, nil
}

// LoadConfig 读取 mcp.json。文件不存在返回空配置，不算错误。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{Version: 1, Servers: map[string]ServerSpec{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ark/mcp: 读取 %s：%w", path, err)
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s：%w", path, err)
	}
	return cfg, nil
}

// SaveConfig 原子写回 mcp.json。
func SaveConfig(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("ark/mcp: 配置不能为空")
	}
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("ark/mcp: 序列化配置：%w", err)
	}
	body = append(body, '\n')
	return writeConfigBytes(path, body)
}

// SaveConfigText 校验并原子写入原始配置文本。保留用户的字段顺序和
// 未知字段，适合应用内 JSON 编辑器；命令式修改请用 SaveConfig。
func SaveConfigText(path string, data []byte) error {
	if _, err := ParseConfig(data); err != nil {
		return err
	}
	return writeConfigBytes(path, data)
}

func writeConfigBytes(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ark/mcp: 创建配置目录：%w", err)
	}
	tmp, err := os.CreateTemp(dir, "mcp-*.json")
	if err != nil {
		return fmt.Errorf("ark/mcp: 创建临时配置：%w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ark/mcp: 设置配置权限：%w", err)
	}
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ark/mcp: 写入临时配置：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ark/mcp: 关闭临时配置：%w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("ark/mcp: 替换配置：%w", err)
	}
	cleanup = false
	return nil
}
