package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var envPlaceholder = regexp.MustCompile(`\$\{env:([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandEnvMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = expandEnvString(v)
	}
	return out
}

func expandEnvSlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = expandEnvString(value)
	}
	return out
}

func expandEnvString(value string) string {
	return envPlaceholder.ReplaceAllStringFunc(value, func(match string) string {
		name := match[len("${env:") : len(match)-1]
		return os.Getenv(name)
	})
}

// resolveSpec 把配置里的 ${env:NAME} 展开到实际连接参数。
// 未设置的变量会展开为空字符串；标准错误输出不在这里处理。
func resolveSpec(spec ServerSpec) ServerSpec {
	spec.Command = expandEnvString(spec.Command)
	spec.Args = expandEnvSlice(spec.Args)
	spec.Env = expandEnvMap(spec.Env)
	spec.URL = expandEnvString(spec.URL)
	spec.Headers = expandEnvMap(spec.Headers)
	return spec
}

func envPairs(values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out
}

// buildTransport 根据配置创建 stdio 或 Streamable HTTP transport。
// id 与 broker 用于 OAuth server 的 token 注入与本地回调；非 OAuth server 可传 nil。
func buildTransport(id string, spec ServerSpec, broker *OAuthBroker) (mcpsdk.Transport, error) {
	spec = resolveSpec(spec)
	switch spec.Transport {
	case "stdio":
		cmd := exec.Command(spec.Command, spec.Args...)
		cmd.Env = append(os.Environ(), envPairs(spec.Env)...)
		return &mcpsdk.CommandTransport{Command: cmd}, nil
	case "http":
		client := &http.Client{}
		if len(spec.Headers) > 0 {
			client.Transport = headerTransport{
				base:              http.DefaultTransport,
				headers:           spec.Headers,
				skipAuthorization: spec.IsOAuthEnabled(),
			}
		}
		tr := &mcpsdk.StreamableClientTransport{
			Endpoint:   spec.URL,
			HTTPClient: client,
		}
		if spec.IsOAuthEnabled() {
			u, err := url.Parse(spec.URL)
			if err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopbackHost(u.Hostname())) {
				return nil, fmt.Errorf("ark/mcp: server %q: 启用 oauth 时 url 必须是 https（或本机 loopback）", id)
			}
			if broker == nil {
				return nil, fmt.Errorf("ark/mcp: server %q: OAuth 服务未初始化", id)
			}
			handler, err := broker.newHandler(id, spec)
			if err != nil {
				return nil, err
			}
			tr.OAuthHandler = handler
			client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("ark/mcp: 重定向次数过多")
				}
				if req.URL.Scheme != "https" && !isLoopbackHost(req.URL.Hostname()) {
					return fmt.Errorf("ark/mcp: 拒绝重定向到非安全地址 %s", req.URL)
				}
				return nil
			}
		}
		return tr, nil
	default:
		return nil, fmt.Errorf("ark/mcp: 未知 transport %q", spec.Transport)
	}
}

type headerTransport struct {
	base              http.RoundTripper
	headers           map[string]string
	skipAuthorization bool
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range t.headers {
		// 仅启用 OAuth 时让位给 OAuthHandler 注入的 Bearer；
		// 普通 HTTP server 仍允许用静态 Authorization 头。
		if t.skipAuthorization && strings.EqualFold(k, "Authorization") {
			continue
		}
		clone.Header.Set(k, v)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func summarizeArgs(args any) string {
	if args == nil {
		return "{}"
	}
	body, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprintf("%v", args)
	}
	const max = 300
	if len(body) > max {
		return string(body[:max]) + "…"
	}
	return string(body)
}
