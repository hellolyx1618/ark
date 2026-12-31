package sidecar

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Manager 守护本地 Python 服务进程的生命周期。
//
// 设计约束：
//   - 任意时刻只有一个 sidecar 进程；由本进程拉起、退出时杀掉；
//   - 健康探针发现崩溃后进入 error，由 UI 提示重启；
//   - 重启是明确操作：先优雅停止再启动；
//   - 调用方在 stopped/starting/stopping 期间得到明确状态，不做静默超时。
type Manager struct {
	cfg    Config
	client *Client

	mu      sync.Mutex
	state   State
	waitErr error
	cmd     *exec.Cmd
	done    chan struct{}
	// adoptedPID 是接管到的外部 sidecar 进程号；关闭时需要按 PID 结束它。
	adoptedPID int
}

// State 是 Manager 眼中的 sidecar 状态。
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateStopping State = "stopping"
	StateError    State = "error"
)

// NewManager 创建守护器。
func NewManager(cfg Config) *Manager {
	return NewManagerWithClient(cfg, NewClient(cfg.Port))
}

// NewManagerWithClient 让测试注入指向替身的客户端。
func NewManagerWithClient(cfg Config, client *Client) *Manager {
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	if cfg.Role == "" {
		cfg.Role = RoleAll
	}
	return &Manager{cfg: cfg, client: client, state: StateStopped}
}

// SetHFEndpoint 更新下次启动 sidecar 时使用的 Hugging Face 端点。
// 已经运行的进程不会被改写；调用方需要显式重启 sidecar。
func (m *Manager) SetHFEndpoint(endpoint string) {
	m.mu.Lock()
	m.cfg.HFEndpoint = endpoint
	m.mu.Unlock()
}

func (m *Manager) commandEnv(hfEndpoint string) []string {
	env := append(os.Environ(),
		"ARK_MODELS_DIR="+m.cfg.ModelsDir,
		"ARK_DATA_DIR="+m.cfg.DataDir,
	)
	if hfEndpoint == "" {
		return env
	}
	env = withoutEnvKey(env, "HF_ENDPOINT")
	return append(env, "HF_ENDPOINT="+hfEndpoint)
}

func withoutEnvKey(env []string, key string) []string {
	prefix := key + "="
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			kept = append(kept, entry)
		}
	}
	return kept
}

// Start 拉起 sidecar 并阻塞到健康探针通过，或 ctx 被取消。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.state != StateStopped && m.state != StateError {
		state := m.state
		m.mu.Unlock()
		return fmt.Errorf("sidecar 当前状态为 %s，不能启动", state)
	}
	// 已经有健康的 sidecar（例如开发时从终端启动）时直接接管状态，
	// 避免再拉起一个进程抢占端口后出现 "ready + exit status 3" 的混合状态。
	probe, cancel := context.WithTimeout(ctx, time.Second)
	_, err := m.client.Health(probe)
	cancel()
	if err == nil {
		pidCtx, pidCancel := context.WithTimeout(ctx, time.Second)
		pid, _ := m.client.PID(pidCtx)
		pidCancel()
		m.adoptedPID = pid
		m.state, m.waitErr = StateReady, nil
		m.mu.Unlock()
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		m.mu.Unlock()
		return ctxErr
	}
	if m.cfg.BinaryPath == "" {
		err := errors.New("没有配置 sidecar 可执行文件；请重新安装 Ark 或设置 ARK_SIDECAR_BINARY")
		m.state, m.waitErr = StateError, err
		m.mu.Unlock()
		return err
	}
	m.state, m.waitErr = StateStarting, nil
	m.adoptedPID = 0
	hfEndpoint := m.cfg.HFEndpoint
	cmd := exec.Command(m.cfg.BinaryPath, "--port", strconv.Itoa(m.cfg.Port), "--role", m.cfg.Role.String())
	cmd.Env = m.commandEnv(hfEndpoint)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		m.state, m.waitErr = StateError, err
		m.mu.Unlock()
		return fmt.Errorf("启动 sidecar：%w", err)
	}
	m.cmd = cmd
	m.done = make(chan struct{})
	done := m.done
	m.mu.Unlock()

	go func() {
		err := cmd.Wait()
		m.mu.Lock()
		m.waitErr = err
		// 正常运行期间进程意外退出：立刻转为异常，避免界面继续报告已就绪。
		// 主动停止会把状态先改成 stopping，随后由 Stop 落回 stopped。
		if m.state == StateReady {
			m.state = StateError
		}
		close(done)
		m.mu.Unlock()
	}()

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = m.Stop(2 * time.Second)
			return ctx.Err()
		case <-done:
			m.mu.Lock()
			err := m.waitErr
			m.state = StateError
			m.mu.Unlock()
			return fmt.Errorf("sidecar 进程退出：%w", err)
		case <-ticker.C:
			probe, cancel := context.WithTimeout(ctx, time.Second)
			_, err := m.client.Health(probe)
			cancel()
			if err == nil {
				m.setState(StateReady)
				return nil
			}
		}
	}
}

// Stop 优雅停止 sidecar；超过 grace 仍未退出则强制结束。
func (m *Manager) Stop(grace time.Duration) error {
	m.mu.Lock()
	if m.state == StateStopped {
		m.mu.Unlock()
		return nil
	}
	if m.state == StateStarting {
		m.mu.Unlock()
		return errors.New("sidecar 正在启动，请稍后再关闭")
	}
	cmd, done, adoptedPID := m.cmd, m.done, m.adoptedPID
	m.state = StateStopping
	m.mu.Unlock()

	if cmd == nil || cmd.Process == nil || done == nil {
		if adoptedPID > 0 {
			if process, err := os.FindProcess(adoptedPID); err == nil {
				_ = process.Kill()
			}
			wait := grace
			if wait <= 0 {
				wait = 2 * time.Second
			}
			if !m.waitForHealthGone(wait) {
				err := errors.New("接管的 sidecar 未能退出")
				m.mu.Lock()
				m.adoptedPID = 0
				m.waitErr = err
				m.state = StateError
				m.mu.Unlock()
				return err
			}
			m.mu.Lock()
			m.adoptedPID = 0
			m.mu.Unlock()
		}
		m.setState(StateStopped)
		return nil
	}
	if err := interrupt(cmd); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = cmd.Process.Kill()
	}
	if grace <= 0 {
		_ = cmd.Process.Kill()
		<-done
		m.setState(StateStopped)
		return nil
	}
	select {
	case <-done:
	case <-time.After(grace):
		_ = cmd.Process.Kill()
		<-done
	}
	m.setState(StateStopped)
	return nil
}

func (m *Manager) waitForHealthGone(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err := m.client.Health(ctx)
		cancel()
		if err != nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		<-ticker.C
	}
}

// RecycleWhenIdle 执行一次回收重启：先优雅停止，再拉起一个干净进程。
func (m *Manager) RecycleWhenIdle(ctx context.Context, idleFor time.Duration) error {
	if err := m.Stop(5 * time.Second); err != nil {
		return err
	}
	return m.Start(ctx)
}

// Client 返回指向当前 sidecar 的 HTTP 客户端。
func (m *Manager) Client() *Client { return m.client }

// Status 原子返回当前状态与最近一次错误，避免 UI 分两次读取时看到
// "ready + exit status 3" 这种来自不同时刻的组合。
func (m *Manager) Status() (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, m.waitErr
}

// State 返回当前状态。
func (m *Manager) State() State {
	state, _ := m.Status()
	return state
}

// LastError 返回最近一次启动或进程退出的错误。
func (m *Manager) LastError() error {
	_, err := m.Status()
	return err
}

func (m *Manager) setState(state State) {
	m.mu.Lock()
	m.state = state
	m.mu.Unlock()
}

func interrupt(cmd *exec.Cmd) error {
	if runtime.GOOS == "windows" {
		return cmd.Process.Kill()
	}
	return cmd.Process.Signal(os.Interrupt)
}
