package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/usage"
	"github.com/hellolyx1618/ark/internal/utils"
)

// createSession 创建 ADK session 并写入标题，返回真实 session ID。
// 只由 Runner.Run 在首轮 SessionID 为空时调用。
func (r *Runner) createSession(ctx context.Context, title string) (string, error) {
	title = strings.TrimSpace(title)
	state := map[string]any{}
	if title != "" {
		state["__session_metadata__"] = map[string]any{"displayName": title}
	}
	resp, err := r.sessions.Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
		State:   state,
	})
	if err != nil {
		return "", fmt.Errorf("ark/agent: 创建会话失败：%w", err)
	}
	id := resp.Session.ID()
	if title != "" {
		if err := r.conversations.RenameConversation(ctx, id, title); err != nil {
			_ = r.sessions.Delete(ctx, &session.DeleteRequest{
				AppName:   domain.AgentAppName,
				UserID:    domain.AgentUserID,
				SessionID: id,
			})
			return "", fmt.Errorf("ark/agent: 保存会话标题失败：%w", err)
		}
	}
	return id, nil
}

// persistSideUsage 把旁路调用用量写成一条只有 CustomMetadata 的事件，随会话
// 事件持久化；它没有 Content，不会进入模型提示词。历史回放时按 side_usage
// 侧袋识别为旁路调用，EventID 保证重复回放不重复计数。写入失败只记日志。
func (r *Runner) persistSideUsage(ctx context.Context, sessionID, kind string, us []usage.TurnUsage) {
	if r.sessions == nil || len(us) == 0 {
		return
	}
	resp, err := r.sessions.Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if err != nil || resp == nil || resp.Session == nil {
		slog.Warn("ark/agent: 读取会话失败，旁路用量无法落库", "session", sessionID, "err", err)
		return
	}
	for _, u := range us {
		ev := &session.Event{
			Author: usage.SideUsageAuthor,
			LLMResponse: adkmodel.LLMResponse{
				CustomMetadata: usage.SideUsageMetadata(kind, u.ModelVersion, u),
			},
		}
		if err := r.sessions.AppendEvent(ctx, resp.Session, ev); err != nil {
			slog.Warn("ark/agent: 写入旁路用量失败", "session", sessionID, "kind", kind, "err", err)
			return
		}
	}
}

// persistTurnUsage 把一轮结束时的上下文占用结果写成一条 turn_usage 侧袋
// 事件（无 Content，InvocationID 与所属轮次相同）。历史回放据此直接还原每轮
// 占用与最近一次请求分项，不再从事件流重算。写库不能用调用方的 ctx（用户
// 停止或墙钟到期时它可能已经结束），需要短超时的独立 context；写入失败只记
// 日志，不影响已经完成的回答。
func (r *Runner) persistTurnUsage(ctx context.Context, sessionID, invocationID string, used int64, estimated bool, bd *usage.ContextUsageBreakdown) {
	if r.sessions == nil || sessionID == "" || invocationID == "" || (used <= 0 && bd == nil) {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistRunErrorTimeout)
	defer cancel()
	resp, err := r.sessions.Get(writeCtx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if err != nil || resp == nil || resp.Session == nil {
		slog.Warn("ark/agent: 读取会话失败，本轮上下文结果无法落库", "session", sessionID, "err", err)
		return
	}
	ev := session.NewEvent(writeCtx, invocationID)
	ev.Author = usage.TurnContextAuthor
	ev.LLMResponse.CustomMetadata = usage.TurnContextMetadata(used, estimated, bd)
	if err := r.sessions.AppendEvent(writeCtx, resp.Session, ev); err != nil {
		slog.Warn("ark/agent: 写入本轮上下文结果失败", "session", sessionID, "err", err)
	}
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

// generateSessionTitle 用当前配置的 LLM 为首问生成短标题，并返回标题模型
// 调用的旁路用量。它是旁路调用：计入预算与会话总量，但不属于任何一轮对话
// 的页脚；失败、超时或输出为空时标题返回空串（由调用方回退到截断标题），
// 已经消耗的用量仍返回。
func (r *Runner) generateSessionTitle(ctx context.Context, query string) (string, []usage.TurnUsage) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", nil
	}
	mdl, err := r.buildTitleModel(ctx)
	if err != nil {
		slog.Warn("ark/agent: 构造会话标题模型失败", "err", err)
		return "", nil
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
	var side []usage.TurnUsage
	for resp, genErr := range mdl.GenerateContent(ctx, req, false) {
		if resp != nil && !resp.Partial && resp.UsageMetadata != nil {
			u := usage.FromGenaiMetadata(resp.UsageMetadata, resp.CustomMetadata)
			if u.ModelVersion == "" {
				u.ModelVersion = strings.TrimSpace(resp.ModelVersion)
			}
			if !u.Empty() {
				side = append(side, u)
			}
		}
		if genErr != nil {
			slog.Warn("ark/agent: 生成会话标题失败", "err", genErr)
			return "", side
		}
		if resp == nil || resp.Partial || resp.ErrorMessage != "" {
			continue
		}
		title = textParts(resp.Content)
	}
	title = cleanSessionTitle(title)
	if title == "" {
		slog.Warn("ark/agent: 会话标题模型没有返回可用正文，回退到截断标题")
	}
	return title, side
}

// sessionTitleWithUsage 确定首轮会话的标题：短问句直接用原句，长问句尝试让
// 模型摘要，失败或超时则回退到截断标题；同时返回标题模型调用的旁路用量。
func (r *Runner) sessionTitleWithUsage(ctx context.Context, query string) (string, []usage.TurnUsage) {
	query = strings.TrimSpace(query)
	if query == "" {
		// 纯图片提问没有文本可摘要，也不把图片塞给标题模型。
		return "图片提问", nil
	}
	title := utils.ConversationTitleFromQuery(query)
	if len([]rune(strings.TrimSpace(query))) <= 20 {
		return title, nil
	}
	titleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	generated, side := r.generateSessionTitle(titleCtx, query)
	if generated != "" {
		return generated, side
	}
	return title, side
}

// UpdateSessionTitle 更新已创建会话的标题；首问流程在 createSession 前定稿，不再依赖它异步回填。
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
