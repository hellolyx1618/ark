package chat

import (
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

func TestToSnapshotCopiesNestedState(t *testing.T) {
	session := NewSession("s1", "原标题")
	turn := NewTurn("t1", "问题")
	step := NewStep("step-1", StepTools, "执行过程")
	act := NewActivity("call-1", "query_photos_by_content")
	act.Name = "照片检索"
	act.Detail.Set("找到 3 张照片")
	act.Photos.Set([]agenttools.PhotoHit{{ID: 7, Caption: "海边日落", People: []string{"人物甲"}}})
	act.FileDiff.Set(&agenttools.FileDiff{
		Path: "/tmp/note.md", Added: 1, Deleted: 1,
		Lines: []agenttools.FileDiffLine{{Op: agenttools.DiffOpAdded, Text: "新内容", NewLine: 1}},
	})
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Final.Set("最终回答")
	turn.Error.Set(TurnError{Message: "出错了", Code: "E1"})
	turn.Status.Set(TurnCompleted)
	turn.Ended = turn.Started.Add(time.Second)
	total := int64(12)
	turn.Usage.Set([]events.TokenUsage{{TotalTokens: &total}})

	turn.FileIDs.Set([]string{"file-1"})
	file := NewGeneratedFile("file-1", "/tmp/report.md", "report.md", "text/markdown", 123, false)
	session.Turns.Set([]*Turn{turn})
	session.Files.Set([]*GeneratedFile{file})
	session.Running.Set(true)

	snap := turn.ToSnapshot()
	if snap.ID != "t1" || snap.Prompt != "问题" || snap.Final != "最终回答" ||
		!snap.Ended.Equal(turn.Ended) ||
		snap.Status != "completed" || snap.Error.Message != "出错了" || snap.Error.Code != "E1" {
		t.Fatalf("轮次快照不正确：%+v", snap)
	}
	if len(snap.Steps) != 1 || snap.Steps[0].Kind != "tools" ||
		len(snap.Steps[0].Activities) != 1 {
		t.Fatalf("步骤/活动快照不正确：%+v", snap.Steps)
	}
	got := snap.Steps[0].Activities[0]
	if got.ID != "call-1" || got.Action != "query_photos_by_content" || got.Name != "照片检索" ||
		got.Detail != "找到 3 张照片" || got.Status != "completed" {
		t.Fatalf("活动快照不正确：%+v", got)
	}
	if len(got.Photos) != 1 || got.Photos[0].ID != 7 || got.Photos[0].Caption != "海边日落" ||
		len(got.Photos[0].People) != 1 || got.Photos[0].People[0] != "人物甲" {
		t.Fatalf("活动照片快照不正确：%+v", got.Photos)
	}
	if got.FileDiff == nil || got.FileDiff.Path != "/tmp/note.md" || len(got.FileDiff.Lines) != 1 ||
		got.FileDiff.Lines[0].Text != "新内容" {
		t.Fatalf("活动文件 diff 快照不正确：%+v", got.FileDiff)
	}
	if len(snap.Usage) != 1 || snap.Usage[0].TotalTokens == nil || *snap.Usage[0].TotalTokens != 12 {
		t.Fatalf("用量快照不正确：%+v", snap.Usage)
	}

	// 快照应是值拷贝，后续模型变化不影响它。
	act.Detail.Set("变了")
	act.Photos.Peek()[0].People[0] = "变的人"
	act.FileDiff.Peek().Lines[0].Text = "变了"
	turn.Status.Set(TurnFailed)
	if snap.Steps[0].Activities[0].Detail != "找到 3 张照片" ||
		snap.Steps[0].Activities[0].Photos[0].People[0] != "人物甲" ||
		snap.Steps[0].Activities[0].FileDiff.Lines[0].Text != "新内容" || snap.Status != "completed" {
		t.Fatal("快照不应引用模型的后续变化")
	}

	sessionSnap := session.ToSnapshot()
	if sessionSnap.Title != "原标题" || !sessionSnap.Running || len(sessionSnap.Turns) != 1 ||
		len(sessionSnap.Files) != 1 || sessionSnap.Files[0].ID != "file-1" ||
		sessionSnap.Files[0].Path != "/tmp/report.md" ||
		sessionSnap.Files[0].Status != "complete" {
		t.Fatalf("会话快照不正确：%+v", sessionSnap)
	}
	if len(snap.FileIDs) != 1 || snap.FileIDs[0] != "file-1" {
		t.Fatalf("轮次文件引用快照不正确：%+v", snap)
	}

	state := NewState()
	state.Sessions.Set([]*Session{session})
	state.ActiveID.Set("s1")
	stateSnap := state.ToSnapshot()
	if stateSnap.ActiveID != "s1" || len(stateSnap.Sessions) != 1 {
		t.Fatalf("状态快照不正确：%+v", stateSnap)
	}
}
