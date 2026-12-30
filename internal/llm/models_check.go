// 通过 OpenAI 兼容的模型列表接口验证一份模型连接配置。
//
// 它只发送 GET /models 请求：能确认网络可达、API Key 被接受，以及所填模型对这把
// 密钥可见，又不会消耗对话或图像生成的额度。endpoint 由调用方按各自供应商的约定
// 拼好（例如 https://api.deepseek.com/models）。
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Stage 说明一次连接测试卡在哪一环，界面据此解释失败原因。
type Stage string

const (
	StageInput    Stage = "input"    // 表单内容不完整或不合法
	StageNetwork  Stage = "network"  // 连不上：DNS、超时、拒绝连接等
	StageAuth     Stage = "auth"     // 接口可达，但 API Key 被拒绝
	StageModel    Stage = "model"    // 密钥有效，但模型不在可用列表里
	StageEndpoint Stage = "endpoint" // 接口地址不对，或返回的不是模型列表
	StageService  Stage = "service"  // 限流、额度或服务端错误
)

// Error 是带阶段的连接测试错误；Message 可以直接显示给用户。
type Error struct {
	Stage   Stage
	Message string
	cause   error
}

// Error 实现 error。
func (e *Error) Error() string { return e.Message }

// Unwrap 保留底层网络错误，便于调用方判断是否超时或取消。
func (e *Error) Unwrap() error { return e.cause }

// Errorf 构造一条可以直接展示的连接测试错误。
func Errorf(stage Stage, format string, args ...any) error {
	return &Error{Stage: stage, Message: fmt.Sprintf(format, args...)}
}

// StageOf 返回 err 的连接测试阶段；不是本包的错误返回空串。
func StageOf(err error) Stage {
	var target *Error
	if errors.As(err, &target) {
		return target.Stage
	}
	return ""
}

const maxModelsBody = 8 << 20

// CheckModels 请求 endpoint 的模型列表，确认 apiKey 被接受且 model 在列表中。
//
// 返回的错误都是 *Error：401/403 归为密钥问题，404 归为接口地址，429 和 5xx
// 归为服务问题，模型不在列表里归为模型问题。网络错误会指出是超时、找不到主机
// 还是连接被拒绝，并去掉可能会带查询参数的完整 URL。
func CheckModels(ctx context.Context, endpoint, apiKey, model string) error {
	_, err := CheckModelsWithWindow(ctx, endpoint, apiKey, model)
	return err
}

// CheckModelsWithWindow 与 CheckModels 相同，但顺带从同一次 /models 响应里
// 提取该模型的上下文窗口（token）；响应没有窗口字段时返回 0。
func CheckModelsWithWindow(ctx context.Context, endpoint, apiKey, model string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, &Error{Stage: StageInput, Message: "模型列表接口地址无效，请检查接口地址", cause: err}
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, networkError(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody+1))
	if err != nil {
		return 0, networkError(ctx, err)
	}
	if len(body) > maxModelsBody {
		return 0, &Error{Stage: StageEndpoint, Message: "接口返回的模型列表过大，请确认填写的是 OpenAI 兼容接口地址"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, statusError(resp.StatusCode, providerMessage(body, apiKey))
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, &Error{Stage: StageEndpoint, Message: "接口返回的不是模型列表，请确认填写的是 OpenAI 兼容接口地址", cause: err}
	}
	if parsed.Data == nil {
		return 0, &Error{Stage: StageEndpoint, Message: "接口返回中没有模型列表，请确认填写的是 OpenAI 兼容接口地址"}
	}
	for _, item := range parsed.Data {
		if item.ID == model {
			return windowFromModelsBody(body, model), nil
		}
	}
	names := availableNames(parsed.Data)
	message := fmt.Sprintf("该密钥下没有模型「%s」，请检查模型名称", model)
	if names != "" {
		message += "。可用模型：" + names
	} else {
		message += "。接口返回了 0 个可用模型"
	}
	return 0, &Error{Stage: StageModel, Message: message}
}

func networkError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &Error{Stage: StageNetwork, Message: "连接超时：接口没有在限定时间内响应，请检查网络或接口地址", cause: err}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Stage: StageNetwork, Message: "连接测试已取消", cause: err}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return &Error{Stage: StageNetwork, Message: fmt.Sprintf("找不到主机 %q，请检查网络或接口地址", dnsErr.Name), cause: err}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &Error{Stage: StageNetwork, Message: "连接被拒绝，请确认接口地址正确且服务已启动", cause: err}
	}
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		cause = urlErr.Err
	}
	return &Error{Stage: StageNetwork, Message: "无法连接接口地址：" + clipText(cause.Error(), 140), cause: err}
}

func statusError(status int, detail string) error {
	suffix := ""
	if detail != "" {
		suffix = "：" + detail
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &Error{Stage: StageAuth, Message: fmt.Sprintf("API Key 无效或没有权限（HTTP %d）%s", status, suffix)}
	case http.StatusNotFound:
		return &Error{Stage: StageEndpoint, Message: fmt.Sprintf("没有找到模型列表接口（HTTP 404）%s。请检查接口地址是否为 OpenAI 兼容地址", suffix)}
	case http.StatusTooManyRequests:
		return &Error{Stage: StageService, Message: fmt.Sprintf("请求过于频繁或额度不足（HTTP 429）%s", suffix)}
	default:
		return &Error{Stage: StageService, Message: fmt.Sprintf("接口返回错误（HTTP %d）%s", status, suffix)}
	}
}

func providerMessage(body []byte, apiKey string) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	text := ""
	if json.Unmarshal(body, &parsed) == nil {
		text = strings.TrimSpace(parsed.Error.Message)
		if text == "" {
			text = strings.TrimSpace(parsed.Message)
		}
	}
	if text == "" {
		text = strings.TrimSpace(string(body))
	}
	if strings.HasPrefix(text, "<") {
		text = "服务返回了网页而不是接口响应"
	}
	text = strings.Join(strings.Fields(text), " ")
	if apiKey != "" {
		text = strings.ReplaceAll(text, apiKey, "…")
	}
	return clipText(text, 160)
}

func availableNames(data []struct {
	ID string `json:"id"`
}) string {
	var all []string
	for _, item := range data {
		if item.ID != "" {
			all = append(all, item.ID)
		}
	}
	if len(all) == 0 {
		return ""
	}
	shown := all
	if len(shown) > 5 {
		shown = shown[:5]
	}
	text := strings.Join(shown, "、")
	if len(all) > len(shown) {
		text += fmt.Sprintf(" 等 %d 个", len(all))
	}
	return text
}

func clipText(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
