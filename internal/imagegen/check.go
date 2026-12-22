package imagegen

import (
	"context"
	"net/url"
	"strings"

	"github.com/hellolyx1618/ark/internal/modelcheck"
)

// TestConnection 验证图像生成配置：图像接口可达、API Key 被接受、模型对这把密钥可用。
//
// 它请求同一服务上的 OpenAI 兼容 GET /models 接口，不会真的生成图片、也不会消耗
// 图像生成额度。供应商、接口地址与模型的默认值解析和 Generate 保持一致。
func TestConnection(ctx context.Context, cfg Config) error {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = DefaultProvider
	}
	switch provider {
	case "openai", "openai-compatible":
	default:
		return modelcheck.Errorf(modelcheck.StageInput, "暂不支持图像供应商 %q", cfg.Provider)
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	modelName := strings.TrimSpace(cfg.Model)
	if modelName == "" {
		modelName = DefaultModel
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return modelcheck.Errorf(modelcheck.StageInput, "请先填写图像 API Key")
	}
	if strings.ContainsAny(apiKey, "\r\n") {
		return modelcheck.Errorf(modelcheck.StageInput, "图像 API Key 格式不正确，请重新粘贴密钥")
	}
	endpoint, err := imageModelsEndpoint(baseURL)
	if err != nil {
		return err
	}
	return modelcheck.CheckModels(ctx, endpoint, apiKey, modelName)
}

func imageModelsEndpoint(baseURL string) (string, error) {
	imageURL, err := imagesEndpoint(baseURL)
	if err != nil {
		return "", modelcheck.Errorf(modelcheck.StageInput, "图像接口地址无效，请填写 http:// 或 https:// 开头的完整地址")
	}
	u, err := url.Parse(imageURL)
	if err != nil {
		return "", modelcheck.Errorf(modelcheck.StageInput, "图像接口地址无效，请检查接口地址")
	}
	u.Path = strings.TrimSuffix(u.Path, "/images/generations") + "/models"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
