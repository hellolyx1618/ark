package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	arktool "github.com/hellolyx1618/ark/internal/tool"

	"github.com/hellolyx1618/ark/internal/domain"
)

type registerProbeArgs struct {
	Value string `json:"value,omitempty"`
}

type registerProbeResult struct {
	OK bool `json:"ok"`
}

func TestCatalogReportsBuildAndDuplicateErrors(t *testing.T) {
	_, err := NewCatalog(NewGroup(staticMetaTool{name: "same"}), NewGroup(staticMetaTool{name: "same"}))
	if err == nil || !strings.Contains(err.Error(), "duplicate tool name") {
		t.Fatalf("重名注册应让 Catalog 失败：%v", err)
	}
	_, err = NewCatalog(NewGroup(nil))
	if err == nil || !strings.Contains(err.Error(), "nil tool") {
		t.Fatalf("nil 工具应让 Catalog 失败：%v", err)
	}
}

func TestGroupBuilderRejectsMissingDefaultTimeout(t *testing.T) {
	b := newGroupBuilder(newTestGuard(t), nil)
	b.addFunc(functiontool.Config{Name: "unregistered_tool", Description: "test"},
		func(adkagent.Context, registerProbeArgs) (registerProbeResult, error) {
			return registerProbeResult{OK: true}, nil
		}, writeMeta())
	_, err := NewCatalog(b.group())
	if err == nil || !strings.Contains(err.Error(), "缺少默认超时配置") {
		t.Fatalf("未登记默认超时的工具应构建失败：%v", err)
	}
}

func TestGroupBuilderRequiresGuard(t *testing.T) {
	b := newGroupBuilder(nil, nil)
	b.addFunc(functiontool.Config{Name: domain.ToolReadFile, Description: "test"},
		func(adkagent.Context, registerProbeArgs) (registerProbeResult, error) {
			return registerProbeResult{OK: true}, nil
		}, readOnlyMeta())
	_, err := NewCatalog(b.group())
	if err == nil || !strings.Contains(err.Error(), "缺少审批守卫") {
		t.Fatalf("缺少审批守卫应构建失败：%v", err)
	}
}

func TestReadOnlyAndWriteMetaDefaults(t *testing.T) {
	read := readOnlyMeta()
	if !read.ReadOnly || read.Retry.MaxAttempts != 2 || read.Retry.Retryable == nil {
		t.Fatalf("只读工具默认元数据不完整：%+v", read)
	}
	write := writeMeta()
	if write.ReadOnly || write.Retry.MaxAttempts != 0 {
		t.Fatalf("写工具默认元数据不应可重试：%+v", write)
	}
}

func TestFunctionToolEnforcesTimeout(t *testing.T) {
	meta := readOnlyMeta()
	meta.Timeout = 20 * time.Millisecond
	built, err := arktool.NewFunctionTool(
		functiontool.Config{Name: domain.ToolReadFile, Description: "test"},
		func(ctx adkagent.Context, _ registerProbeArgs) (registerProbeResult, error) {
			select {
			case <-ctx.Done():
				return registerProbeResult{}, ctx.Err()
			case <-time.After(5 * time.Second):
				return registerProbeResult{OK: true}, nil
			}
		},
		meta, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err = built.Run(newTestToolContext("s"), map[string]any{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时应返回 DeadlineExceeded，实际：%v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时应在 20ms 左右生效，实际耗时 %v", elapsed)
	}
}

type stubPolicyProvider struct {
	timeout     time.Duration
	seenName    string
	seenDefault time.Duration
}

func (p *stubPolicyProvider) ResolveTimeout(name string, codeDefault time.Duration) time.Duration {
	p.seenName = name
	p.seenDefault = codeDefault
	return p.timeout
}

func TestDefaultTimeoutsCoverBuiltinTools(t *testing.T) {
	if DefaultToolTimeout != 30*time.Second {
		t.Fatalf("DefaultToolTimeout = %v，期望 30s", DefaultToolTimeout)
	}
	got := DefaultTimeouts()
	for name, want := range map[string]time.Duration{
		domain.ToolGenerateImage:        5*time.Minute + 30*time.Second,
		domain.ToolQueryPhotosByContent: 2*time.Minute + 30*time.Second,
		domain.ToolLoadArtifacts:        time.Minute,
		domain.ToolReadFile:             30 * time.Second,
		domain.ToolRunCommand:           MaxCommandTimeout + 30*time.Second,
	} {
		if got[name] != want {
			t.Errorf("DefaultTimeouts()[%q] = %v，期望 %v", name, got[name], want)
		}
	}
	got[domain.ToolReadFile] = time.Second
	if DefaultTimeouts()[domain.ToolReadFile] != 30*time.Second {
		t.Fatal("DefaultTimeouts 应返回副本，修改不影响全局默认")
	}
}

func TestManagedToolResolvesTimeoutViaProvider(t *testing.T) {
	provider := &stubPolicyProvider{timeout: 7 * time.Second}
	catalog := mustCatalog(t, MemoryTools(MemoryDeps{
		Personal: newTestPersonal(t),
		Approval: newTestGuard(t),
		Policy:   provider,
	}))
	list := catalog.All()
	var memory ToolMeta
	found := false
	for _, tw := range list {
		if tw.Name() == domain.ToolMemory {
			memory = tw.(MetaProvider).Meta()
			found = true
		}
	}
	if !found {
		t.Fatal("memory 工具未注册")
	}
	if memory.Timeout != 7*time.Second {
		t.Fatalf("Meta().Timeout = %v，期望 provider 给的 7s", memory.Timeout)
	}
	if provider.seenName != domain.ToolMemory || provider.seenDefault != timeoutLocal {
		t.Fatalf("provider 入参不正确：name=%q codeDefault=%v", provider.seenName, provider.seenDefault)
	}
	// 策略实时变化：下一次 Meta() 立即反映新值。
	provider.timeout = 2 * time.Second
	for _, tw := range list {
		if tw.Name() == domain.ToolMemory && tw.(MetaProvider).Meta().Timeout != 2*time.Second {
			t.Fatalf("实时解析应反映新值，实际 %v", tw.(MetaProvider).Meta().Timeout)
		}
	}
}
