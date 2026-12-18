package chat

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/uitest"
)

func artifactSidebarTestArtifact(name string, version int64, content string) *Artifact {
	a := NewArtifact(name+"@"+strconv.FormatInt(version, 10), ArtifactFile, name, "text/plain")
	a.Version = version
	a.Size.Set(int64(len([]byte(content))))
	a.Content.Set(content)
	a.Status.Set(ArtifactComplete)
	return a
}

func TestArtifactSidebarShowsLatestAndLoadsContent(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, nil)
	s := NewSession("s1", "测试")
	a1 := artifactSidebarTestArtifact("a.txt", 1, "第一版")
	a2 := artifactSidebarTestArtifact("a.txt", 2, "第二版")
	b := artifactSidebarTestArtifact("b.txt", 1, "b内容")
	s.Artifacts.Set([]*Artifact{a1, a2, b})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("a.txt · v2") || !tt.HasText("第二版") {
		t.Fatal("侧栏应默认展示当前会话里按名称聚合的最新版本")
	}
	if tt.HasText("第一版") {
		t.Fatal("侧栏不应展示被替换的旧版本内容")
	}

	a3 := artifactSidebarTestArtifact("a.txt", 3, "第三版")
	s.Artifacts.Set([]*Artifact{a1, a2, a3, b})
	tt.Frame()
	if !tt.HasText("a.txt · v3") || !tt.HasText("第三版") {
		t.Fatal("新版本到达后，选中的同名文件应自动显示最新版本")
	}

	if err := tt.Click("生成物：b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("b.txt · v1") || !tt.HasText("b内容") {
		t.Fatal("点击侧栏文件应切换到对应文件内容")
	}

	if err := tt.Click("切换生成物侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("b.txt · v1") || tt.HasText("b内容") {
		t.Fatal("收起侧栏后不应继续展示生成物内容")
	}
	uitest.CheckClean(t, tt)
}
