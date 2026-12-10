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
	if d.ID != DeepSeek || d.DefaultModel != "deepseek-v4-flash" || d.DefaultBaseURL != "https://api.deepseek.com" {
		t.Errorf("默认供应商描述不完整：%+v", d)
	}
	list := r.List()
	if len(list) == 0 || list[0].ID != DeepSeek {
		t.Errorf("设置页列表应把 DeepSeek 排在首位，实际 %+v", list)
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
