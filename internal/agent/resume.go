package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/guard"
	"github.com/hellolyx1618/ark/internal/domain"
)

// buildRunMessage 把一轮输入变成 ADK 的用户消息。普通轮次是文本与图片的
// 有序组合；人工审批恢复轮次是一条只带 FunctionResponse 的用户消息。
func buildRunMessage(in RunInput) (*genai.Content, error) {
	if len(in.Resume) > 0 {
		if strings.TrimSpace(in.PromptText()) != "" || in.HasImages() {
			return nil, errors.New("ark/agent: 恢复审批时不能同时发送消息")
		}
		return resumeContent(in.Resume)
	}
	parts := make([]*genai.Part, 0, len(in.Parts))
	for _, part := range in.Parts {
		switch {
		case part.Image != nil:
			parts = append(parts, &genai.Part{InlineData: &genai.Blob{
				MIMEType:    part.Image.MIMEType,
				DisplayName: part.Image.Name,
				Data:        part.Image.Data,
			}})
		case strings.TrimSpace(part.Text) != "":
			parts = append(parts, &genai.Part{Text: strings.TrimSpace(part.Text)})
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("ark/agent: 消息不能为空")
	}
	return &genai.Content{Role: genai.RoleUser, Parts: parts}, nil
}

// resumeContent 把 AG-UI 的 resume 条目转换成 ADK 认的 FunctionResponse。
//
// 工具确认的响应最终会被 ADK 解码为 toolconfirmation.ToolConfirmation，
// 因此顶层必须带 confirmed；表单数据如有需要放在 payload 里，不能直接摊在顶层。
func resumeContent(entries []aguitypes.ResumeEntry) (*genai.Content, error) {
	parts := make([]*genai.Part, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		id := strings.TrimSpace(entry.InterruptID)
		if id == "" {
			return nil, errors.New("ark/agent: ResumeEntry.InterruptID 不能为空")
		}
		if _, ok := seen[id]; ok {
			return nil, fmt.Errorf("ark/agent: 重复的 ResumeEntry.InterruptID：%s", id)
		}
		seen[id] = struct{}{}

		response, err := resumeResponse(entry)
		if err != nil {
			return nil, err
		}
		parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
			ID:       id,
			Name:     toolconfirmation.FunctionCallName,
			Response: response,
		}})
	}
	return &genai.Content{Role: genai.RoleUser, Parts: parts}, nil
}

func resumeResponse(entry aguitypes.ResumeEntry) (map[string]any, error) {
	switch entry.Status {
	case aguitypes.ResumeStatusCancelled:
		// 用户放弃这次操作：告诉 ADK 这是拒绝，让 run 继续收尾，而不是留下
		// 一个永远没有 FunctionResponse 的挂起调用。
		return map[string]any{"confirmed": false}, nil
	case aguitypes.ResumeStatusResolved:
		payload, err := resumePayload(entry.Payload)
		if err != nil {
			return nil, fmt.Errorf("ark/agent: 解析审批结果失败（%s）：%w", entry.InterruptID, err)
		}
		if _, ok := payload["confirmed"].(bool); !ok {
			return nil, fmt.Errorf("ark/agent: 审批结果必须包含布尔字段 confirmed（%s）", entry.InterruptID)
		}
		return payload, nil
	default:
		return nil, fmt.Errorf("ark/agent: ResumeEntry.Status 只能是 resolved 或 cancelled，实际 %q", entry.Status)
	}
}

func resumePayload(payload any) (map[string]any, error) {
	if payload == nil {
		return nil, errors.New("payload 为空")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("payload 必须是 JSON 对象")
	}
	return out, nil
}

// validateResume 确认 resume 指向的 interrupt 确实还在等待回答，避免把错误的
// ID 当成普通消息开始一轮全新运行。
func (r *Runner) validateResume(ctx context.Context, in RunInput) error {
	if r == nil || r.sessions == nil {
		return nil
	}
	resp, err := r.sessions.Get(ctx, &session.GetRequest{
		AppName:   domain.AgentAppName,
		UserID:    domain.AgentUserID,
		SessionID: strings.TrimSpace(in.SessionID),
	})
	if err != nil {
		return fmt.Errorf("ark/agent: 读取会话失败：%w", err)
	}
	pending := pendingConfirmationIDs(resp.Session.Events())
	provided := make(map[string]struct{}, len(in.Resume))
	for _, entry := range in.Resume {
		id := strings.TrimSpace(entry.InterruptID)
		if _, ok := pending[id]; !ok {
			return fmt.Errorf("ark/agent: interrupt %q 不在待处理列表中，无法恢复", id)
		}
		provided[id] = struct{}{}
	}
	for id := range pending {
		if _, ok := provided[id]; !ok {
			return fmt.Errorf("ark/agent: 恢复时必须回答所有待处理 interrupt，缺少 %q", id)
		}
	}
	return nil
}

// priorTurnTokens 统计审批恢复所属逻辑轮次在之前 run 中已经花掉的 token。
// 审批恢复复用同一个 ADK invocation ID，所以按待确认调用所在的 invocation
// 汇总已落库的非分片事件用量（含这段时间内的压缩摘要），与 chat 层按 invocation
// 合并 Turn.Usage 同口径；读取失败时返回 0，不阻断审批恢复。
func (r *Runner) priorTurnTokens(ctx context.Context, sessionID string, entries []aguitypes.ResumeEntry) int64 {
	if r.sessions == nil || len(entries) == 0 {
		return 0
	}
	resp, err := r.sessions.Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: strings.TrimSpace(sessionID),
	})
	if err != nil || resp == nil || resp.Session == nil {
		return 0
	}
	pending := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if id := strings.TrimSpace(e.InterruptID); id != "" {
			pending[id] = struct{}{}
		}
	}
	var all []*session.Event
	for ev := range resp.Session.Events().All() {
		all = append(all, ev)
	}
	invocations := make(map[string]struct{})
	var turnStart time.Time
	for _, ev := range all {
		if ev == nil || ev.Content == nil {
			continue
		}
		for _, part := range ev.Content.Parts {
			if part == nil || part.FunctionCall == nil || part.FunctionCall.Name != toolconfirmation.FunctionCallName {
				continue
			}
			if _, ok := pending[part.FunctionCall.ID]; !ok {
				continue
			}
			invocations[ev.InvocationID] = struct{}{}
			if turnStart.IsZero() || (!ev.Timestamp.IsZero() && ev.Timestamp.Before(turnStart)) {
				turnStart = ev.Timestamp
			}
		}
	}
	if len(invocations) == 0 {
		return 0
	}
	var total int64
	for _, ev := range all {
		if ev == nil || ev.Partial || ev.UsageMetadata == nil {
			continue
		}
		_, sameTurn := invocations[ev.InvocationID]
		compactionInTurn := ev.Actions.Compaction != nil && !turnStart.IsZero() && !ev.Timestamp.Before(turnStart)
		if !sameTurn && !compactionInTurn {
			continue
		}
		total += guard.TokenUsageTotal(ev.UsageMetadata)
	}
	return total
}

func pendingConfirmationIDs(events session.Events) map[string]struct{} {
	pending := map[string]struct{}{}
	if events == nil {
		return pending
	}
	for i := 0; i < events.Len(); i++ {
		ev := events.At(i)
		if ev == nil || ev.Content == nil {
			continue
		}
		for _, part := range ev.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionCall != nil && part.FunctionCall.Name == toolconfirmation.FunctionCallName {
				pending[part.FunctionCall.ID] = struct{}{}
			}
			if part.FunctionResponse != nil {
				delete(pending, part.FunctionResponse.ID)
			}
		}
	}
	return pending
}
