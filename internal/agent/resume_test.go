package agent

import (
	"context"
	"strings"
	"testing"

	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/domain"
)

func TestResumeContentBuildsConfirmationResponses(t *testing.T) {
	content, err := resumeContent([]aguitypes.ResumeEntry{
		{
			InterruptID: "intr-1",
			Status:      aguitypes.ResumeStatusResolved,
			Payload: map[string]any{
				"confirmed": true,
				"payload":   map[string]any{"path": "/tmp/a.md"},
			},
		},
		{
			InterruptID: "intr-2",
			Status:      aguitypes.ResumeStatusCancelled,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if content.Role != genai.RoleUser || len(content.Parts) != 2 {
		t.Fatalf("恢复消息结构不正确：%+v", content)
	}
	first := content.Parts[0].FunctionResponse
	if first.ID != "intr-1" || first.Name != toolconfirmation.FunctionCallName {
		t.Fatalf("第一个 FunctionResponse 不正确：%+v", first)
	}
	if first.Response["confirmed"] != true {
		t.Fatalf("批准响应不正确：%+v", first.Response)
	}
	if payload, ok := first.Response["payload"].(map[string]any); !ok || payload["path"] != "/tmp/a.md" {
		t.Fatalf("表单 payload 应原样保留：%+v", first.Response)
	}
	second := content.Parts[1].FunctionResponse
	if second.ID != "intr-2" || second.Response["confirmed"] != false {
		t.Fatalf("取消响应不正确：%+v", second)
	}
}

func TestResumeContentRejectsBadPayloads(t *testing.T) {
	cases := []struct {
		name    string
		entries []aguitypes.ResumeEntry
		want    string
	}{
		{
			name:    "缺少 confirmed",
			entries: []aguitypes.ResumeEntry{{InterruptID: "i1", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"path": "/tmp/a"}}},
			want:    "confirmed",
		},
		{
			name: "重复 ID",
			entries: []aguitypes.ResumeEntry{
				{InterruptID: "i1", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"confirmed": true}},
				{InterruptID: "i1", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"confirmed": false}},
			},
			want: "重复",
		},
		{
			name:    "非法状态",
			entries: []aguitypes.ResumeEntry{{InterruptID: "i1", Status: "unknown"}},
			want:    "resolved 或 cancelled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resumeContent(tc.entries)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 = %v，期望包含 %q", err, tc.want)
			}
		})
	}
}

func TestValidateResumeRequiresAllPendingInterrupts(t *testing.T) {
	ctx := context.Background()
	sessions := session.InMemoryService()
	req := &session.CreateRequest{AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: "s1"}
	if _, err := sessions.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	resp, err := sessions.Get(ctx, &session.GetRequest{AppName: req.AppName, UserID: req.UserID, SessionID: req.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	sess := resp.Session
	for _, id := range []string{"conf-1", "conf-2"} {
		ev := &session.Event{
			ID:           "ev-" + id,
			InvocationID: "inv-1",
			Author:       "ark_agent",
			Content: &genai.Content{
				Role: genai.RoleModel,
				Parts: []*genai.Part{{
					FunctionCall: &genai.FunctionCall{ID: id, Name: toolconfirmation.FunctionCallName},
				}},
			},
		}
		if err := sessions.AppendEvent(ctx, sess, ev); err != nil {
			t.Fatal(err)
		}
	}

	r := &Runner{sessions: sessions}
	one := []aguitypes.ResumeEntry{{InterruptID: "conf-1", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"confirmed": true}}}
	if err := r.validateResume(ctx, RunInput{SessionID: "s1", Resume: one}); err == nil || !strings.Contains(err.Error(), "所有待处理") {
		t.Fatalf("只回答一个 pending interrupt 应报错：%v", err)
	}
	all := append(one, aguitypes.ResumeEntry{InterruptID: "conf-2", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"confirmed": false}})
	if err := r.validateResume(ctx, RunInput{SessionID: "s1", Resume: all}); err != nil {
		t.Fatalf("全部回答后应通过校验：%v", err)
	}
	wrong := []aguitypes.ResumeEntry{{InterruptID: "conf-3", Status: aguitypes.ResumeStatusResolved, Payload: map[string]any{"confirmed": true}}}
	if err := r.validateResume(ctx, RunInput{SessionID: "s1", Resume: wrong}); err == nil {
		t.Fatal("未知 interrupt 应报错")
	}
}
