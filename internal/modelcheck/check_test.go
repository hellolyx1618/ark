package modelcheck

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckModelsSuccess(t *testing.T) {
	var gotMethod, gotPath, gotAuth, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		io.WriteString(w, `{"object":"list","data":[{"id":"memory-model"},{"id":"other-model"}]}`)
	}))
	defer srv.Close()

	if err := CheckModels(context.Background(), srv.URL+"/v1/models", "sk-test-key", "memory-model"); err != nil {
		t.Fatalf("CheckModels() = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1/models" {
		t.Errorf("请求 = %s %s，期望 GET /v1/models", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-test-key" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotAccept != "application/json" {
		t.Errorf("Accept = %q", gotAccept)
	}
}

func TestCheckModelsFailures(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		stage    Stage
		contains string
		absent   string
	}{
		{
			name: "invalid key", status: http.StatusUnauthorized,
			body:  `{"error":{"message":"Authentication Fails, Your api key: sk-test-key is invalid"}}`,
			stage: StageAuth, contains: "API Key 无效或没有权限", absent: "sk-test-key",
		},
		{
			name: "forbidden", status: http.StatusForbidden, body: `{"error":{"message":"forbidden"}}`,
			stage: StageAuth, contains: "HTTP 403",
		},
		{
			name: "wrong endpoint", status: http.StatusNotFound, body: `{"error":{"message":"Not Found"}}`,
			stage: StageEndpoint, contains: "没有找到模型列表接口",
		},
		{
			name: "rate limited", status: http.StatusTooManyRequests, body: `{"error":{"message":"slow down"}}`,
			stage: StageService, contains: "额度不足",
		},
		{
			name: "server error", status: http.StatusInternalServerError, body: `<html>oops</html>`,
			stage: StageService, contains: "接口返回错误（HTTP 500）",
		},
		{
			name: "html page", status: http.StatusOK, body: `<html>not api</html>`,
			stage: StageEndpoint, contains: "接口返回的不是模型列表",
		},
		{
			name: "missing data", status: http.StatusOK, body: `{"object":"list"}`,
			stage: StageEndpoint, contains: "接口返回中没有模型列表",
		},
		{
			name: "empty models", status: http.StatusOK, body: `{"data":[]}`,
			stage: StageModel, contains: "接口返回了 0 个可用模型",
		},
		{
			name: "model not listed", status: http.StatusOK, body: `{"data":[{"id":"alpha"},{"id":"beta"},{"id":"gamma"},{"id":"delta"},{"id":"epsilon"},{"id":"zeta"}]}`,
			stage: StageModel, contains: "该密钥下没有模型", absent: "zeta", // only the first five are shown
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			err := CheckModels(context.Background(), srv.URL, "sk-test-key", "memory-model")
			if err == nil {
				t.Fatal("CheckModels() 应返回错误")
			}
			if got := StageOf(err); got != tc.stage {
				t.Errorf("阶段 = %q，期望 %q（%v）", got, tc.stage, err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("错误 = %q，应包含 %q", err, tc.contains)
			}
			if tc.absent != "" && strings.Contains(err.Error(), tc.absent) {
				t.Errorf("错误 = %q，不应包含 %q", err, tc.absent)
			}
		})
	}
}

func TestCheckModelsFailureDoesNotRequireProtocolDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	err := CheckModels(context.Background(), srv.URL, "sk-test-key", "memory-model")
	if err == nil || StageOf(err) != StageEndpoint {
		t.Fatalf("404 应为接口地址问题，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("404 错误应说明状态码：%v", err)
	}
}

func TestCheckModelsNetworkErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := srv.URL
	srv.Close()
	err := CheckModels(context.Background(), deadURL, "", "m")
	if StageOf(err) != StageNetwork {
		t.Fatalf("无法连接时应为网络阶段，实际 %v（阶段 %q）", err, StageOf(err))
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err = CheckModels(ctx, slow.URL, "", "m")
	if StageOf(err) != StageNetwork {
		t.Fatalf("超时应为网络阶段，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Errorf("超时错误 = %q", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("超时错误应保留 context.DeadlineExceeded：%v", err)
	}
}

func TestCheckModelsInvalidEndpoint(t *testing.T) {
	err := CheckModels(context.Background(), "://bad", "", "m")
	if err == nil || StageOf(err) != StageInput {
		t.Fatalf("无效 endpoint 应返回输入阶段错误，实际 %v", err)
	}
}
