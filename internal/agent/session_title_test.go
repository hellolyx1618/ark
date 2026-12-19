package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"ark/internal/llm"
	"ark/internal/store"
)

// TestGenerateSessionTitleDisablesDeepSeekReasoning 锁定真实标题链路：
// DeepSeek 默认会先产生 reasoning_content，标题这类短请求必须关掉推理，
// 否则输出预算全花在思考上，正文为空，界面只能回退到截断问句。
func TestGenerateSessionTitleDisablesDeepSeekReasoning(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestService(t, st, nil)
	defer svc.Close()

	requests := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(data, &body)
		requests <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"测试标题"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`)
	}))
	defer srv.Close()

	ctx := context.Background()
	for key, value := range map[string]string{
		llm.SettingProvider: string(llm.DeepSeek),
		llm.SettingAPIKey:   "test-key",
		llm.SettingBaseURL:  srv.URL,
		llm.SettingModel:    "deepseek-test",
	} {
		if err := svc.SettingsService.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRunner(svc.runnerDeps(llm.NewRegistry(), nil))
	// 超过 20 字才会走模型摘要；这个长度也覆盖了实测失败的同类问句。
	query := "写一个笔记吧 ，我今天学习了 agent 开发了 ，集成了记忆与上下文组装 很有收获；"
	if got := r.GenerateSessionTitle(ctx, query); got != "测试标题" {
		t.Fatalf("标题 = %q，期望模型返回的标题", got)
	}

	body := <-requests
	if body["reasoning_effort"] != "none" {
		t.Fatalf("标题请求应关闭推理：reasoning_effort = %v", body["reasoning_effort"])
	}
}
