package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// PolicyService 管理 ~/.myark/policy.json 的加载、热重载与生命周期。
// 由 main.go 装配、启动 Watch 并注入 Runner；文件保存后下一轮对话即使用新策略。
type PolicyService struct {
	path     string
	defaults RunPolicy

	mu      sync.RWMutex
	current RunPolicy

	watcher *fsnotify.Watcher
	done    chan struct{}
}

// NewPolicyService 创建策略服务并立即加载一次。path 为空时只使用内存默认值。
// 文件不存在会写入一份默认配置；读取或解析失败保留 defaults 并记日志，不阻断启动。
func NewPolicyService(path string, defaults RunPolicy) *PolicyService {
	p := &PolicyService{path: path, defaults: defaults, current: defaults}
	if path == "" {
		return p
	}
	if err := p.Reload(); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if err := writeDefaultRunPolicy(path, defaults); err != nil {
				slog.Warn("ark/agent: 创建默认策略配置失败，继续使用默认值", "path", path, "err", err)
			}
			return p
		}
		slog.Warn("ark/agent: 加载策略配置失败，使用默认值", "path", path, "err", err)
	}
	return p
}

// Snapshot 返回当前策略的副本，供一轮对话读取。
func (p *PolicyService) Snapshot() RunPolicy {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.current
}

// ResolveTimeout 实现 tool.PolicyProvider：读取当前策略快照并解析工具生效超时，
// 因此 policy.json 热加载后，下一次工具调用即用新值（实时生效）。
func (p *PolicyService) ResolveTimeout(name string, codeDefault time.Duration) time.Duration {
	return p.Snapshot().ResolveTimeout(name, codeDefault)
}

// Set 替换内存中的当前策略。
func (p *PolicyService) Set(policy RunPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = policy
}

// Reload 重新读取策略文件并替换当前策略。解析失败时保留旧策略，
// 避免写到一半或写错的文件把预算悄悄重置。
func (p *PolicyService) Reload() error {
	if p.path == "" {
		return nil
	}
	data, err := os.ReadFile(p.path)
	if err != nil {
		return err
	}
	policy, err := parseRunPolicy(data, p.defaults)
	if err != nil {
		return err
	}
	p.Set(policy)
	return nil
}

func writeDefaultRunPolicy(path string, policy RunPolicy) error {
	data, err := json.MarshalIndent(defaultRunPolicyFile(policy), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// Watch 监听策略文件所在目录（兼容编辑器原子重命名替换），保存后自动热重载。
// 调用方应在退出时调用 Close。
func (p *PolicyService) Watch() error {
	if p.path == "" {
		return nil
	}
	p.mu.Lock()
	if p.watcher != nil {
		p.mu.Unlock()
		return nil
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		p.mu.Unlock()
		return err
	}
	if err := watcher.Add(filepath.Dir(p.path)); err != nil {
		p.mu.Unlock()
		_ = watcher.Close()
		return err
	}
	p.watcher = watcher
	p.done = make(chan struct{})
	done := p.done
	p.mu.Unlock()
	go p.watchLoop(watcher, done)
	return nil
}

func (p *PolicyService) watchLoop(watcher *fsnotify.Watcher, done chan struct{}) {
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

	target := filepath.Clean(p.path)
	for {
		select {
		case <-done:
			return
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
			slog.Warn("ark/agent: 策略文件监听出错", "err", err)
		case <-timerC:
			if err := p.Reload(); err != nil {
				slog.Warn("ark/agent: 热重载策略配置失败，保留旧配置", "path", p.path, "err", err)
			}
		}
	}
}

// Close 停止文件监听；可重复调用。
func (p *PolicyService) Close() error {
	p.mu.Lock()
	watcher, done := p.watcher, p.done
	p.watcher, p.done = nil, nil
	p.mu.Unlock()
	if watcher == nil {
		return nil
	}
	err := watcher.Close()
	<-done
	return err
}
