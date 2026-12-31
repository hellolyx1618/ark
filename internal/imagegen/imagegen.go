// Package imagegen 调用独立的图像生成后端。当前支持 OpenAI 兼容的
// POST /images/generations 接口；它和对话模型配置分开，默认 DeepSeek 继续
// 只负责聊天。
package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
)

const (
	SettingProvider = "image.provider"
	SettingAPIKey   = "image.apiKey"
	SettingBaseURL  = "image.baseURL"
	SettingModel    = "image.model"

	DefaultProvider = "openai"
	DefaultBaseURL  = "https://api.openai.com/v1"
	DefaultModel    = "gpt-image-1"
)

// Enabled 控制图像生成在对话工具和设置页中的入口。当前先关闭该功能，
// 实现、配置读取与测试都保留；改成 true 后入口会重新出现。
const Enabled = false

// Config 是图像生成后端的连接配置。
type Config struct {
	Provider string
	APIKey   string
	BaseURL  string
	Model    string
}

// Result 是一次图像生成的结果。
type Result struct {
	Data     []byte
	MimeType string
}

// DefaultConfig 返回默认图像后端配置。
func DefaultConfig() Config {
	return Config{
		Provider: DefaultProvider,
		BaseURL:  DefaultBaseURL,
		Model:    DefaultModel,
	}
}

var imageHTTPClient = &http.Client{Timeout: 5 * time.Minute}

// Generate 根据提示词生成一张图片。当前只支持 OpenAI 兼容的 Images API。
func Generate(ctx context.Context, cfg Config, prompt, size string) (Result, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return Result{}, errors.New("ark/imagegen: prompt 不能为空")
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = DefaultProvider
	}
	switch provider {
	case "openai", "openai-compatible":
	default:
		return Result{}, fmt.Errorf("ark/imagegen: 暂不支持图像供应商 %q", cfg.Provider)
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	endpoint, err := imagesEndpoint(baseURL)
	if err != nil {
		return Result{}, err
	}
	modelName := strings.TrimSpace(cfg.Model)
	if modelName == "" {
		modelName = DefaultModel
	}
	if strings.TrimSpace(size) == "" {
		size = "1024x1024"
	}
	payload, err := json.Marshal(struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
		N      int    `json:"n"`
		Size   string `json:"size,omitempty"`
	}{Model: modelName, Prompt: prompt, N: 1, Size: strings.TrimSpace(size)})
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(cfg.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := imageHTTPClient.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("ark/imagegen: 请求图像接口：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes()))
	if err != nil {
		return Result{}, fmt.Errorf("ark/imagegen: 读取图像响应：%w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("ark/imagegen: 图像接口返回 %s：%s", resp.Status, imageAPIError(body))
	}
	var parsed struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Result{}, fmt.Errorf("ark/imagegen: 解析图像响应：%w", err)
	}
	if len(parsed.Data) == 0 {
		return Result{}, errors.New("ark/imagegen: 图像接口没有返回图片")
	}
	item := parsed.Data[0]
	if encoded := strings.TrimSpace(item.B64JSON); encoded != "" {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return Result{}, fmt.Errorf("ark/imagegen: 解码图片：%w", err)
		}
		if len(data) > domain.MaxFileSize {
			return Result{}, fmt.Errorf("ark/imagegen: 图片超过 %d 字节上限", domain.MaxFileSize)
		}
		mime := http.DetectContentType(data)
		if !strings.HasPrefix(mime, "image/") {
			return Result{}, fmt.Errorf("ark/imagegen: 返回内容不是图片：%s", mime)
		}
		return Result{Data: data, MimeType: mime}, nil
	}
	if imageURL := strings.TrimSpace(item.URL); imageURL != "" {
		return fetchImage(ctx, imageURL)
	}
	return Result{}, errors.New("ark/imagegen: 图像响应缺少 b64_json 与 url")
}

func imagesEndpoint(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("ark/imagegen: 图像接口地址无效：%q", base)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("ark/imagegen: 图像接口地址必须是 http 或 https：%q", base)
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(path, "/images/generations"):
	case strings.HasSuffix(path, "/v1"):
		path += "/images/generations"
	default:
		path += "/v1/images/generations"
	}
	u.Path = path
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func fetchImage(ctx context.Context, rawURL string) (Result, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return Result{}, fmt.Errorf("ark/imagegen: 图片地址无效：%q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Result{}, err
	}
	resp, err := imageHTTPClient.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("ark/imagegen: 下载图片：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Result{}, fmt.Errorf("ark/imagegen: 图片下载返回 %s：%s", resp.Status, imageAPIError(body))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, domain.MaxFileSize+1))
	if err != nil {
		return Result{}, fmt.Errorf("ark/imagegen: 读取图片：%w", err)
	}
	if len(data) > domain.MaxFileSize {
		return Result{}, fmt.Errorf("ark/imagegen: 图片超过 %d 字节上限", domain.MaxFileSize)
	}
	mime := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	mime = strings.ToLower(mime)
	if !strings.HasPrefix(mime, "image/") {
		mime = http.DetectContentType(data)
	}
	if !strings.HasPrefix(mime, "image/") {
		return Result{}, fmt.Errorf("ark/imagegen: 返回内容不是图片：%s", mime)
	}
	return Result{Data: data, MimeType: mime}, nil
}

func maxResponseBytes() int64 {
	// base64 会让响应体比实际图片大约 4/3；留出 JSON 包装空间。
	return int64(domain.MaxFileSize)*4/3 + 2<<20
}

func imageAPIError(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return parsed.Error.Message
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200]
	}
	if text == "" {
		return "空错误响应"
	}
	return text
}
