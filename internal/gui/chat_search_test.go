package gui

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

// searchShell 创建接入真实服务层的对话外壳，并往记忆库里放入几条记忆。
func searchShell(t *testing.T, fake *sidecartest.Fake, captions ...string) (*Shell, *ui.Tester) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i, caption := range captions {
		vector := sidecartest.Vector(3)
		vector[10+i] = 0.1 // 轻微区分，仍在相关性阈值内，避免结果顺序依赖实现细节
		if _, err := st.AddItem(context.Background(), store.Item{
			SourceType: "photo", OriginPath: "/photos/photo" + string(rune('a'+i)) + ".jpg", Caption: caption,
		}, vector); err != nil {
			t.Fatal(err)
		}
	}
	sh := New(app.NewService(st, fake.Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	return sh, tt
}

// ask 在对话框里输入问题并点发送，等这条回复结束。
func ask(t *testing.T, sh *Shell, tt *ui.Tester, question string) Msg {
	t.Helper()
	before := len(current(sh).Msgs.Peek())
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type(question)
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		conv := current(sh)
		return conv != nil && len(conv.Msgs.Peek()) == before+2 && conv.Msgs.Peek()[before+1].Done.Peek()
	})
	tt.Frame()
	return current(sh).Msgs.Peek()[before+1]
}

func TestChatSearchesRealMemories(t *testing.T) {
	sh, tt := searchShell(t, &sidecartest.Fake{Caption: "unused"},
		"海边日落，两人并肩坐在礁石上", "深夜在办公室加班改方案")
	tt.Frame()
	reply := ask(t, sh, tt, "我拍过的照片")

	if !reply.Real || len(reply.Tools) != 1 || reply.Tools[0] != "语义检索" || reply.EvidenceSig.Peek() != 2 {
		t.Errorf("应显示真实检索的过程与依据，实际 %+v", reply)
	}
	text := reply.Text.Peek()
	for _, want := range []string{
		"我在记忆里找到 2 条相关记录", "海边日落，两人并肩坐在礁石上", "深夜在办公室加班改方案",
		"来源：photoa.jpg", "对话模型还没有接入",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("回复里缺少 %q：\n%s", want, text)
		}
	}
	if !tt.HasText("海边日落，两人并肩坐在礁石上") || !tt.HasText("依据 · 2 条记忆") {
		t.Error("检索到的记忆与依据条数没有显示到界面上")
	}
	checkClean(t, tt)
}

func TestChatSaysWhenSidecarIsDown(t *testing.T) {
	sh, tt := searchShell(t, &sidecartest.Fake{HealthStatus: http.StatusServiceUnavailable})
	tt.Frame()
	reply := ask(t, sh, tt, "找找照片")
	if reply.EvidenceSig.Peek() != 0 || !strings.Contains(reply.Text.Peek(), "本地模型服务没有运行") {
		t.Errorf("本地服务没运行时应给出明确提示，实际 %q", reply.Text.Peek())
	}
	checkClean(t, tt)
}

func TestChatSaysWhenMemoryIsEmpty(t *testing.T) {
	sh, tt := searchShell(t, &sidecartest.Fake{Caption: "unused"})
	tt.Frame()
	reply := ask(t, sh, tt, "找找照片")
	if !strings.Contains(reply.Text.Peek(), "没有找到足够相关的记忆") {
		t.Errorf("空库时应提示没有相关内容，实际 %q", reply.Text.Peek())
	}
	checkClean(t, tt)
}

func TestChatIgnoresWeakMatches(t *testing.T) {
	sh, tt := searchShell(t, &sidecartest.Fake{EmbedVector: sidecartest.Vector(9)},
		"一对男女站在中式宫殿前，这是一张婚纱照")
	tt.Frame()
	reply := ask(t, sh, tt, "hi")
	if reply.EvidenceSig.Peek() != 0 || !strings.Contains(reply.Text.Peek(), "没有找到足够相关的记忆") {
		t.Errorf("弱相关问句应提示没有足够相关的记忆，实际 %q", reply.Text.Peek())
	}
	if tt.HasText("这是一张婚纱照") {
		t.Error("弱相关问句不应把唯一记忆显示成命中")
	}
	checkClean(t, tt)
}
