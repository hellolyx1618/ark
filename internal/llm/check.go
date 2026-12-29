package llm

import (
	"context"
	"net/url"
	"strings"
)

const defaultOpenAIBaseURL = "https://api.openai.com/v1"

// TestConnection 验证一组对话模型配置：网络可达、API Key 被接受、模型对该密钥可用。
//
// 它走 OpenAI 兼容的 GET /models 接口，不会发起对话，也不消耗对话额度。供应商、
// 模型与接口地址的默认值解析和 Build 保持一致。
func (r *Registry) TestConnection(ctx context.Context, id ProviderID, apiKey, baseURL, modelName string) error {
	apiKey, baseURL, modelName, err := r.resolveTarget(id, apiKey, baseURL, modelName)
	if err != nil {
		return err
	}
	endpoint, err := chatModelsEndpoint(baseURL)
	if err != nil {
		return err
	}
	return CheckModels(ctx, endpoint, apiKey, modelName)
}

// resolveTarget 按供应商预设补全并校验一次连接测试的四个参数。
func (r *Registry) resolveTarget(id ProviderID, apiKey, baseURL, modelName string) (string, string, string, error) {
	p, ok := r.providers[id]
	if !ok {
		return "", "", "", Errorf(StageInput, "未知的供应商 %q，请重新选择供应商", id)
	}
	apiKey = strings.TrimSpace(apiKey)
	baseURL = strings.TrimSpace(baseURL)
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = p.DefaultModel
	}
	modelName = CanonicalModelName(id, modelName)
	if baseURL == "" {
		baseURL = p.DefaultBaseURL
		if baseURL == "" && id == OpenAI {
			// 与 SDK 的默认地址保持一致：Build 不显式传 BaseURL 时也走这里。
			baseURL = defaultOpenAIBaseURL
		}
	}
	if modelName == "" {
		return "", "", "", Errorf(StageInput, "请先填写模型名称")
	}
	if baseURL == "" {
		return "", "", "", Errorf(StageInput, "该供应商需要填写接口地址")
	}
	if strings.ContainsAny(apiKey, "\r\n") {
		return "", "", "", Errorf(StageInput, "API Key 格式不正确，请重新粘贴密钥")
	}
	isLocal := isLocalBaseURL(baseURL)
	if isLocal && apiKey == "" && id == Ollama {
		// 与 Build 一致：Ollama 不需要密钥，但 OpenAI SDK 要求非空。
		apiKey = "ollama"
	}
	if !isLocal && apiKey == "" {
		return "", "", "", Errorf(StageInput, "请先填写 API Key")
	}
	return apiKey, baseURL, modelName, nil
}

func chatModelsEndpoint(baseURL string) (string, error) {
	u, err := modelEndpointURL(baseURL)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(path, "/chat/completions") {
		path = strings.TrimSuffix(path, "/chat/completions")
	}
	u.Path = path + "/models"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func modelEndpointURL(baseURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, Errorf(StageInput, "接口地址需为 http:// 或 https:// 开头的完整地址")
	}
	if u.User != nil {
		return nil, Errorf(StageInput, "接口地址不能包含用户名或密码")
	}
	return u, nil
}
