package agent

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/model"
)

// CreateSession 在 run 之前显式创建 ADK session，返回真实 session ID。
// 对齐 adk-web：客户端先建 session，再带着 sessionID 去 run。
func (r *Runner) CreateSession(ctx context.Context, title string) (string, error) {
	title = strings.TrimSpace(title)
	state := map[string]any{}
	if title != "" {
		state["__session_metadata__"] = map[string]any{"displayName": title}
	}
	resp, err := r.sessions.Create(ctx, &session.CreateRequest{
		AppName: model.AgentAppName,
		UserID:  model.AgentUserID,
		State:   state,
	})
	if err != nil {
		return "", fmt.Errorf("ark/agent: 创建会话失败：%w", err)
	}
	id := resp.Session.ID()
	if title != "" {
		if err := r.conversations.RenameConversation(ctx, id, title); err != nil {
			_ = r.sessions.Delete(ctx, &session.DeleteRequest{
				AppName:   model.AgentAppName,
				UserID:    model.AgentUserID,
				SessionID: id,
			})
			return "", fmt.Errorf("ark/agent: 保存会话标题失败：%w", err)
		}
	}
	return id, nil
}

// textParts 取一条内容里的正文，跳过思考内容。
func textParts(content *genai.Content) string {
	if content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range content.Parts {
		if part != nil && !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

// GenerateSessionTitle 用当前配置的 LLM 为首问生成短标题。
// 失败、超时或输出为空时返回空串，由调用方回退到截断标题。
func (r *Runner) GenerateSessionTitle(ctx context.Context, query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	mdl, err := r.buildTitleModel(ctx)
	if err != nil {
		log.Printf("ark/agent: 构造会话标题模型失败：%v", err)
		return ""
	}
	temperature := float32(0.2)
	prompt := "请给下面这段用户问题起一个会话标题。\n" +
		"要求：只输出标题本身；不超过 20 个汉字；保留关键主题；\n" +
		"不要引号、句号、Markdown、解释或前后缀。\n" +
		"用户问题：\n" + query
	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(prompt, genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			MaxOutputTokens: 64,
			Temperature:     &temperature,
		},
	}
	var title string
	for resp, err := range mdl.GenerateContent(ctx, req, false) {
		if err != nil {
			log.Printf("ark/agent: 生成会话标题失败：%v", err)
			return ""
		}
		if resp == nil || resp.Partial || resp.ErrorMessage != "" {
			continue
		}
		title = textParts(resp.Content)
	}
	title = cleanSessionTitle(title)
	if title == "" {
		log.Printf("ark/agent: 会话标题模型没有返回可用正文，回退到截断标题")
	}
	return title
}

// DisplayNameFromQuery 生成不超过 20 字的兜底标题：超过 20 字取前 17 字加省略号。
func DisplayNameFromQuery(query string) string {
	text := strings.TrimSpace(query)
	runes := []rune(text)
	if len(runes) <= 20 {
		return text
	}
	return string(runes[:17]) + "..."
}

// sessionTitle 确定首轮会话的标题：短问句直接用原句，长问句尝试让模型摘要，
// 失败或超时则回退到截断标题。
func (r *Runner) sessionTitle(ctx context.Context, query string) string {
	title := DisplayNameFromQuery(query)
	if len([]rune(strings.TrimSpace(query))) <= 20 {
		return title
	}
	titleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if generated := r.GenerateSessionTitle(titleCtx, query); generated != "" {
		return generated
	}
	return title
}

// UpdateSessionTitle 更新已创建会话的标题；首问流程在 CreateSession 前定稿，不再依赖它异步回填。
func (r *Runner) UpdateSessionTitle(ctx context.Context, sessionID, title string) error {
	return r.conversations.RenameConversation(ctx, sessionID, title)
}

func cleanSessionTitle(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
	s = strings.Trim(s, `"'“”‘’`)
	s = strings.TrimSpace(strings.TrimRight(s, "。！？.!?；;"))
	runes := []rune(s)
	if len(runes) > 20 {
		return string(runes[:17]) + "..."
	}
	return s
}

// RecentMessages 暴露最近几轮对话，供界面或测试检查历史；历史由 ADK session.Service 持久化。
func (r *Runner) RecentMessages(ctx context.Context, sessionID string, limit int) ([]model.Message, error) {
	return r.conversations.RecentMessages(ctx, sessionID, limit)
}
