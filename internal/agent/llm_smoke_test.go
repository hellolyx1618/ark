package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ark/internal/app"
	"ark/internal/llm"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// TestRealLLMSmoke 手动跑真实对话供应商，默认跳过：
//
//	ARK_LLM_SMOKE=1 go test ./internal/agent -run TestRealLLMSmoke -v
//
// 它从本机 Ark 数据库读取 settings，不把密钥写进代码或测试输出。
func TestRealLLMSmoke(t *testing.T) {
	if os.Getenv("ARK_LLM_SMOKE") != "1" {
		t.Skip("设置 ARK_LLM_SMOKE=1 后才运行真实模型 smoke test")
	}
	dir, err := sidecar.DataDir()
	if err != nil {
		t.Fatal(err)
	}
	real, err := store.Open(filepath.Join(dir, "ark.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()

	tmp, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()

	ctx := context.Background()
	for _, key := range []string{
		llm.SettingProvider,
		llm.SettingAPIKey,
		llm.SettingBaseURL,
		llm.SettingModel,
	} {
		value, err := real.GetSetting(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := tmp.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}

	var reply strings.Builder
	done := 0
	r := NewRunner(tmp, fakeEmbedder{}, llm.NewRegistry(), nil)
	sessionID, err := r.CreateSession(ctx, "模型连通性测试")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Session ID: %s", sessionID)
	_, err = r.SendWithEmit(ctx, sessionID, "请只回复 OK 两个字母，不要其他内容。", func(p app.AgentTokenPayload) {
		if p.Error != "" {
			t.Errorf("模型返回错误：%s", p.Error)
		}
		reply.WriteString(p.Delta)
		if p.Done {
			done++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(reply.String()) == "" {
		t.Fatal("模型没有返回文本")
	}
	if done != 1 {
		t.Fatalf("应收到一次 Done，实际 %d 次", done)
	}
	t.Logf("真实模型回复：%q", reply.String())
}
