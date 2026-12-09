package sidecar

import (
	"context"
	"time"
)

// Manager 守护本地 Python 服务进程的生命周期。
//
// 设计约束（见 docs/design.md §3）：
//   - 任意时刻只有一个 sidecar 进程；由本进程拉起、退出时杀掉；
//   - 健康探针发现崩溃后自动重启，任务队列断点续跑；
//   - 空闲且无任务时"回收重启"：优雅退出再拉起一个只加载 pinned embedding 的干净进程，
//     用进程退出保证重模型占用的内存真正归还系统（M1 需实测是否必要）；
//   - 重启窗口内调用方得到 ErrUnavailable，由 UI 给出明确等待提示，不做静默超时。
type Manager struct {
	cfg    Config
	client *Client

	// TODO(M1):
	//   healthInterval  time.Duration  // 健康探针周期
	//   idleRecycleAfter time.Duration // 空闲回收阈值
	//   cmd              *exec.Cmd
	//   onStateChange    func(State)
}

// State 是 Manager 眼中的 sidecar 状态。
type State string

const (
	StateStopped    State = "stopped"
	StateStarting   State = "starting"
	StateReady      State = "ready"
	StateRestarting State = "restarting"
)

// NewManager 创建守护器。
func NewManager(cfg Config) *Manager { return &Manager{cfg: cfg} }

// Start 拉起 sidecar 并阻塞到健康探针通过，或 ctx 被取消。
func (m *Manager) Start(ctx context.Context) error { return ErrNotImplemented }

// Stop 优雅退出 sidecar；超过 grace 仍未退出则强制结束。
func (m *Manager) Stop(grace time.Duration) error { return ErrNotImplemented }

// RecycleWhenIdle 在队列空闲超过阈值时执行一次回收重启。
func (m *Manager) RecycleWhenIdle(ctx context.Context, idleFor time.Duration) error {
	return ErrNotImplemented
}

// Client 返回指向当前 sidecar 的 HTTP 客户端。
func (m *Manager) Client() *Client { return m.client }

// State 返回当前状态。
func (m *Manager) State() State { return StateStopped }
