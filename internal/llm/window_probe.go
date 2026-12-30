package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const maxProbeBody = 8 << 20

// modelWindowInfo 是 OpenAI 兼容 /models 响应里常见的窗口字段集合。
// 不同网关的字段名不统一；只取明确表示上下文/输入上限的字段，不取
// 可能表示单次输出上限的 max_tokens，避免把窗口猜小。
type modelWindowInfo struct {
	ID               string `json:"id"`
	ContextLength    int    `json:"context_length"`
	MaxModelLen      int    `json:"max_model_len"`
	MaxInputTokens   int    `json:"max_input_tokens"`
	ContextWindow    int    `json:"context_window"`
	MaxContextLength int    `json:"max_context_length"`
	MaxContextTokens int    `json:"max_context_tokens"`
	TopProvider      struct {
		ContextLength int `json:"context_length"`
	} `json:"top_provider"`
}

// window 按可信度返回该模型声明的上下文窗口（token）；没有字段返回 0。
func (m modelWindowInfo) window() int {
	for _, n := range []int{
		m.ContextLength, m.TopProvider.ContextLength, m.MaxModelLen,
		m.MaxInputTokens, m.ContextWindow, m.MaxContextLength, m.MaxContextTokens,
	} {
		if n > 0 {
			return n
		}
	}
	return 0
}

// ProbeContextWindow 尽力探测指定模型连接的上下文窗口（token）；探测不到返回 0。
// 探测只是优化，任何网络或解析失败都返回 0，不影响连接测试本身。
func (r *Registry) ProbeContextWindow(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) int {
	apiKey, baseURL, modelName, err := r.resolveTarget(id, apiKey, baseURL, modelName)
	if err != nil {
		return 0
	}
	if id == Ollama {
		if window := probeOllamaWindow(ctx, baseURL, apiKey, modelName); window > 0 {
			return window
		}
	}
	endpoint, err := chatModelsEndpoint(baseURL)
	if err != nil {
		return 0
	}
	return probeModelsWindow(ctx, endpoint, apiKey, modelName)
}

// probeModelsWindow 从 OpenAI 兼容的 /models 响应里读取 context_length 等字段。
// 列表里没有窗口字段时，再试单个模型详情接口 /models/{id}。
// 标准 OpenAI /models 通常两者都不提供，此时返回 0。
func probeModelsWindow(ctx context.Context, endpoint, apiKey, modelName string) int {
	body, ok := getProbeBody(ctx, endpoint, apiKey)
	if !ok {
		return 0
	}
	if window := windowFromModelsBody(body, modelName); window > 0 {
		return window
	}
	detailURL, err := modelDetailURL(endpoint, modelName)
	if err != nil {
		return 0
	}
	body, ok = getProbeBody(ctx, detailURL, apiKey)
	if !ok {
		return 0
	}
	var info modelWindowInfo
	if json.Unmarshal(body, &info) != nil {
		return 0
	}
	return info.window()
}

func getProbeBody(ctx context.Context, endpoint, apiKey string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody+1))
	if err != nil || len(body) > maxProbeBody {
		return nil, false
	}
	return body, true
}

// windowFromModelsBody 从 GET /models 的列表响应中找出指定模型的窗口字段。
// 连接测试与窗口探测共用这一次请求结果。
func windowFromModelsBody(body []byte, modelName string) int {
	var parsed struct {
		Data []modelWindowInfo `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0
	}
	for _, item := range parsed.Data {
		if item.ID != modelName && stripModelTag(item.ID) != stripModelTag(modelName) {
			continue
		}
		if n := item.window(); n > 0 {
			return n
		}
	}
	return 0
}

// modelDetailURL 构造 GET /models/{id}，保留模型名中的斜杠作为路径分隔符
// （如 deepseek-ai/DeepSeek-V4.1-Flash），并逐段转义其余特殊字符。
func modelDetailURL(endpoint, modelName string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(u.Path, "/")
	parts := strings.Split(strings.Trim(modelName, "/"), "/")
	for _, part := range parts {
		path += "/" + url.PathEscape(part)
	}
	u.Path = path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// probeOllamaWindow 从 Ollama 的 /api/show 读取 num_ctx 或模型元数据里的 context_length。
// 注意：本地实际生效的上下文还受 OLLAMA_CONTEXT_LENGTH 与显存影响，探测值仅作参考。
func probeOllamaWindow(ctx context.Context, baseURL, apiKey, modelName string) int {
	u, err := modelEndpointURL(baseURL)
	if err != nil {
		return 0
	}
	path := strings.TrimRight(u.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	u.Path = path + "/api/show"
	u.RawQuery = ""
	u.Fragment = ""
	payload, err := json.Marshal(struct {
		Model string `json:"model"`
	}{Model: modelName})
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody+1))
	if err != nil || len(body) > maxProbeBody {
		return 0
	}
	var parsed struct {
		Parameters string         `json:"parameters"`
		ModelInfo  map[string]any `json:"model_info"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0
	}
	for _, line := range strings.Split(parsed.Parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "num_ctx" {
			if n, err := strconv.Atoi(fields[1]); err == nil && n > 0 {
				return n
			}
		}
	}
	for key, value := range parsed.ModelInfo {
		if !strings.HasSuffix(key, ".context_length") {
			continue
		}
		if n := probeInt(value); n > 0 {
			return n
		}
	}
	return 0
}

func probeInt(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

func stripModelTag(name string) string {
	if i := strings.LastIndex(name, ":"); i > 0 {
		return name[:i]
	}
	return name
}
