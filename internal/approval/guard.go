package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Guard 管理工具调用的三态权限决策与多层白名单/黑名单存储
type Guard struct {
	mu           sync.RWMutex
	filePath     string
	alwaysRules  []Rule            // 持久化规则（allowlist.json）
	sessionRules map[string][]Rule // 内存会话级规则：sessionID -> []Rule

	watcher *fsnotify.Watcher // 文件变更监听器；未调用 Watch 时为空
	done    chan struct{}     // 监听协程退出信号
}

// NewGuard 初始化 Guard 并从 filePath 加载持久化规则（若文件不存在则正常初始化空列表）
func NewGuard(filePath string) (*Guard, error) {
	g := &Guard{
		filePath:     filePath,
		sessionRules: make(map[string][]Rule),
	}
	if err := g.load(); err != nil {
		return nil, fmt.Errorf("load allowlist failed: %w", err)
	}
	return g, nil
}

// Evaluate 对工具调用进行三态权限评估：
// 1. 全局 Deny 规则（最高优先级，Deny Overrides Allow）
// 2. 会话级 Deny 规则
// 3. 工具免审标记（如 ReadOnly 工具）
// 4. 全局 Allow Always 规则
// 5. 会话级 Allow Session 规则
// 6. 默认返回 DecisionAsk 触发弹窗确认
func (g *Guard) Evaluate(sessionID, toolName string, rawArgs any, skipConfirm bool) Decision {
	args := ToArgsMap(rawArgs)

	g.mu.RLock()
	defer g.mu.RUnlock()

	// 1. 优先检查全局 Deny 规则
	for _, r := range g.alwaysRules {
		if r.Effect == ActionDeny && matchRule(r, toolName, args) {
			return DecisionDeny
		}
	}

	// 2. 检查当前会话的 Deny 规则
	for _, r := range g.sessionRules[sessionID] {
		if r.Effect == ActionDeny && matchRule(r, toolName, args) {
			return DecisionDeny
		}
	}

	// 3. 免审工具直接放行（已通过上述 Deny 规则校验）
	if skipConfirm {
		return DecisionAllow
	}

	// 4. 检查全局 Allow Always
	for _, r := range g.alwaysRules {
		if r.Effect == ActionAllow && matchRule(r, toolName, args) {
			return DecisionAllow
		}
	}

	// 5. 检查当前会话 Allow Session
	for _, r := range g.sessionRules[sessionID] {
		if r.Effect == ActionAllow && matchRule(r, toolName, args) {
			return DecisionAllow
		}
	}

	// 6. 未命中任何规则，请求用户确认
	return DecisionAsk
}

// RecordDecision 记录用户在桌面弹窗中的决策结果（支持 Allow/Deny × Once/Session/Always）
func (g *Guard) RecordDecision(action Action, scope Scope, sessionID, toolName string) error {
	if action != ActionAllow && action != ActionDeny {
		return fmt.Errorf("invalid action: %q", action)
	}
	if scope != ScopeOnce && scope != ScopeSession && scope != ScopeAlways {
		return fmt.Errorf("invalid scope: %q", scope)
	}

	// 单次允许或单次拒绝（ScopeOnce）无需存入内存或磁盘，由当前 Resume 流程直接消费
	if scope == ScopeOnce {
		return nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	newRule := Rule{
		Effect:    action,
		ToolName:  toolName,
		GrantedAt: time.Now(),
	}

	switch scope {
	case ScopeSession:
		if sessionID == "" {
			return errors.New("sessionID is required for session scope")
		}
		g.sessionRules[sessionID] = upsertToolRule(g.sessionRules[sessionID], newRule)

	case ScopeAlways:
		// 替换全局规则中该工具的旧无约束规则（例如从 allow 改为 deny，或从 deny 改为 allow）
		g.alwaysRules = upsertToolRule(g.alwaysRules, newRule)

		// 若设置为永久拒绝，同时清理当前会话中的临时规则，保证立即生效
		if action == ActionDeny && sessionID != "" {
			g.sessionRules[sessionID] = removeToolRule(g.sessionRules[sessionID], toolName)
		}

		if err := g.saveLocked(); err != nil {
			return fmt.Errorf("persist allowlist failed: %w", err)
		}
	}

	return nil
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

	if rule.Constraints == nil {
		g.alwaysRules = upsertToolRule(g.alwaysRules, rule)
	} else {
		g.alwaysRules = append(g.alwaysRules, rule)
	}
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

func upsertToolRule(rules []Rule, newRule Rule) []Rule {
	filtered := removeToolRule(rules, newRule.ToolName)
	return append(filtered, newRule)
}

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
	rules, err := readAllowlistFile(g.filePath)
	if err != nil {
		return err
	}
	g.alwaysRules = rules
	return nil
}

// readAllowlistFile 读取 allowlist.json；文件不存在或为空时视为没有规则。
func readAllowlistFile(filePath string) ([]Rule, error) {
	if filePath == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filePath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}

	var fileData AllowlistFile
	if err := json.Unmarshal(data, &fileData); err != nil {
		return nil, err
	}
	return fileData.Rules, nil
}

// Reload 重新读取 allowlist.json 并替换内存中的持久化规则。
// 文件解析失败时保留原有规则，避免写到一半的文件导致权限放开或收紧。
func (g *Guard) Reload() error {
	rules, err := readAllowlistFile(g.filePath)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.alwaysRules = rules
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
			log.Printf("ark/approval: 白名单监听出错：%v", err)
		case <-timerC:
			timerC = nil
			if err := g.Reload(); err != nil {
				log.Printf("ark/approval: 重新加载白名单失败，继续使用旧规则：%v", err)
			}
		}
	}
}

// Close 停止文件监听并等待监听协程退出。
func (g *Guard) Close() {
	g.mu.Lock()
	watcher := g.watcher
	done := g.done
	g.watcher = nil
	g.done = nil
	g.mu.Unlock()

	if watcher != nil {
		_ = watcher.Close()
	}
	if done != nil {
		<-done
	}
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
		Version: CurrentSchemaVersion,
		Rules:   rules,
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
