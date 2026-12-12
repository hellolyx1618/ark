package sidecar

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestManagerStartFailureSetsErrorState(t *testing.T) {
	base := t.TempDir()
	m := NewManager(Config{
		BinaryPath: filepath.Join(base, "missing-sidecar"),
		DataDir:    base,
		ModelsDir:  filepath.Join(base, "models"),
		Port:       DefaultPort + 1,
		Role:       RoleAll,
	})

	if err := m.Start(context.Background()); err == nil {
		t.Fatal("二进制不存在时启动应失败")
	}
	if state := m.State(); state != StateError {
		t.Errorf("启动失败后状态 = %s，期望 error", state)
	}
	if state, lastErr := m.Status(); state != StateError || lastErr == nil {
		t.Errorf("Status = %s, %v，期望 error 且带错误", state, lastErr)
	}
}

func TestManagerAttachesToHealthySidecar(t *testing.T) {
	paths := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok","role":"all","embedding_loaded":true}`))
		case "/pid":
			_, _ = w.Write([]byte(`{"pid":4321}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m := NewManagerWithClient(Config{Port: DefaultPort, Role: RoleAll}, NewClientWithURL(srv.URL, srv.Client()))
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("已有健康服务时应直接接管：%v", err)
	}
	state, err := m.Status()
	if state != StateReady || err != nil {
		t.Errorf("Status = %s, %v，期望 ready 且无错误", state, err)
	}
	if !slices.Contains(paths, "/pid") || m.adoptedPID != 4321 {
		t.Errorf("接管时应记录 PID：paths=%v pid=%d", paths, m.adoptedPID)
	}
}

func TestManagerCommandEnvOverridesHFEndpoint(t *testing.T) {
	t.Setenv("HF_ENDPOINT", "https://from-env.example")
	m := NewManager(Config{DataDir: "/data", ModelsDir: "/models"})
	m.SetHFEndpoint("https://hf-mirror.com")

	env := m.commandEnv(m.cfg.HFEndpoint)
	found := 0
	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "HF_ENDPOINT=") {
			found++
			value = strings.TrimPrefix(entry, "HF_ENDPOINT=")
		}
	}
	if found != 1 || value != "https://hf-mirror.com" {
		t.Errorf("HF_ENDPOINT 环境 = count %d, value %q", found, value)
	}
	for _, want := range []string{"ARK_MODELS_DIR=/models", "ARK_DATA_DIR=/data"} {
		if !slices.Contains(env, want) {
			t.Errorf("环境缺少 %q：%v", want, env)
		}
	}
}

func TestManagerCommandEnvKeepsInheritedHFEndpoint(t *testing.T) {
	t.Setenv("HF_ENDPOINT", "https://from-env.example")
	m := NewManager(Config{DataDir: "/data", ModelsDir: "/models"})

	env := m.commandEnv("")
	if !slices.Contains(env, "HF_ENDPOINT=https://from-env.example") {
		t.Errorf("未设置时应继承父进程 HF_ENDPOINT：%v", env)
	}
}

func TestManagerStopWhenStoppedIsNoop(t *testing.T) {
	m := NewManager(Config{Port: DefaultPort})
	if err := m.Stop(time.Second); err != nil {
		t.Fatalf("停止已停止的服务不应报错：%v", err)
	}
	if state := m.State(); state != StateStopped {
		t.Errorf("状态 = %s，期望 stopped", state)
	}
}
