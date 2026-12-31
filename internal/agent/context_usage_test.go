package agent

import (
	"testing"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
)

func TestContextUsageTrackerCalibratesThreeParts(t *testing.T) {
	tracker := newContextUsageTracker()
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Parts: []*genai.Part{{Text: "你好，帮我查一下照片"}}}},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: "你是 Ark 助手"}}},
			Tools: []*genai.Tool{{
				FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "query_photos"}},
			}},
		},
	}
	if _, err := tracker.BeforeModel(nil, req); err != nil {
		t.Fatal(err)
	}
	bd, ok := tracker.Calibrate(1000)
	if !ok {
		t.Fatal("有请求权重时应能校准")
	}
	if bd.System+bd.Tools+bd.Messages != 1000 {
		t.Fatalf("三项之和 = %d，期望与实际输入 1000 一致", bd.System+bd.Tools+bd.Messages)
	}
	if bd.System <= 0 || bd.Tools <= 0 || bd.Messages <= 0 {
		t.Fatalf("三部分都应大于 0：%+v", bd)
	}
	parsed, ok := agui.ContextBreakdownFromCustomMetadata(map[string]any{
		domain.ContextBreakdownCustomMetadataKey: map[string]any{
			"system": bd.System, "tools": bd.Tools, "messages": bd.Messages,
		},
	})
	if !ok || parsed.System != bd.System || parsed.Tools != bd.Tools || parsed.Messages != bd.Messages {
		t.Fatalf("从 CustomMetadata 还原分项失败：%+v %v", parsed, ok)
	}
}

func TestContextUsageTrackerAfterModelWritesCustomMetadata(t *testing.T) {
	tracker := newContextUsageTracker()
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Parts: []*genai.Part{{Text: "hello"}}}},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: "system"}}},
		},
	}
	if _, err := tracker.BeforeModel(nil, req); err != nil {
		t.Fatal(err)
	}
	resp := &adkmodel.LLMResponse{
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 400},
	}
	if _, err := tracker.AfterModel(nil, resp, nil); err != nil {
		t.Fatal(err)
	}
	bd, ok := agui.ContextBreakdownFromCustomMetadata(resp.CustomMetadata)
	if !ok || bd.System+bd.Tools+bd.Messages != 400 {
		t.Fatalf("响应 CustomMetadata 应保存按实际输入校准的分项：%+v %v", bd, ok)
	}

	// 分片响应不写分项，避免覆盖同一次请求的完整结果。
	partial := &adkmodel.LLMResponse{
		Partial:       true,
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 400},
	}
	if _, err := tracker.AfterModel(nil, partial, nil); err != nil {
		t.Fatal(err)
	}
	if partial.CustomMetadata != nil {
		t.Fatalf("分片响应不应写分项：%+v", partial.CustomMetadata)
	}
}

func TestContextUsageTrackerNoRequestWeights(t *testing.T) {
	tracker := newContextUsageTracker()
	if _, ok := tracker.Calibrate(1000); ok {
		t.Fatal("没有 BeforeModel 权重时不应输出分项")
	}
	if _, ok := tracker.Calibrate(0); ok {
		t.Fatal("输入为 0 时不应输出分项")
	}
}
