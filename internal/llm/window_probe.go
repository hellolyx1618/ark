package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const maxProbeBody = 8 << 20

// ProbeContextWindow 尽力探测指定模型连接的上下文窗口（token）；探测不到返回 0。
// 探测只是优化，任何网络或解析失败都返回 0，不影响连接测试本身。
func (r *Registry) ProbeContextWindow(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) int {
	apiKey, baseURL, modelName, err := r.resolveTarget(id, apiKey, baseURL, modelName)
	if err != nil {
		return 0
	}
	if id == Ollama {
		if n := probeOllamaWindow(ctx, baseURL, modelName); n > 0 {
			return n
		}
	}
	endpoint, err := chatModelsEndpoint(baseURL)
	if err != nil {
		return 0
	}
	return probeModelsWindow(ctx, endpoint, apiKey, modelName)
}

// probeModelsWindow 从 OpenAI 兼容的 /models 响应里读取 context_length 等字段。
// OpenRouter 等网关提供该字段；标准 OpenAI /models 通常不提供，此时返回 0。
func probeModelsWindow(ctx context.Context, endpoint, apiKey, modelName string) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("Accept", "application/json")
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
		Data []struct {
			ID            string `json:"id"`
			ContextLength int    `json:"context_length"`
			MaxModelLen   int    `json:"max_model_len"`
			TopProvider   struct {
				ContextLength int `json:"context_length"`
			} `json:"top_provider"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0
	}
	for _, item := range parsed.Data {
		if item.ID != modelName && stripModelTag(item.ID) != stripModelTag(modelName) {
			continue
		}
		for _, n := range []int{item.ContextLength, item.TopProvider.ContextLength, item.MaxModelLen} {
			if n > 0 {
				return n
			}
		}
	}
	return 0
}

// probeOllamaWindow 从 Ollama 的 /api/show 读取 num_ctx 或模型元数据里的 context_length。
// 注意：本地实际生效的上下文还受 OLLAMA_CONTEXT_LENGTH 与显存影响，探测值仅作参考。
func probeOllamaWindow(ctx context.Context, baseURL, modelName string) int {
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
