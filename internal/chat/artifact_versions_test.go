package chat

import (
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

func TestSessionKeepsAllVersionsTurnKeepsItsOwnVersion(t *testing.T) {
	s := NewSession("s1", "会话")

	turn1 := NewTurn("turn-1", "写笔记")
	rt1 := newTurnRuntime(turn1)
	applyTurnEvent(s, turn1, rt1, events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"artifactName": "笔记.md", "artifactVersion": 1},
	})))

	turn2 := NewTurn("turn-2", "修改笔记")
	rt2 := newTurnRuntime(turn2)
	applyTurnEvent(s, turn2, rt2, events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"artifactName": "笔记.md", "artifactVersion": 2},
	})))

	if got := turn1.ArtifactIDs; len(got) != 1 || got[0] != "笔记.md@1" {
		t.Fatalf("第一轮应保留自己的 v1：%v", got)
	}
	if got := turn2.ArtifactIDs; len(got) != 1 || got[0] != "笔记.md@2" {
		t.Fatalf("第二轮应保留自己的 v2：%v", got)
	}
	if got := len(s.Artifacts.Peek()); got != 2 {
		t.Fatalf("会话应保留全部版本：%d", got)
	}

	state := NewState()
	state.sessionsByID[s.ID] = s
	state.ActiveID.Set(s.ID)
	latest := state.activeArtifacts.Get()
	if len(latest) != 1 || latest[0].Name != "笔记.md" || latest[0].Version != 2 {
		t.Fatalf("会话侧栏数据应只取最新版本：%+v", latest)
	}
}

func TestArtifactKindZeroIsUnknown(t *testing.T) {
	var kind ArtifactKind
	if kind != ArtifactUnknown {
		t.Fatalf("ArtifactKind 零值应为 ArtifactUnknown，实际为 %v", kind)
	}
}

func TestLatestArtifactsGroupsByName(t *testing.T) {
	artifacts := []*Artifact{
		{Name: "a.txt", Version: 1},
		{Name: "b.txt", Version: 3},
		{Name: "a.txt", Version: 2},
		{Name: "b.txt", Version: 1},
	}
	got := latestArtifacts(artifacts)
	if len(got) != 2 || got[0].Name != "a.txt" || got[0].Version != 2 ||
		got[1].Name != "b.txt" || got[1].Version != 3 {
		t.Fatalf("最新版本归并结果不正确：%+v", got)
	}
}
