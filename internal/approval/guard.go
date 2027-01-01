package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Guard 管理工具调用的 Allow/Deny 权限决策与多层白名单/黑名单存储
type Guard struct {
	mu             sync.RWMutex
	filePath       string
	protectedPaths []string          // 除 allowlist.json 外的控制面保护文件
	alwaysRules    []Rule            // 持久化规则（allowlist.json）
	trustedRoots   []string          // 路径可信根（规范化后的绝对路径）
	sessionRules   map[string][]Rule // 内存会话级规则：sessionID -> []Rule

	watcher *fsnotify.Watcher // 文件变更监听器；未调用 Watch 时为空
	done    chan struct{}     // 监听协程退出信号
}

// Option 配置 Guard 的附加行为。
type Option func(*Guard)

// WithProtectedPaths 追加受保护的控制面文件路径。
// 调用方应传入 config.Paths.ControlFiles()，使策略、凭据与数据库文件在所有工具
// （含 MCP 工具与 shell 命令）上都受到与 allowlist.json 同等的保护。
func WithProtectedPaths(paths ...string) Option {
	return func(g *Guard) {
		for _, p := range paths {
			if strings.TrimSpace(p) != "" {
				g.protectedPaths = append(g.protectedPaths, p)
			}
		}
	}
}

// NewGuard 初始化 Guard 并从 filePath 加载持久化规则（若文件不存在则正常初始化空列表）
func NewGuard(filePath string, opts ...Option) (*Guard, error) {
	g := &Guard{
		filePath:     filePath,
		sessionRules: make(map[string][]Rule),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	if err := g.load(); err != nil {
		return nil, fmt.Errorf("load allowlist failed: %w", err)
	}
	return g, nil
}

// Evaluate 对工具调用进行权限评估，只认规则，不接收 skipConfirm / 只读标志：
// 1. 全局、会话 Deny 规则（最高优先级，Deny Overrides Allow）
// 2. 全局、会话 Allow 规则（显式免审，含用户决策落盘的规则）
// 3. 未命中任何规则时默认返回 DecisionAsk
func (g *Guard) Evaluate(sessionID, toolName string, rawArgs any) Decision {
	args := ToArgsMap(rawArgs)

	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.checkDenyLocked(sessionID, toolName, args) {
		return DecisionDeny
	}
	for _, rules := range [][]Rule{g.alwaysRules, g.sessionRules[sessionID]} {
		for _, r := range rules {
			if r.Effect == ActionAllow && matchRule(r, toolName, args) {
				return DecisionAllow
			}
		}
	}
	return DecisionAsk
}

// CheckDeny 只检查全局与会话 Deny 规则，用于内置工具的前置红线校验；
// 它不会触发 Ask，也不受 Allow 规则影响。
func (g *Guard) CheckDeny(sessionID, toolName string, rawArgs any) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.checkDenyLocked(sessionID, toolName, ToArgsMap(rawArgs))
}

func (g *Guard) checkDenyLocked(sessionID, toolName string, args map[string]any) bool {
	for _, rules := range [][]Rule{g.alwaysRules, g.sessionRules[sessionID]} {
		for _, r := range rules {
			if r.Effect == ActionDeny && matchRule(r, toolName, args) {
				return true
			}
		}
	}
	return false
}

// RecordDecision 记录用户在审批卡片中的「允许」决策（支持 Once/Session/Always）。
// 拒绝只影响当前调用，不落盘为 deny 规则：deny 属于人工维护的安全策略，
// 只能由 allowlist.json 或 AddAlwaysRule 写入。
// 持久化规则必须绑定 ruleScope：要么带参数级 Constraints，要么显式声明 Unconstrained，
// 防止一次条件审批被落盘为整工具放行。
func (g *Guard) RecordDecision(action Action, scope Scope, sessionID, toolName string, ruleScope RuleScope) error {
	if action != ActionAllow {
		return errors.New("approval: only allow decisions can be persisted; deny rules are operator-maintained")
	}
	if scope != ScopeOnce && scope != ScopeSession && scope != ScopeAlways {
		return fmt.Errorf("invalid scope: %q", scope)
	}

	// 单次允许或单次拒绝（ScopeOnce）无需存入内存或磁盘，由当前 Resume 流程直接消费
	if scope == ScopeOnce {
		return nil
	}
	if ruleScope.Constraints == nil && !ruleScope.Unconstrained {
		return errors.New("approval: persistent decision requires constraints or explicit unconstrained scope")
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	newRule := Rule{
		Effect:      action,
		ToolName:    toolName,
		Constraints: ruleScope.Constraints,
		GrantedAt:   time.Now(),
	}

	switch scope {
	case ScopeSession:
		if sessionID == "" {
			return errors.New("sessionID is required for session scope")
		}
		g.sessionRules[sessionID] = upsertRule(g.sessionRules[sessionID], newRule)

	case ScopeAlways:
		// 仅替换同工具、同参数范围的旧规则，不影响其他带约束规则或无约束工具级规则
		g.alwaysRules = upsertRule(g.alwaysRules, newRule)

		// 若设置为永久拒绝，同时清理当前会话中同范围的临时规则，保证立即生效
		if action == ActionDeny && sessionID != "" {
			g.sessionRules[sessionID] = removeRuleByScope(g.sessionRules[sessionID], newRule)
		}

		if err := g.saveLocked(); err != nil {
			return fmt.Errorf("persist allowlist failed: %w", err)
		}
	}

	return nil
}

// --- 控制面保护：策略、凭据与数据库只允许人工维护 ---

// ProtectedFilePath 返回本 Guard 的策略文件路径（规范化后）；空路径表示未启用文件持久化。
func (g *Guard) ProtectedFilePath() string {
	if g == nil || g.filePath == "" {
		return ""
	}
	return canonicalControlPath(g.filePath)
}

// ControlRootDir 返回受保护控制面文件所在目录（规范化后）。
func (g *Guard) ControlRootDir() string {
	if roots := g.controlRootVariants(); len(roots) > 0 {
		return canonicalControlPath(roots[0])
	}
	return ""
}

// ProtectedPaths 返回所有受保护控制面文件的规范化路径。
func (g *Guard) ProtectedPaths() []string {
	variants := g.protectedPathVariants()
	seen := make(map[string]struct{}, len(variants))
	var res []string
	for _, want := range variants {
		canonical := canonicalControlPath(want)
		if canonical == "" {
			continue
		}
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		res = append(res, canonical)
	}
	return res
}

// IsProtectedPath 报告 raw 是否指向受保护的控制面文件（allowlist.json 及
// WithProtectedPaths 传入的清单）。对 ~、相对路径与符号链接做规范化后再比较，
// 防止通过等价路径改写策略、凭据或数据库。
func (g *Guard) IsProtectedPath(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	variants := g.protectedPathVariants()
	if len(variants) == 0 {
		return false
	}
	got := canonicalControlPath(raw)
	for _, want := range variants {
		if got == canonicalControlPath(want) {
			return true
		}
	}
	// 相对路径可能以主目录为基准（如 .myark/policy.json），此时按文件名兜底；
	// 绝对路径仍按精确路径比较，避免误伤用户工作区里的同名文件。
	if !filepath.IsAbs(raw) && !strings.HasPrefix(raw, "~") {
		if _, ok := g.protectedBaseNames()[filepath.Base(filepath.Clean(raw))]; ok {
			return true
		}
	}
	return false
}

// CheckProtectedArgs 递归检查工具入参中是否出现受保护控制面文件引用（含 shell 命令片段）。
// 供 ManagedTool 对所有工具做控制面兜底，避免 MCP 或手写工具绕过文件工具的路径校验。
func (g *Guard) CheckProtectedArgs(args any) bool {
	variants := g.protectedPathVariants()
	if len(variants) == 0 {
		return false
	}
	return g.checkProtectedArg(args, variants, g.protectedBaseNames(), false)
}

func (g *Guard) checkProtectedArg(args any, variants []string, baseNames map[string]struct{}, allowRelative bool) bool {
	switch v := args.(type) {
	case nil:
		return false
	case string:
		return controlStringMentionsProtected(v, variants, baseNames, allowRelative)
	case map[string]any:
		for key, value := range v {
			if g.checkProtectedArg(value, variants, baseNames, allowRelative || isControlPathArgKey(key)) {
				return true
			}
		}
	case []any:
		for _, value := range v {
			if g.checkProtectedArg(value, variants, baseNames, allowRelative) {
				return true
			}
		}
	default:
		if m := ToArgsMap(args); m != nil {
			return g.checkProtectedArg(m, variants, baseNames, allowRelative)
		}
	}
	return false
}

// isControlPathArgKey 区分路径/命令类参数与普通文本参数：
// 只有路径与命令类参数才按受保护文件名做相对路径兜底，避免正文里出现同名词语被误拦。
func isControlPathArgKey(key string) bool {
	lower := strings.ToLower(key)
	switch lower {
	case "path", "file", "filepath", "filename", "target", "cwd", "dir", "directory",
		"src", "dst", "source", "destination", "command", "cmd", "script", "pattern", "query":
		return true
	}
	return strings.HasSuffix(lower, "_path") || strings.HasSuffix(lower, "_file")
}

// CheckProtectedCommand 检查 shell 命令是否触及受保护的控制面文件或其所在目录；
// 除完整路径与 ~ 形式外，还识别相对文件名与 cd 到控制面目录后再操作的情况。
func (g *Guard) CheckProtectedCommand(command, cwd string) bool {
	variants := g.protectedPathVariants()
	if len(variants) == 0 {
		return false
	}
	if controlStringMentionsProtected(command, variants, g.protectedBaseNames(), true) {
		return true
	}
	roots := g.controlRootVariants()
	if len(roots) > 0 && controlStringMentionsProtected(command, roots, nil, false) {
		return true
	}
	if cwd == "" {
		return false
	}
	resolvedCwd := canonicalControlPath(cwd)
	for _, root := range roots {
		if resolvedCwd == canonicalControlPath(root) {
			return true
		}
	}
	return false
}

// protectedPathVariants 收集所有受保护文件的等价写法（符号链接解析前后、绝对路径、~ 形式），
// 避免 /var 与 /private/var 这类路径别名导致字符串检查漏判。
func (g *Guard) protectedPathVariants() []string {
	if g == nil {
		return nil
	}
	var variants []string
	for _, p := range append([]string{g.filePath}, g.protectedPaths...) {
		variants = appendUnique(variants, pathVariants(p)...)
	}
	return variants
}

// controlRootVariants 收集受保护控制面文件所在目录的等价写法。
func (g *Guard) controlRootVariants() []string {
	if g == nil {
		return nil
	}
	dirs := make(map[string]struct{})
	for _, p := range append([]string{g.filePath}, g.protectedPaths...) {
		if strings.TrimSpace(p) == "" {
			continue
		}
		dirs[filepath.Dir(p)] = struct{}{}
	}
	sorted := slices.Sorted(maps.Keys(dirs))
	var variants []string
	for _, dir := range sorted {
		variants = appendUnique(variants, pathVariants(dir)...)
	}
	return variants
}

// protectedBaseNames 返回受保护文件的文件名集合，用于识别相对写法。
func (g *Guard) protectedBaseNames() map[string]struct{} {
	names := make(map[string]struct{})
	if g == nil {
		return names
	}
	for _, p := range append([]string{g.filePath}, g.protectedPaths...) {
		if strings.TrimSpace(p) == "" {
			continue
		}
		names[filepath.Base(filepath.Clean(p))] = struct{}{}
	}
	return names
}

func pathVariants(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	canonical := canonicalControlPath(raw)
	cleaned := filepath.Clean(raw)
	out := []string{canonical, cleaned}
	if abs, err := filepath.Abs(cleaned); err == nil {
		out = append(out, abs)
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, candidate := range []string{canonical, cleaned} {
			if rel, err := filepath.Rel(home, candidate); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				out = append(out, "~/"+filepath.ToSlash(rel))
			}
		}
	}
	return appendUnique(nil, out...)
}

func appendUnique(dst []string, items ...string) []string {
	for _, s := range items {
		if s == "" {
			continue
		}
		found := false
		for _, existing := range dst {
			if existing == s {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, s)
		}
	}
	return dst
}

func controlStringMentionsProtected(s string, variants []string, baseNames map[string]struct{}, allowRelative bool) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	canonical := canonicalControlPath(s)
	for _, want := range variants {
		if canonical == canonicalControlPath(want) || strings.Contains(s, want) {
			return true
		}
	}
	return allowRelative && mentionsRelativeProtectedToken(s, baseNames)
}

var controlTokenSeparators = func(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '"', '\'', ';', '|', '&', '>', '<', '(', ')', '`', '$':
		return true
	}
	return false
}

func mentionsRelativeProtectedToken(s string, baseNames map[string]struct{}) bool {
	if len(baseNames) == 0 {
		return false
	}
	for _, token := range strings.FieldsFunc(s, controlTokenSeparators) {
		token = strings.Trim(token, ".,:;")
		if token == "" || strings.HasPrefix(token, "~") || filepath.IsAbs(token) {
			continue
		}
		if _, ok := baseNames[filepath.Base(filepath.Clean(token))]; ok {
			return true
		}
	}
	return false
}

func canonicalControlPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
		}
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return filepath.Clean(raw)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(parent, filepath.Base(abs))
	}
	return abs
}

// ClearSession 在桌面端关闭对话或重置会话时清理内存规则，防止内存泄漏
func (g *Guard) ClearSession(sessionID string) {
	if sessionID == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.sessionRules, sessionID)
}

// --- 桌面端设置页管理接口 ---

// ListAlwaysRules 返回当前所有持久化规则副本（供设置界面展示）
func (g *Guard) ListAlwaysRules() []Rule {
	g.mu.RLock()
	defer g.mu.RUnlock()

	res := make([]Rule, len(g.alwaysRules))
	copy(res, g.alwaysRules)
	return res
}

// AddAlwaysRule 手动添加一条持久化规则（支持配置带 Constraints 的高级规则）
func (g *Guard) AddAlwaysRule(rule Rule) error {
	if rule.ToolName == "" {
		return errors.New("tool_name cannot be empty")
	}
	if rule.Effect != ActionAllow && rule.Effect != ActionDeny {
		return fmt.Errorf("invalid effect: %q", rule.Effect)
	}
	if rule.GrantedAt.IsZero() {
		rule.GrantedAt = time.Now()
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.alwaysRules = upsertRule(g.alwaysRules, rule)
	return g.saveLocked()
}

// RevokeAlwaysRule 移除指定工具的全局无约束规则，并立即刷新 allowlist.json
func (g *Guard) RevokeAlwaysRule(toolName string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.alwaysRules = removeToolRule(g.alwaysRules, toolName)
	return g.saveLocked()
}

// DeleteAlwaysRuleByIndex 按切片下标删除特定规则（适用于带 Constraints 的细粒度规则管理）
func (g *Guard) DeleteAlwaysRuleByIndex(index int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if index < 0 || index >= len(g.alwaysRules) {
		return fmt.Errorf("rule index %d out of range", index)
	}
	g.alwaysRules = append(g.alwaysRules[:index], g.alwaysRules[index+1:]...)
	return g.saveLocked()
}

// --- 内部辅助方法 ---

// constraintsKey 生成参数约束的规范签名，用于判断两条规则是否覆盖同一范围。
func constraintsKey(c *Constraints) string {
	if c == nil {
		return "null"
	}
	// encoding/json 对 map key 排序，相同约束的序列化结果稳定。
	data, err := json.Marshal(c)
	if err != nil {
		return fmt.Sprint(c)
	}
	return string(data)
}

// upsertRule 按工具名 + 参数范围替换旧规则，保留其他细粒度规则。
func upsertRule(rules []Rule, newRule Rule) []Rule {
	filtered := removeRuleByScope(rules, newRule)
	return append(filtered, newRule)
}

func removeRuleByScope(rules []Rule, target Rule) []Rule {
	key := constraintsKey(target.Constraints)
	var filtered []Rule
	for _, r := range rules {
		if r.ToolName == target.ToolName && constraintsKey(r.Constraints) == key {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

// removeToolRule 仅移除指定工具的无约束工具级规则（供 RevokeAlwaysRule 使用）。
func removeToolRule(rules []Rule, toolName string) []Rule {
	var filtered []Rule
	for _, r := range rules {
		if r.ToolName == toolName && r.Constraints == nil {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

func (g *Guard) load() error {
	state, err := readAllowlistFile(g.filePath)
	if err != nil {
		return err
	}
	g.alwaysRules = state.rules
	g.trustedRoots = state.trustedRoots
	return nil
}

type allowlistState struct {
	rules        []Rule
	trustedRoots []string
}

// readAllowlistFile 读取 allowlist.json；文件不存在或为空时视为没有规则。
// 可信根在加载时规范化并校验，格式错误会让加载失败（保持旧规则），避免把写坏
// 的配置误当成“没有规则”而意外放宽权限。
func readAllowlistFile(filePath string) (allowlistState, error) {
	if filePath == "" {
		return allowlistState{}, nil
	}
	data, err := os.ReadFile(filePath)
	if os.IsNotExist(err) {
		return allowlistState{}, nil
	}
	if err != nil {
		return allowlistState{}, err
	}
	if len(data) == 0 {
		return allowlistState{}, nil
	}

	var fileData AllowlistFile
	if err := json.Unmarshal(data, &fileData); err != nil {
		return allowlistState{}, err
	}
	state := allowlistState{rules: fileData.Rules}
	for _, root := range fileData.TrustedRoots {
		normalized, err := normalizeTrustedRoot(root)
		if err != nil {
			return allowlistState{}, fmt.Errorf("invalid trusted root %q: %w", root, err)
		}
		if !slices.Contains(state.trustedRoots, normalized) {
			state.trustedRoots = append(state.trustedRoots, normalized)
		}
	}
	return state, nil
}

// Reload 重新读取 allowlist.json 并替换内存中的持久化规则与可信根。
// 文件解析失败时保留原有规则，避免写到一半的文件导致权限放开或收紧。
func (g *Guard) Reload() error {
	state, err := readAllowlistFile(g.filePath)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.alwaysRules = state.rules
	g.trustedRoots = state.trustedRoots
	g.mu.Unlock()
	return nil
}

// Watch 监听 allowlist.json 所在目录的文件变更，手动编辑后自动 Reload。
// 监听目录而非文件本身，以便编辑器原子重命名替换文件时仍能收到事件。
// 调用方应在退出时调用 Close。
func (g *Guard) Watch() error {
	if g.filePath == "" {
		return nil
	}

	g.mu.Lock()
	if g.watcher != nil {
		g.mu.Unlock()
		return nil
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		g.mu.Unlock()
		return err
	}
	if err := watcher.Add(filepath.Dir(g.filePath)); err != nil {
		g.mu.Unlock()
		_ = watcher.Close()
		return err
	}
	g.watcher = watcher
	done := make(chan struct{})
	g.done = done
	g.mu.Unlock()

	go g.watchLoop(watcher, done)
	return nil
}

func (g *Guard) watchLoop(watcher *fsnotify.Watcher, done chan struct{}) {
	defer close(done)

	const debounce = 50 * time.Millisecond
	var timer *time.Timer
	var timerC <-chan time.Time
	resetTimer := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(debounce)
		}
		timerC = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	target := filepath.Clean(g.filePath)
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if filepath.Clean(event.Name) != target {
				continue
			}
			resetTimer()
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			slog.Warn("ark/approval: 白名单监听出错", "err", err)
		case <-timerC:
			timerC = nil
			if err := g.Reload(); err != nil {
				slog.Warn("ark/approval: 重新加载白名单失败，继续使用旧规则", "err", err)
			}
		}
	}
}

// Close 停止文件监听并等待监听协程退出。
func (g *Guard) Close() error {
	g.mu.Lock()
	watcher := g.watcher
	done := g.done
	g.watcher = nil
	g.done = nil
	g.mu.Unlock()

	var err error
	if watcher != nil {
		err = watcher.Close()
	}
	if done != nil {
		<-done
	}
	return err
}

// saveLocked 通过写入临时文件再 Rename 的方式实现原子落盘，防止崩溃损坏配置
func (g *Guard) saveLocked() error {
	if g.filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(g.filePath), 0o755); err != nil {
		return err
	}

	rules := g.alwaysRules
	if rules == nil {
		rules = []Rule{} // 确保序列化为 [] 而不是 null
	}

	fileData := AllowlistFile{
		Version:      CurrentSchemaVersion,
		Rules:        rules,
		TrustedRoots: g.trustedRoots,
	}

	data, err := json.MarshalIndent(fileData, "", "  ")
	if err != nil {
		return err
	}

	tmpFile := g.filePath + ".tmp"
	if err := os.WriteFile(tmpFile, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpFile, g.filePath)
}
