package imagegen

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/modelcheck"
)

func TestTestConnectionImageConfig(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		io.WriteString(w, `{"data":[{"id":"gpt-image-1"}]}`)
	}))
	defer srv.Close()
	if err := TestConnection(context.Background(), Config{
		Provider: "openai", APIKey: "sk-image-key", BaseURL: srv.URL + "/v1", Model: "gpt-image-1",
	}); err != nil {
		t.Fatalf("TestConnection() = %v", err)
	}
	if gotPath != "/v1/models" || gotAuth != "Bearer sk-image-key" {
		t.Errorf("请求 = %s，Authorization = %q", gotPath, gotAuth)
	}
}

func TestTestConnectionAcceptsImagesURLAndDefaults(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		io.WriteString(w, `{"data":[{"id":"gpt-image-1"}]}`)
	}))
	defer srv.Close()
	if err := TestConnection(context.Background(), Config{
		Provider: "", APIKey: "sk-image-key", BaseURL: srv.URL + "/v1/images/generations", Model: "",
	}); err != nil {
		t.Fatalf("空供应商与模型应回退默认值：%v", err)
	}
	if gotPath != "/v1/models" {
		t.Errorf("请求路径 = %q，期望 /v1/models", gotPath)
	}
}

func TestTestConnectionImageInputErrors(t *testing.T) {
	cases := []struct {
		name     string
		cfg      Config
		contains string
	}{
		{"missing key", Config{Provider: "openai"}, "请先填写图像 API Key"},
		{"unknown provider", Config{Provider: "midjourney", APIKey: "sk"}, "暂不支持图像供应商"},
		{"invalid base URL", Config{Provider: "openai", APIKey: "sk", BaseURL: "not-a-url"}, "图像接口地址无效"},
		{"key with newline", Config{Provider: "openai", APIKey: "sk-\nbad"}, "图像 API Key 格式不正确"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := TestConnection(context.Background(), tc.cfg)
			if err == nil {
				t.Fatal("TestConnection() 应返回错误")
			}
			if got := modelcheck.StageOf(err); got != modelcheck.StageInput {
				t.Errorf("阶段 = %q，期望输入阶段（%v）", got, err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("错误 = %q，应包含 %q", err, tc.contains)
			}
		})
	}
}

func TestTestConnectionImageModelNotListed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"other-image-model"}]}`)
	}))
	defer srv.Close()
	err := TestConnection(context.Background(), Config{
		Provider: "openai", APIKey: "sk-image-key", BaseURL: srv.URL + "/v1", Model: "gpt-image-1",
	})
	if err == nil || modelcheck.StageOf(err) != modelcheck.StageModel {
		t.Fatalf("未列出的图像模型应报模型阶段错误，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "other-image-model") {
		t.Errorf("错误应列出可用模型：%v", err)
	}
}
