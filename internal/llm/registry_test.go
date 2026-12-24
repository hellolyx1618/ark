package llm

import (
	"context"
	"errors"
	"testing"
)

func TestDefaultProviderIsDeepSeek(t *testing.T) {
	if DefaultProvider != DeepSeek {
		t.Fatalf("默认供应商应为 DeepSeek，实际 %q", DefaultProvider)
	}
	r := NewRegistry()
	d := r.Default()
	if d.ID != DeepSeek || d.DefaultModel != "deepseek-flash" || d.DefaultBaseURL != "https://api.deepseek.com" {
		t.Errorf("默认供应商描述不完整：%+v", d)
	}
	list := r.List()
	if len(list) == 0 || list[0].ID != DeepSeek {
		t.Errorf("设置页列表应把 DeepSeek 排在首位，实际 %+v", list)
	}
}

func TestGLMIsHiddenFromProviderListButStillBuildable(t *testing.T) {
	r := NewRegistry()
	var listed bool
	for _, p := range r.List() {
		if p.ID == GLM {
			listed = true
			if !p.Hidden {
				t.Error("GLM 入口应标记为隐藏")
			}
		}
	}
	if !listed {
		t.Fatal("GLM 仍应保留在供应商注册表中")
	}
	if m, err := r.Build(context.Background(), GLM, "test-key", "https://example.invalid", "glm-4.6"); err != nil || m == nil {
		t.Fatalf("GLM 代码应保留并可构建模型：%v", err)
	}
}

func TestBuildRejectsMissingThirdPartyKey(t *testing.T) {
	r := NewRegistry()
	_, err := r.Build(context.Background(), DeepSeek, "", "", "")
	if !errors.Is(err, ErrAPIKeyRequired) {
		t.Fatalf("DeepSeek 缺少 Key 时应返回 ErrAPIKeyRequired，实际 %v", err)
	}
}

func TestBuildRejectsMissingKeyWhenGLMHasNoBaseURL(t *testing.T) {
	_, err := NewRegistry().Build(context.Background(), GLM, "", "", "glm-4.6")
	if !errors.Is(err, ErrAPIKeyRequired) {
		t.Fatalf("没有默认 BaseURL 的第三方供应商也必须要求 Key，实际 %v", err)
	}
}

func TestBuildCreatesOpenAICompatibleModels(t *testing.T) {
	r := NewRegistry()
	ctx := context.Background()
	if m, err := r.Build(ctx, DeepSeek, "test-key", "", ""); err != nil || m == nil {
		t.Fatalf("DeepSeek 模型创建失败：%v", err)
	}
	if m, err := r.Build(ctx, Ollama, "", "", "qwen3:8b"); err != nil || m == nil {
		t.Fatalf("Ollama 模型创建失败：%v", err)
	}
}

func TestCanonicalModelNameUpgradesOnlyShippedLegacyDefault(t *testing.T) {
	if got := CanonicalModelName(DeepSeek, "deepseek-v4-flash"); got != "deepseek-flash" {
		t.Errorf("旧 DeepSeek 默认模型应升级为 deepseek-flash，实际 %q", got)
	}
	for _, name := range []string{"deepseek-v4-pro", "deepseek-chat", "my-custom-model"} {
		if got := CanonicalModelName(DeepSeek, name); got != name {
			t.Errorf("用户自选的模型名 %q 不应被改写，实际 %q", name, got)
		}
	}
	if got := CanonicalModelName(OpenAI, "deepseek-v4-flash"); got != "deepseek-v4-flash" {
		t.Errorf("其它供应商下的同名值不应被改写，实际 %q", got)
	}
}

func TestBuildUsesCanonicalModelForLegacyDefault(t *testing.T) {
	m, err := NewRegistry().Build(context.Background(), DeepSeek, "test-key", "", "deepseek-v4-flash")
	if err != nil {
		t.Fatalf("Build() = %v", err)
	}
	if got := m.Name(); got != "deepseek-flash" {
		t.Errorf("构建出的模型名 = %q，期望 deepseek-flash", got)
	}
}
