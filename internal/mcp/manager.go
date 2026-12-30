package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/mcptoolset"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

const (
	connectTimeout   = 30 * time.Second
	authorizeTimeout = 5 * time.Minute
)

type Status string

const (
	StatusDisabled   Status = "disabled"
	StatusConnecting Status = "connecting"
	StatusConnected  Status = "connected"
	StatusError      Status = "error"
	StatusNeedsAuth  Status = "needs_auth"
)

// ToolView 是给设置页展示的工具状态。
type ToolView struct {
	RawName     string // server 发布的原始工具名，mcp.json 的 tools 使用它
	ExposedName string // 模型看到的 mcp__<serverID>__<raw>
	Description string
	Enabled     bool
}

// ServerView 是给设置页展示的 server 状态。
type ServerView struct {
	ID        string
	Name      string
	Enabled   bool
	Status    Status
	Err       string
	Transport string
	Summary   string
	OAuth     bool // 是否启用 MCP OAuth
	NeedsAuth bool // 等待用户在浏览器中完成授权
	Tools     []ToolView
}

// Snapshot 是一轮对话开始时的不可变视图。Runner 用同一份快照同时决定
// MCP 工具集和技能的 mcp:<id> 依赖是否满足，避免两次读取之间状态变化。
type Snapshot struct {
	servers  []ServerView
	toolsets []adktool.Toolset
	byID     map[string]ServerView
}

func (s Snapshot) Servers() []ServerView {
	out := make([]ServerView, len(s.servers))
	copy(out, s.servers)
	return out
}

func (s Snapshot) Toolsets() []adktool.Toolset {
	out := make([]adktool.Toolset, len(s.toolsets))
	copy(out, s.toolsets)
	return out
}

// ServerAvailable 判断一个 server 是否可以满足技能的 mcp:<id> 依赖。
// 必须同时满足：已启用、已连接、至少有一个启用工具。
func (s Snapshot) ServerAvailable(id string) (bool, string) {
	v, ok := s.byID[id]
	if !ok {
		return false, "mcp:" + id + "（未配置）"
	}
	switch {
	case !v.Enabled:
		return false, "mcp:" + id + "（已关闭）"
	case v.Status == StatusConnecting:
		return false, "mcp:" + id + "（连接中）"
	case v.Status == StatusError:
		return false, "mcp:" + id + "（连接失败：" + v.Err + "）"
	case v.Status == StatusNeedsAuth:
		return false, "mcp:" + id + "（需要先授权）"
	case v.Status != StatusConnected:
		return false, "mcp:" + id + "（未连接）"
	}
	for _, t := range v.Tools {
		if t.Enabled {
			return true, ""
		}
	}
	return false, "mcp:" + id + "（没有启用的工具）"
}

type fileStamp struct {
	modTime time.Time
	size    int64
}

type serverState struct {
	id        string
	spec      ServerSpec
	status    Status
	err       error
	ts        adktool.Toolset
	closer    io.Closer
	baseTools []adktool.Tool
	tools     []ToolView
	cancel    context.CancelFunc
}

// Manager 持有 MCP 连接和 mcp.json 状态。生命周期与 Ark 应用一致。
type Manager struct {
	mu      sync.Mutex
	path    string
	cfg     *Config
	stamp   fileStamp
	servers map[string]*serverState
	wg      sync.WaitGroup

	// guard 审批守卫；NewManager 默认创建一个不落盘的临时守卫，避免绕过审批。
	guard *approval.Guard

	// oauth 管理 OAuth 本地回调与凭据；只在显式 SetOAuthBroker 后可用。
	oauth *OAuthBroker

	// transportFor 是测试替身入口；生产环境为 nil，使用 buildTransport。
	transportFor func(ServerSpec) (mcpsdk.Transport, error)
}

func NewManager(path string, guards ...*approval.Guard) *Manager {
	var guard *approval.Guard
	for _, g := range guards {
		if g != nil {
			guard = g
			break
		}
	}
	if guard == nil {
		// 未显式传入时，沿用与 mcp.json 同目录的 allowlist.json 持久化规则，
		// 并保护同目录下的全部控制面文件。
		paths := config.Paths{}
		if path != "" {
			paths.RootDir = filepath.Dir(path)
		}
		guard, _ = approval.NewGuard(paths.AllowlistFile(), approval.WithProtectedPaths(paths.ControlFiles()...))
	}
	return &Manager{
		path:    path,
		cfg:     &Config{Version: 1, Servers: map[string]ServerSpec{}},
		servers: map[string]*serverState{},
		guard:   guard,
	}
}

// SetGuard 替换全局审批守卫。应用启动时应直接把持久化 Guard 传给 NewManager；
// 该方法是兼容入口，传入 nil 会被忽略。
func (m *Manager) SetGuard(guard *approval.Guard) {
	if m == nil || guard == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.guard = guard
}

// SetOAuthBroker 注入 OAuth 回调与凭据服务；应在 Start 之前调用。
func (m *Manager) SetOAuthBroker(broker *OAuthBroker) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.oauth = broker
}

// Start 读取 mcp.json 并异步连接所有 enabled server。
func (m *Manager) Start(ctx context.Context) error {
	cfg, stamp, err := m.readConfigWithStamp()
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.stamp = stamp
	for id, spec := range cfg.Servers {
		if spec.IsEnabled() {
			m.launchLocked(id, spec)
		}
	}
	m.mu.Unlock()
	return nil
}

// RefreshIfChanged 在 mcp.json 发生变化时重载；没变化不做任何事。
func (m *Manager) RefreshIfChanged(ctx context.Context) error {
	st, err := os.Stat(m.path)
	if errors.Is(err, os.ErrNotExist) {
		m.mu.Lock()
		hasStamp := m.stamp != (fileStamp{})
		m.mu.Unlock()
		if !hasStamp {
			return nil
		}
		return m.Reload(ctx)
	}
	if err != nil {
		return fmt.Errorf("ark/mcp: 读取 %s：%w", m.path, err)
	}
	current := fileStamp{modTime: st.ModTime(), size: st.Size()}
	m.mu.Lock()
	same := m.stamp == current
	m.mu.Unlock()
	if same {
		return nil
	}
	return m.Reload(ctx)
}

// Reload 强制重新读取 mcp.json 并同步连接状态。解析失败时保留旧配置和旧连接。
func (m *Manager) Reload(ctx context.Context) error {
	cfg, stamp, err := m.readConfigWithStamp()
	if err != nil {
		return err
	}
	m.applyConfig(cfg, stamp)
	return nil
}

func (m *Manager) readConfigWithStamp() (*Config, fileStamp, error) {
	cfg, err := LoadConfig(m.path)
	if err != nil {
		return nil, fileStamp{}, err
	}
	info, err := os.Stat(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, fileStamp{}, nil
	}
	if err != nil {
		return nil, fileStamp{}, fmt.Errorf("ark/mcp: 读取 %s：%w", m.path, err)
	}
	return cfg, fileStamp{modTime: info.ModTime(), size: info.Size()}, nil
}

func (m *Manager) applyConfig(cfg *Config, stamp fileStamp) {
	m.mu.Lock()
	oldCfg := m.cfg
	if oldCfg == nil {
		oldCfg = &Config{Servers: map[string]ServerSpec{}}
	}

	var toClose []*serverState
	for id, st := range m.servers {
		newSpec, ok := cfg.Servers[id]
		oldSpec, oldOK := oldCfg.Servers[id]
		restart := !ok || !newSpec.IsEnabled() || !oldOK || needsRestart(oldSpec, newSpec)
		if restart {
			delete(m.servers, id)
			if st.cancel != nil {
				st.cancel()
			}
			toClose = append(toClose, st)
		} else {
			st.spec = newSpec
		}
	}

	m.cfg = cfg
	m.stamp = stamp
	for id, spec := range cfg.Servers {
		if !spec.IsEnabled() {
			continue
		}
		if _, ok := m.servers[id]; ok {
			continue
		}
		m.launchLocked(id, spec)
	}
	m.mu.Unlock()

	for _, st := range toClose {
		closeServerState(st)
	}
}

func needsRestart(oldSpec, newSpec ServerSpec) bool {
	return oldSpec.Transport != newSpec.Transport ||
		oldSpec.Command != newSpec.Command ||
		!slices.Equal(oldSpec.Args, newSpec.Args) ||
		!maps.Equal(oldSpec.Env, newSpec.Env) ||
		oldSpec.URL != newSpec.URL ||
		!maps.Equal(oldSpec.Headers, newSpec.Headers) ||
		!sameAuth(oldSpec.Auth, newSpec.Auth)
}

func (m *Manager) launchLocked(id string, spec ServerSpec) {
	timeout := connectTimeout
	if m.oauth != nil && m.oauth.isInteractive(id) {
		timeout = authorizeTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	st := &serverState{
		id:     id,
		spec:   spec,
		status: StatusConnecting,
		cancel: cancel,
	}
	m.servers[id] = st
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.connect(ctx, st)
	}()
}

func (m *Manager) connect(ctx context.Context, st *serverState) {
	defer st.cancel()

	if st.spec.IsOAuthEnabled() {
		if m.oauth == nil {
			m.fail(st, errors.New("OAuth 服务未初始化"))
			return
		}
		// 没有已存 token 且不是用户主动发起的授权：只标记待授权，绝不在启动时弹浏览器。
		if !m.oauth.hasToken(st.id) && !m.oauth.isInteractive(st.id) {
			m.setStatus(st, StatusNeedsAuth, errAuthRequired)
			return
		}
	}

	build := func(s ServerSpec) (mcpsdk.Transport, error) {
		return buildTransport(st.id, s, m.oauth)
	}
	if m.transportFor != nil {
		build = m.transportFor
	}
	transport, err := build(st.spec)
	if err != nil {
		m.fail(st, err)
		return
	}
	ts, err := mcptoolset.New(mcptoolset.Config{Transport: transport})
	if err != nil {
		m.failOrNeedsAuth(st, err)
		return
	}
	closer, _ := ts.(io.Closer)

	tools, err := ts.Tools(listContext{Context: ctx})
	if err != nil {
		closeCloser(closer)
		m.failOrNeedsAuth(st, err)
		return
	}
	views, _, err := buildToolViews(st.id, tools)
	if err != nil {
		closeCloser(closer)
		m.fail(st, err)
		return
	}

	m.mu.Lock()
	if m.servers[st.id] != st {
		m.mu.Unlock()
		closeCloser(closer)
		return
	}
	st.status = StatusConnected
	st.err = nil
	st.ts = ts
	st.closer = closer
	st.baseTools = tools
	st.tools = views

	// 首次连接：把当时发现的工具名物化到 mcp.json，后续新增工具默认关闭。
	if spec, ok := m.cfg.Servers[st.id]; ok && spec.Tools == nil {
		names := make([]string, 0, len(views))
		for _, v := range views {
			names = append(names, v.RawName)
		}
		spec.Tools = &names
		m.cfg.Servers[st.id] = spec
		st.spec = spec
		if err := SaveConfig(m.path, m.cfg); err != nil {
			log.Printf("ark/mcp: 写回首次工具列表失败：%v", err)
		} else {
			m.stamp = fileStampFor(m.path)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) fail(st *serverState, err error) {
	m.setStatus(st, StatusError, err)
}

func (m *Manager) failOrNeedsAuth(st *serverState, err error) {
	if errors.Is(err, errAuthRequired) {
		m.setStatus(st, StatusNeedsAuth, err)
		return
	}
	m.fail(st, err)
}

func (m *Manager) setStatus(st *serverState, status Status, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers[st.id] != st {
		return
	}
	st.status = status
	st.err = err
}

func buildToolViews(serverID string, tools []adktool.Tool) ([]ToolView, map[string]string, error) {
	views := make([]ToolView, 0, len(tools))
	exposed := make(map[string]string, len(tools))
	seen := make(map[string]string, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
		raw := t.Name()
		if _, ok := t.(runnableMCPTool); !ok {
			return nil, nil, fmt.Errorf("ark/mcp: server %q 的工具 %q 不支持调用", serverID, raw)
		}
		name, err := exposedToolName(serverID, raw)
		if err != nil {
			return nil, nil, fmt.Errorf("ark/mcp: server %q: %w", serverID, err)
		}
		if prev, ok := seen[name]; ok {
			return nil, nil, fmt.Errorf("ark/mcp: server %q 的工具 %q 与 %q 暴露名冲突", serverID, raw, prev)
		}
		seen[name] = raw
		views = append(views, ToolView{
			RawName:     raw,
			ExposedName: name,
			Description: t.Description(),
		})
		exposed[raw] = name
	}
	sort.Slice(views, func(i, j int) bool { return views[i].RawName < views[j].RawName })
	return views, exposed, nil
}

// Snapshot 返回当前状态。构建工具集只读内存缓存，不发起 tools/list 网络请求。
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	ids := make([]string, 0, len(m.cfg.Servers))
	for id := range m.cfg.Servers {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var snap Snapshot
	for _, id := range ids {
		spec := m.cfg.Servers[id]
		st := m.servers[id]

		view := ServerView{
			ID: id, Name: spec.Name, Enabled: spec.IsEnabled(),
			Transport: spec.Transport, Summary: serverSummary(spec),
			OAuth: spec.IsOAuthEnabled(),
		}
		if view.Name == "" {
			view.Name = id
		}
		switch {
		case !spec.IsEnabled():
			view.Status = StatusDisabled
		case st == nil:
			view.Status = StatusConnecting
		default:
			view.Status = st.status
			if st.err != nil {
				view.Err = st.err.Error()
			}
		}
		view.NeedsAuth = view.Enabled && view.OAuth && (st == nil || st.status == StatusNeedsAuth)

		var tools []ToolView
		if st != nil && st.status == StatusConnected {
			tools = append(tools, st.tools...)
		} else if spec.Tools != nil {
			// 未连接或已关闭时，至少展示配置里记载的启用工具名。
			for _, raw := range *spec.Tools {
				if name, err := exposedToolName(id, raw); err == nil {
					tools = append(tools, ToolView{RawName: raw, ExposedName: name})
				}
			}
		}
		for i := range tools {
			tools[i].Enabled = spec.IsToolEnabled(tools[i].RawName)
		}
		sort.Slice(tools, func(i, j int) bool { return tools[i].RawName < tools[j].RawName })
		view.Tools = tools
		snap.servers = append(snap.servers, view)

		enabledCount := 0
		for _, t := range tools {
			if t.Enabled {
				enabledCount++
			}
		}
		if spec.IsEnabled() && view.Status == StatusConnected && st != nil && st.ts != nil && enabledCount > 0 {
			exposed := make(map[string]string, len(st.tools))
			for _, tv := range st.tools {
				exposed[tv.RawName] = tv.ExposedName
			}
			var enabled map[string]bool
			if spec.Tools != nil {
				enabled = make(map[string]bool, len(*spec.Tools))
				for _, raw := range *spec.Tools {
					enabled[raw] = true
				}
			}
			ts := newServerToolset(id, st.baseTools, exposed, enabled)
			snap.toolsets = append(snap.toolsets, arktool.WrapToolset(ts, m.guard))
		}
	}
	snap.byID = make(map[string]ServerView, len(snap.servers))
	for _, v := range snap.servers {
		snap.byID[v.ID] = v
	}
	return snap
}

func serverSummary(spec ServerSpec) string {
	if spec.Transport == "http" {
		return spec.URL
	}
	parts := make([]string, 0, len(spec.Args)+1)
	if spec.Command != "" {
		parts = append(parts, spec.Command)
	}
	parts = append(parts, spec.Args...)
	return strings.Join(parts, " ")
}

func (m *Manager) SetServerEnabled(_ context.Context, id string, enabled bool) error {
	m.mu.Lock()
	spec, ok := m.cfg.Servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: 未知 server %q", id)
	}
	oldEnabled := spec.Enabled
	spec.Enabled = &enabled
	m.cfg.Servers[id] = spec
	if err := SaveConfig(m.path, m.cfg); err != nil {
		spec.Enabled = oldEnabled
		m.cfg.Servers[id] = spec
		m.mu.Unlock()
		return err
	}
	m.stamp = fileStampFor(m.path)

	var toClose []*serverState
	if !enabled {
		if st := m.servers[id]; st != nil {
			delete(m.servers, id)
			if st.cancel != nil {
				st.cancel()
			}
			toClose = append(toClose, st)
		}
	} else if m.servers[id] == nil {
		m.launchLocked(id, spec)
	}
	m.mu.Unlock()

	for _, st := range toClose {
		closeServerState(st)
	}
	return nil
}

func (m *Manager) SetToolEnabled(_ context.Context, id, rawTool string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	spec, ok := m.cfg.Servers[id]
	if !ok {
		return fmt.Errorf("ark/mcp: 未知 server %q", id)
	}
	st := m.servers[id]
	if st == nil || len(st.tools) == 0 {
		return fmt.Errorf("ark/mcp: server %q 尚未连接，无法切换工具", id)
	}
	if !slices.ContainsFunc(st.tools, func(v ToolView) bool { return v.RawName == rawTool }) {
		return fmt.Errorf("ark/mcp: server %q 没有工具 %q", id, rawTool)
	}

	oldTools := spec.Tools
	list := make([]string, 0)
	if spec.Tools == nil {
		for _, v := range st.tools {
			list = append(list, v.RawName)
		}
	} else {
		list = append(list, (*spec.Tools)...)
	}
	if enabled {
		if !slices.Contains(list, rawTool) {
			list = append(list, rawTool)
		}
	} else {
		list = slices.DeleteFunc(list, func(s string) bool { return s == rawTool })
	}
	spec.Tools = &list
	m.cfg.Servers[id] = spec
	if err := SaveConfig(m.path, m.cfg); err != nil {
		spec.Tools = oldTools
		m.cfg.Servers[id] = spec
		return err
	}
	m.stamp = fileStampFor(m.path)
	return nil
}

// IsServerReady 实现 skill.MCPProvider：server 需要启用、连接成功，
// 并且至少有一个启用的工具。
func (m *Manager) IsServerReady(serverName string) bool {
	if m == nil {
		return false
	}
	ok, _ := m.Snapshot().ServerAvailable(serverName)
	return ok
}

// RenderSkillCatalog 实现 skill.MCPProvider：为指定的 server ID 生成已启用
// 工具的 Markdown 目录。server 必须已连接；没有启用工具的 server 会被跳过。
// 目前没有 standalone_confirm 策略，只按 tools 白名单过滤。
func (m *Manager) RenderSkillCatalog(serverNames ...string) string {
	if m == nil || len(serverNames) == 0 {
		return ""
	}
	snap := m.Snapshot()
	var b strings.Builder
	seen := make(map[string]bool, len(serverNames))
	for _, id := range serverNames {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		v, ok := snap.byID[id]
		if !ok || !v.Enabled || v.Status != StatusConnected {
			continue
		}
		if ready, _ := snap.ServerAvailable(id); !ready {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("## MCP 工具\n")
		}
		b.WriteString("\n### " + id)
		if v.Name != "" && v.Name != id {
			b.WriteString("（" + v.Name + "）")
		}
		b.WriteString("\n\n")
		for _, t := range v.Tools {
			if !t.Enabled {
				continue
			}
			name := t.ExposedName
			if name == "" {
				name = t.RawName
			}
			b.WriteString("- `" + name + "`")
			if desc := strings.Join(strings.Fields(t.Description), " "); desc != "" {
				b.WriteString("：" + desc)
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// ServerConfig 返回某个 server 当前保存的完整配置，供编辑表单回填。
func (m *Manager) ServerConfig(id string) (ServerSpec, bool) {
	if m == nil {
		return ServerSpec{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg == nil {
		return ServerSpec{}, false
	}
	spec, ok := m.cfg.Servers[id]
	return spec, ok
}

// SaveServer 新增（create=true）或更新一个 server，并同步当前连接。
//
// 编辑时保留原来的 tools 白名单和未知字段；新增时 tools 为空（nil），
// 首次连接成功后由 Manager 把发现的工具物化进去。
func (m *Manager) SaveServer(_ context.Context, id string, spec ServerSpec, create bool) error {
	if err := spec.Validate(id); err != nil {
		return err
	}
	if spec.Enabled == nil {
		enabled := true
		spec.Enabled = &enabled
	}

	m.mu.Lock()
	if m.cfg == nil {
		m.cfg = &Config{Version: 1, Servers: map[string]ServerSpec{}}
	}
	if m.cfg.Servers == nil {
		m.cfg.Servers = map[string]ServerSpec{}
	}
	oldSpec, existed := m.cfg.Servers[id]
	if create && existed {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: server %q 已存在", id)
	}
	if !create && !existed {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: 未知 server %q", id)
	}
	if existed {
		spec.Tools = oldSpec.Tools
		spec.extra = oldSpec.extra
	} else {
		spec.Tools = nil
		spec.extra = nil
	}

	m.cfg.Servers[id] = spec
	if err := SaveConfig(m.path, m.cfg); err != nil {
		if existed {
			m.cfg.Servers[id] = oldSpec
		} else {
			delete(m.cfg.Servers, id)
		}
		m.mu.Unlock()
		return err
	}
	m.stamp = fileStampFor(m.path)

	var toClose []*serverState
	if st := m.servers[id]; st != nil {
		restart := !spec.IsEnabled() || needsRestart(oldSpec, spec)
		if restart {
			delete(m.servers, id)
			if st.cancel != nil {
				st.cancel()
			}
			toClose = append(toClose, st)
		} else {
			st.spec = spec
		}
	}
	if spec.IsEnabled() && m.servers[id] == nil {
		m.launchLocked(id, spec)
	}
	m.mu.Unlock()

	for _, st := range toClose {
		closeServerState(st)
	}
	return nil
}

// DescribeTool 把模型可见的 MCP 工具名还原为 server 与原始工具名，供界面展示。
func (m *Manager) DescribeTool(exposed string) (serverID, rawTool string, ok bool) {
	if m == nil {
		return "", "", false
	}
	for _, server := range m.Snapshot().servers {
		for _, tool := range server.Tools {
			if tool.ExposedName == exposed {
				return server.ID, tool.RawName, true
			}
		}
	}
	return "", "", false
}

// Reconnect 关闭一个 server 的现有连接并重新连接；用于设置页的手动重连/刷新工具。
func (m *Manager) Reconnect(_ context.Context, id string) error {
	m.mu.Lock()
	spec, ok := m.cfg.Servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: 未知 server %q", id)
	}
	if !spec.IsEnabled() {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: server %q 已关闭", id)
	}
	var old *serverState
	if st := m.servers[id]; st != nil {
		delete(m.servers, id)
		if st.cancel != nil {
			st.cancel()
		}
		old = st
	}
	m.launchLocked(id, spec)
	m.mu.Unlock()
	if old != nil {
		closeServerState(old)
	}
	return nil
}

// Authorize 为用户主动发起的 OAuth 授权：打开浏览器完成一次授权码流程，
// 成功后 token 已持久化，连接也会进入 StatusConnected。
// 自动连接路径永远不会调用本方法，因此启动 Ark 不会弹出授权页面。
func (m *Manager) Authorize(ctx context.Context, id string) error {
	if m == nil || m.oauth == nil {
		return errors.New("ark/mcp: OAuth 服务未初始化")
	}
	m.mu.Lock()
	spec, ok := m.cfg.Servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: 未知 server %q", id)
	}
	if !spec.IsEnabled() {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: server %q 已关闭", id)
	}
	if !spec.IsOAuthEnabled() {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: server %q 未启用 OAuth", id)
	}
	if m.oauth.isInteractive(id) {
		m.mu.Unlock()
		return fmt.Errorf("ark/mcp: server %q 正在授权中", id)
	}
	m.mu.Unlock()

	authCtx, cancel := context.WithTimeout(ctx, authorizeTimeout)
	defer cancel()
	endInteractive := m.oauth.beginInteractive(id, authCtx)
	defer endInteractive()

	if err := m.Reconnect(authCtx, id); err != nil {
		return err
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		m.mu.Lock()
		st := m.servers[id]
		status := StatusConnecting
		errText := ""
		if st != nil {
			status = st.status
			if st.err != nil {
				errText = st.err.Error()
			}
		}
		m.mu.Unlock()
		switch status {
		case StatusConnected:
			return nil
		case StatusError, StatusNeedsAuth:
			return fmt.Errorf("ark/mcp: 授权失败：%s", errText)
		}
		select {
		case <-authCtx.Done():
			return authCtx.Err()
		case <-ticker.C:
		}
	}
}

// Close 关闭所有连接并等待连接 goroutine 结束。
func (m *Manager) Close() error {
	m.mu.Lock()
	states := make([]*serverState, 0, len(m.servers))
	for id, st := range m.servers {
		if st.cancel != nil {
			st.cancel()
		}
		states = append(states, st)
		delete(m.servers, id)
	}
	broker := m.oauth
	m.mu.Unlock()

	for _, st := range states {
		closeServerState(st)
	}
	m.wg.Wait()
	if broker != nil {
		_ = broker.Close()
	}
	return nil
}

func closeServerState(st *serverState) {
	if st == nil {
		return
	}
	closeCloser(st.closer)
}

func closeCloser(c io.Closer) {
	if c != nil {
		_ = c.Close()
	}
}

func fileStampFor(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{modTime: info.ModTime(), size: info.Size()}
}
