package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

func TestFromADKEventCallResponseParallel(t *testing.T) {
	at := time.Unix(1_000, 0)
	callEvent := &session.Event{
		ID:           "e1",
		InvocationID: "inv-1",
		Timestamp:    at,
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "search_photos", Args: map[string]any{"query": "北京"}}},
			{FunctionCall: &genai.FunctionCall{ID: "c2", Name: "query_people", Args: map[string]any{"name": "小明"}}},
		}},
	}
	got := FromADKEvent(callEvent, nil)
	if len(got) != 2 {
		t.Fatalf("期望 2 个 Call 事件，得到 %d", len(got))
	}
	if got[0].Kind != StepCall || got[0].Key() != "inv-1:c1" || got[0].Title != "照片检索" {
		t.Fatalf("第一个 Call 事件不正确：%+v", got[0])
	}
	if got[0].ArgsText != "“北京”" {
		t.Fatalf("参数摘要不正确：%q", got[0].ArgsText)
	}
	if got[1].ArgsText != "name: 小明" {
		t.Fatalf("人物参数摘要不正确：%q", got[1].ArgsText)
	}
	if got[1].Key() != "inv-1:c2" || got[1].Title != "查询人物" {
		t.Fatalf("第二个 Call 事件不正确：%+v", got[1])
	}

	responseEvent := &session.Event{
		ID:           "e2",
		InvocationID: "inv-1",
		Timestamp:    at.Add(time.Second),
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{
				ID:   "c1",
				Name: "search_photos",
				Response: map[string]any{"result": []any{
					map[string]any{"id": float64(7), "originPath": "/photos/a.jpg", "caption": "海边"},
				}},
			}},
			{FunctionResponse: &genai.FunctionResponse{
				ID:       "c2",
				Name:     "query_people",
				Response: map[string]any{"error": "boom"},
			}},
		}},
	}
	got = FromADKEvent(responseEvent, nil)
	if len(got) != 2 {
		t.Fatalf("期望 2 个 Response 事件，得到 %d", len(got))
	}
	if got[0].Kind != StepResponse || got[0].Key() != "inv-1:c1" {
		t.Fatalf("第一个 Response 事件不正确：%+v", got[0])
	}
	if len(got[0].Evidence) != 1 || got[0].Evidence[0].ID != 7 || got[0].Evidence[0].Path != "/photos/a.jpg" {
		t.Fatalf("证据提取不正确：%+v", got[0].Evidence)
	}
	if got[0].Err != "" {
		t.Fatalf("成功响应不应有错误：%q", got[0].Err)
	}
	if got[0].ResultText != "返回 1 张照片" {
		t.Fatalf("检索结果摘要不正确：%q", got[0].ResultText)
	}
	if got[1].Err != "boom" {
		t.Fatalf("工具错误应来自 FunctionResponse[\"error\"]：%q", got[1].Err)
	}
}

func TestFromADKEventIgnoresPartialAndUsesLookup(t *testing.T) {
	partial := &session.Event{
		ID:           "partial",
		InvocationID: "inv-1",
		Partial:      true,
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "search_photos"}},
		}},
	}
	if got := FromADKEvent(partial, nil); len(got) != 0 {
		t.Fatalf("Partial 事件应被忽略，得到 %+v", got)
	}

	ev := &session.Event{
		ID:           "e-artifact",
		InvocationID: "inv-1",
		Timestamp:    time.Unix(2_000, 0),
	}
	ev.Actions.ArtifactDelta = map[string]int64{"report.md": 3}
	lookup := func(name string, version int64) (AgentArtifact, error) {
		if name != "report.md" || version != 3 {
			t.Fatalf("lookup 参数不正确：%s/%d", name, version)
		}
		return AgentArtifact{FileName: name, Version: version, MimeType: "text/markdown", Size: 12}, nil
	}
	got := FromADKEvent(ev, lookup)
	if len(got) != 1 || got[0].Kind != StepArtifact || got[0].Artifact == nil {
		t.Fatalf("ArtifactDelta 归一化不正确：%+v", got)
	}
	if got[0].Artifact.Missing || got[0].Artifact.MimeType != "text/markdown" {
		t.Fatalf("生成物元数据不正确：%+v", got[0].Artifact)
	}

	got = FromADKEvent(ev, func(string, int64) (AgentArtifact, error) {
		return AgentArtifact{}, errors.New("missing")
	})
	if len(got) != 1 || !got[0].Artifact.Missing || got[0].Artifact.FileName != "report.md" {
		t.Fatalf("lookup 失败应降级为缺失生成物：%+v", got)
	}
}

func TestApplyBranches(t *testing.T) {
	base := time.Unix(3_000, 0)
	running := AgentStep{ID: "inv-1:c1", Name: "search_photos", Title: "照片检索", Status: "running", StartedAt: base}

	tests := []struct {
		name  string
		steps []AgentStep
		event StepEvent
		check func(t *testing.T, res ApplyResult)
	}{
		{
			name:  "call creates running step",
			event: StepEvent{Kind: StepCall, InvocationID: "inv-1", CallID: "c1", Name: "search_photos", Title: "照片检索", ArgsText: "query=北京", At: base},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || res.Steps[0].Status != "running" || res.Steps[0].ID != "inv-1:c1" {
					t.Fatalf("Call 建行不正确：%+v", res.Steps)
				}
			},
		},
		{
			name:  "response updates same row",
			steps: []AgentStep{running},
			event: StepEvent{Kind: StepResponse, InvocationID: "inv-1", CallID: "c1", Name: "search_photos", ResultText: "找到 1 张照片", Evidence: []AgentEvidence{{ID: 7}}, At: base.Add(2 * time.Second)},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || res.Steps[0].Status != "ok" || res.Steps[0].Duration != 2*time.Second {
					t.Fatalf("Response 回填不正确：%+v", res.Steps)
				}
				if len(res.Evidence) != 1 || res.Evidence[0].ID != 7 {
					t.Fatalf("证据输出不正确：%+v", res.Evidence)
				}
			},
		},
		{
			name:  "response error marks row",
			steps: []AgentStep{running},
			event: StepEvent{Kind: StepResponse, InvocationID: "inv-1", CallID: "c1", Err: "工具失败", At: base.Add(time.Second)},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || res.Steps[0].Status != "error" || !strings.Contains(res.Steps[0].ResultText, "工具失败") {
					t.Fatalf("工具错误行不正确：%+v", res.Steps)
				}
			},
		},
		{
			name:  "framework error marks all running",
			steps: []AgentStep{running, {ID: "inv-1:c2", Status: "running", StartedAt: base}},
			event: StepEvent{Kind: StepError, InvocationID: "inv-1", Err: "模型错误", At: base},
			check: func(t *testing.T, res ApplyResult) {
				for _, step := range res.Steps {
					if step.Status != "error" || step.ResultText != "模型错误" {
						t.Fatalf("框架错误未标记全部 running：%+v", res.Steps)
					}
				}
			},
		},
		{
			name:  "finish interrupts running",
			steps: []AgentStep{running},
			event: StepEvent{Kind: StepFinish, InvocationID: "inv-1", FinishReason: "interrupted", At: base},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || res.Steps[0].Status != "interrupted" || res.Steps[0].Duration != 0 {
					t.Fatalf("中断收口不正确：%+v", res.Steps)
				}
			},
		},
		{
			name:  "orphan response creates degraded row",
			event: StepEvent{Kind: StepResponse, InvocationID: "inv-1", CallID: "c9", Name: "unknown", ResultText: "孤立结果", Evidence: []AgentEvidence{{ID: 9}}, At: base},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || res.Steps[0].Status != "ok" || res.Steps[0].Duration != 0 {
					t.Fatalf("孤立响应降级不正确：%+v", res.Steps)
				}
				if len(res.Evidence) != 1 || res.Evidence[0].ID != 9 {
					t.Fatalf("孤立响应也应输出证据：%+v", res.Evidence)
				}
			},
		},
		{
			name:  "artifact does not create step",
			steps: []AgentStep{running},
			event: StepEvent{Kind: StepArtifact, Artifact: &AgentArtifact{FileName: "a.png", Version: 1}, At: base},
			check: func(t *testing.T, res ApplyResult) {
				if len(res.Steps) != 1 || len(res.Artifacts) != 1 || res.Artifacts[0].FileName != "a.png" {
					t.Fatalf("生成物增量不正确：%+v", res)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, Apply(tt.steps, tt.event))
		})
	}
}

func TestStepsGroupsByInvocationAndClosesRunning(t *testing.T) {
	base := time.Unix(4_000, 0)
	call1 := &session.Event{
		ID:           "e1",
		InvocationID: "inv-1",
		Timestamp:    base,
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "search_photos"}},
		}},
	}
	call2 := &session.Event{
		ID:           "e2",
		InvocationID: "inv-2",
		Timestamp:    base.Add(time.Second),
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionCall: &genai.FunctionCall{ID: "c2", Name: "query_people"}},
		}},
	}
	response1 := &session.Event{
		ID:           "e3",
		InvocationID: "inv-1",
		Timestamp:    base.Add(2 * time.Second),
		Content: &genai.Content{Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{ID: "c1", Name: "search_photos", Response: map[string]any{"result": []any{
				map[string]any{"id": float64(7), "originPath": "/photos/a.jpg", "caption": "海边"},
			}}}},
		}},
	}

	turns := Steps([]*session.Event{call1, call2, response1}, nil)
	if len(turns) != 2 {
		t.Fatalf("期望 2 轮，得到 %d", len(turns))
	}
	if turns[0].InvocationID != "inv-1" || turns[1].InvocationID != "inv-2" {
		t.Fatalf("分组不正确：%+v / %+v", turns[0].InvocationID, turns[1].InvocationID)
	}
	if len(turns[0].Steps) != 1 || turns[0].Steps[0].Status != "ok" {
		t.Fatalf("inv-1 应完成：%+v", turns[0].Steps)
	}
	if !reflect.DeepEqual(turns[0].AnchorEventIDs, []string{"e1", "e3"}) {
		t.Fatalf("AnchorEventIDs 不正确：%v", turns[0].AnchorEventIDs)
	}
	if got := turns[0].EvidenceByStep["inv-1:c1"]; len(got) != 1 || got[0].ID != 7 || got[0].Path != "/photos/a.jpg" {
		t.Fatalf("历史证据应归属到对应步骤：%+v", got)
	}
	if len(turns[1].Steps) != 1 || turns[1].Steps[0].Status != "interrupted" || turns[1].Steps[0].Duration != 0 {
		t.Fatalf("未响应的历史调用应中断：%+v", turns[1].Steps)
	}
}

func TestEvidenceSetDedupe(t *testing.T) {
	var set EvidenceSet
	got := set.Append([]AgentEvidence{
		{ID: 1, Path: "/a.jpg"},
		{ID: 1, Path: "/a.jpg"},
		{ID: 0, Path: "/b.jpg"},
		{Caption: "无 ID 无路径"},
	})
	if len(got) != 3 || got[0].ID != 1 || got[1].Path != "/b.jpg" || got[2].Caption != "无 ID 无路径" {
		t.Fatalf("证据去重不正确：%+v", got)
	}
	set.Reset()
	if got := set.Items(); len(got) != 0 {
		t.Fatalf("Reset 后应为空：%+v", got)
	}
}

func TestPresenterFallbackAndSummaries(t *testing.T) {
	p := presenterFor("custom_tool")
	if p.title != "" || presenterTitle(p, "custom_tool") != "custom_tool" {
		t.Fatalf("未知工具应回退显示原始工具名：%+v", p)
	}
	if got := summarizeArgs(map[string]any{"b": 2, "a": 1}); got != "a=1 b=2" {
		t.Fatalf("参数摘要顺序不正确：%q", got)
	}
	if got := summarizeResult(map[string]any{"error": "失败"}); got != "错误：失败" {
		t.Fatalf("错误结果摘要不正确：%q", got)
	}
}

func TestImportTaskPresenterUsesShortSummaries(t *testing.T) {
	p := presenterFor("create_import_task")
	args := p.args(map[string]any{
		"paths": []any{"/Users/flyme/Downloads/photos/IMG_20230311_111410.jpg"},
		"title": "导入 IMG_20230311_111410.jpg",
	})
	if args != "1 个文件：IMG_20230311_111410.jpg" {
		t.Fatalf("导入参数不应显示完整路径：%q", args)
	}
	result := p.result(map[string]any{
		"taskId":  "t_dnhzzplgsux4_ec91566035f418c9",
		"title":   "导入 IMG_20230311_111410.jpg",
		"status":  "queued",
		"total":   float64(1),
		"message": "任务已创建，可在导入页查看进度和失败项。",
	})
	if !strings.Contains(result, "任务 t_dnhzzplgsux4_ec91") ||
		!strings.Contains(result, "1 个文件") || !strings.Contains(result, "已排队") {
		t.Fatalf("导入结果摘要不正确：%q", result)
	}
	if strings.Contains(result, "message=") || strings.Contains(result, "status=") {
		t.Fatalf("导入结果不应暴露原始字段：%q", result)
	}
}

func TestWriteFilePresenter(t *testing.T) {
	p := presenterFor("write_file")
	if got := presenterTitle(p, "write_file"); got != "写文件" {
		t.Fatalf("写文件步骤标题不正确：%q", got)
	}
	if got := p.args(map[string]any{"path": "结婚照总结.md", "content": "正文"}); got != "“结婚照总结.md”" {
		t.Fatalf("写文件参数摘要不正确：%q", got)
	}
	if got := p.result(map[string]any{"path": "结婚照总结.md", "version": float64(2), "size": float64(12)}); got != "已保存 结婚照总结.md（v2）" {
		t.Fatalf("写文件结果摘要不正确：%q", got)
	}
}

func TestReadFilePresenter(t *testing.T) {
	p := presenterFor("read_file")
	if got := presenterTitle(p, "read_file"); got != "读文件" {
		t.Fatalf("读文件步骤标题不正确：%q", got)
	}
	if got := p.args(map[string]any{"path": "MEMORY.md"}); got != "“MEMORY.md”" {
		t.Fatalf("读文件参数摘要不正确：%q", got)
	}
	if got := p.result(map[string]any{"path": "MEMORY.md", "content": "abc"}); got != "已读取 MEMORY.md（3 字符）" {
		t.Fatalf("读取结果摘要不正确：%q", got)
	}
	for _, name := range []string{"read_memory", "write_memory"} {
		if _, ok := presenters[name]; ok {
			t.Errorf("%s 不应再有 presenter", name)
		}
	}
}

func TestEditFilePresenter(t *testing.T) {
	p := presenterFor("edit_file")
	if got := presenterTitle(p, "edit_file"); got != "编辑文件" {
		t.Fatalf("编辑文件步骤标题不正确：%q", got)
	}
	if got := p.args(map[string]any{"path": "MEMORY.md"}); got != "“MEMORY.md”" {
		t.Fatalf("编辑文件参数摘要不正确：%q", got)
	}
	if got := p.result(map[string]any{"path": "MEMORY.md", "replacements": float64(2)}); got != "已编辑 MEMORY.md（2 处）" {
		t.Fatalf("编辑文件结果摘要不正确：%q", got)
	}
	if got := p.result(map[string]any{"path": "a.md", "replacements": float64(1), "version": float64(3)}); got != "已编辑 a.md（1 处，v3）" {
		t.Fatalf("带生成物的编辑结果摘要不正确：%q", got)
	}
}
