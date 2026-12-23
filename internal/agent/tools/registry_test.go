package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"
)

type metaProviderProbe struct {
	name string
	meta ToolMeta
}

func (t metaProviderProbe) Name() string        { return t.name }
func (t metaProviderProbe) Description() string { return "" }
func (t metaProviderProbe) IsLongRunning() bool { return false }
func (t metaProviderProbe) Meta() ToolMeta      { return t.meta }

type registryProbeArgs struct {
	Value string `json:"value,omitempty"`
}

type registryProbeResult struct {
	OK bool `json:"ok"`
}

func TestRegistryRegisterReadsMetaProvider(t *testing.T) {
	reg := NewRegistry()
	reg.Register(metaProviderProbe{
		name: "probe",
		meta: ToolMeta{ReadOnly: true, Retry: RetryPolicy{MaxRetries: 1}},
	})

	got, ok := reg.MetaByName("probe")
	if !ok {
		t.Fatal("MetaByName 应找到刚注册的工具")
	}
	if !got.ReadOnly || got.Retry.MaxRetries != 1 {
		t.Fatalf("registry 应登记 MetaProvider 返回的元数据：%+v", got)
	}
	if got.Retry.Classifier == nil {
		t.Fatal("未设置 Classifier 时应补全 DefaultClassifier")
	}
	if !reg.IsReadOnly("probe") {
		t.Fatal("IsReadOnly 应反映登记后的元数据")
	}
	if reg.IsReadOnly("not-registered") {
		t.Fatal("未登记的工具应按写工具处理")
	}
}

func TestRegistryBuildReportsRegisterErrors(t *testing.T) {
	reg := NewRegistry()
	reg.Register(nil)
	reg.Register(metaProviderProbe{name: "same"})
	reg.Register(metaProviderProbe{name: "same"})

	if _, err := reg.Tools(); err == nil || !strings.Contains(err.Error(), "duplicate tool name") {
		t.Fatalf("重名注册应让 Build 失败：%v", err)
	}
}

func TestRegisterFuncResolvesMetaAndDefaults(t *testing.T) {
	reg := NewRegistry()
	RegisterFunc(reg,
		functiontool.Config{Name: "probe", Description: "test"},
		func(_ adkagent.Context, _ registryProbeArgs) (registryProbeResult, error) {
			return registryProbeResult{OK: true}, nil
		},
		WithReadOnly(true), WithMaxRetries(2), WithTimeout(5*time.Second),
	)

	got, ok := reg.MetaByName("probe")
	if !ok {
		t.Fatal("RegisterFunc 应把工具登记进注册表")
	}
	if !got.ReadOnly || got.Retry.MaxRetries != 2 {
		t.Fatalf("选项没有落到注册的元数据里：%+v", got)
	}
	if got.Retry.Classifier == nil {
		t.Fatal("RegisterFunc 也应补全默认分类器")
	}
	if got.Timeout != 5*time.Second {
		t.Fatalf("Timeout 元数据没有登记：%+v", got)
	}
	if _, err := reg.Tools(); err != nil {
		t.Fatalf("注册无误时 Build 不应失败：%v", err)
	}
}

func TestRegisterFuncEnforcesToolTimeout(t *testing.T) {
	reg := NewRegistry()
	RegisterFunc(reg,
		functiontool.Config{Name: ToolReadFile, Description: "test"},
		func(ctx adkagent.Context, _ registryProbeArgs) (registryProbeResult, error) {
			select {
			case <-ctx.Done():
				return registryProbeResult{}, ctx.Err()
			case <-time.After(5 * time.Second):
				return registryProbeResult{OK: true}, nil
			}
		},
		readOnlyOption(), WithTimeout(20*time.Millisecond),
	)
	built, err := reg.Tools()
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 1 {
		t.Fatalf("应注册 1 个工具，实际 %d 个", len(built))
	}

	start := time.Now()
	_, err = built[0].(runnableTool).Run(newTestToolContext("s"), map[string]any{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时应返回 DeadlineExceeded，实际：%v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时应在 20ms 左右生效，实际耗时 %v", elapsed)
	}
}
