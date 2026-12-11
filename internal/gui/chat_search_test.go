package gui

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

// writeJPEG 生成一张真实照片文件，供缩略图解码测试使用。
func writeJPEG(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "photo.jpg")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 128, A: 255})
		}
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// searchShell 创建接入真实服务层的对话外壳，并往记忆库里放入几条记忆。
func searchShell(t *testing.T, fake *sidecartest.Fake, captions ...string) (*Shell, *ui.Tester) {
	return searchShellWithPaths(t, fake, nil, captions...)
}

// searchShellWithPaths 允许给命中项指定真实照片路径，便于验证缩略图加载。
func searchShellWithPaths(t *testing.T, fake *sidecartest.Fake, paths []string, captions ...string) (*Shell, *ui.Tester) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i, caption := range captions {
		originPath := "/photos/photo" + string(rune('a'+i)) + ".jpg"
		if i < len(paths) && paths[i] != "" {
			originPath = paths[i]
		}
		vector := sidecartest.Vector(3)
		vector[10+i] = 0.1 // 轻微区分，仍在相关性阈值内，避免结果顺序依赖实现细节
		if _, err := st.AddItem(context.Background(), store.Item{
			SourceType: "photo", OriginPath: originPath, Caption: caption,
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

func TestChatShowsEvidenceThumbnails(t *testing.T) {
	photoPath := writeJPEG(t)
	const caption = "婚礼现场，她穿着红色长裙"
	sh, tt := searchShellWithPaths(t, &sidecartest.Fake{Caption: "unused"}, []string{photoPath}, caption)
	tt.Frame()
	reply := ask(t, sh, tt, "婚礼那天的照片")

	items := reply.EvidenceItems.Peek()
	if len(items) != 1 || items[0].ID == 0 || items[0].Caption != caption || items[0].Path != photoPath {
		t.Fatalf("检索命中应带出照片描述与路径：%+v", items)
	}
	if reply.EvidenceSig.Peek() != 1 {
		t.Fatalf("依据条数应为 1，实际 %d", reply.EvidenceSig.Peek())
	}
	waitUntil(t, tt, func() bool { return sh.photoThumbs[photoPath] != nil })
	if _, ok := tt.Find("证据缩略图"); !ok {
		t.Error("证据卡片没有显示缩略图")
	}
	if !tt.HasText(caption) {
		t.Error("证据卡片没有显示照片文字描述")
	}
	if !tt.HasText("已完成 ") {
		t.Error("回复完成后没有显示用时")
	}
	avatar, okAvatar := tt.Find("Ark 头像")
	ark, okArk := tt.Find("回复作者 Ark")
	done, okDone := tt.Find("已完成用时")
	if !okAvatar || !okArk || !okDone {
		t.Fatalf("头像、Ark、已完成没有显示：avatar=%v ark=%v done=%v", okAvatar, okArk, okDone)
	}
	if avatar.X >= ark.X {
		t.Errorf("头像应在 Ark 左侧：avatarX=%.1f arkX=%.1f", avatar.X, ark.X)
	}
	if avatar.W < 24 || avatar.H < 24 {
		t.Errorf("头像尺寸不应小于 24px：W=%.1f H=%.1f", avatar.W, avatar.H)
	}
	if done.Y <= ark.Y || done.Y <= avatar.Y {
		t.Errorf("已完成应在头像和 Ark 下一行：avatarY=%.1f arkY=%.1f doneY=%.1f", avatar.Y, ark.Y, done.Y)
	}
	if d := done.X - ark.X; d > 1 || d < -1 {
		t.Errorf("Ark 与已完成没有左对齐：arkX=%.1f doneX=%.1f", ark.X, done.X)
	}
	textMid := ark.Y + (done.Y+done.H-ark.Y)/2
	if d := avatar.Y + avatar.H/2 - textMid; d > 3 || d < -3 {
		t.Errorf("头像没有与文字块垂直居中：avatarMid=%.1f textMid=%.1f", avatar.Y+avatar.H/2, textMid)
	}
	trigger, ok := tt.Find("查了 1 次：语义检索")
	count, okCount := tt.Find("依据 · 1 条记忆")
	if !ok || !okCount {
		t.Fatalf("检索过程与依据条数没有显示：trigger=%v count=%v", ok, okCount)
	}
	if d := trigger.X - count.X; d > 1 || d < -1 {
		t.Errorf("检索过程标题没有与依据条数左对齐：triggerX=%.1f countX=%.1f", trigger.X, count.X)
	}
	if tt.HasText("按相关度检索记忆，返回 1 条") {
		t.Error("检索详情默认应收起")
	}
	if err := tt.Click("已完成用时"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("按相关度检索记忆，返回 1 条") {
		t.Error("已完成用时不应展开检索详情")
	}
	if err := tt.Click("查了 1 次：语义检索"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("按相关度检索记忆，返回 1 条") {
		t.Error("点击检索过程标题应展开检索详情")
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

func TestMergeEvidenceKeepsUniqueHits(t *testing.T) {
	got := mergeEvidence(
		[]app.AgentEvidence{{ID: 1, Caption: "第一张", Path: "/a.jpg"}},
		[]app.AgentEvidence{{ID: 1, Caption: "第一张", Path: "/a.jpg"}, {ID: 2, Caption: "第二张", Path: "/b.jpg"}, {}},
	)
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 || got[1].Caption != "第二张" {
		t.Fatalf("证据合并应去重并跳过空项：%+v", got)
	}
}
