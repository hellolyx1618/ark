package chat

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"ark/internal/sidecar/sidecartest"
	"ark/internal/uitest"
)

func TestChatSearchesRealPhotos(t *testing.T) {
	m, tt := searchModel(t, &sidecartest.Fake{Caption: "unused"},
		"海边日落，两人并肩坐在礁石上", "深夜在办公室加班改方案")
	tt.Frame()
	reply := ask(t, m, tt, "我拍过的照片")

	if !reply.Real || len(stepEvidenceAll(reply)) != 2 {
		t.Errorf("应显示真实检索的依据，实际 %+v", reply)
	}
	text := messageText(reply)
	for _, want := range []string{
		"我在照片库里找到 2 张相关照片", "海边日落，两人并肩坐在礁石上", "深夜在办公室加班改方案",
		"来源：photoa.jpg", "对话模型还没有接入",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("回复里缺少 %q：\n%s", want, text)
		}
	}
	if !tt.HasText("海边日落，两人并肩坐在礁石上") {
		t.Error("检索到的记忆没有显示到界面上")
	}
	if _, ok := tt.Find("步骤记忆卡片"); ok {
		t.Error("记忆卡片不应显示在正文之后")
	}
	if err := tt.Click("执行过程"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// 证据缩略图在工具卡的展开态里（§7.4）：先点开面板，再点开那一条工具。
	if err := tt.Click("方法名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("步骤记忆卡片"); !ok {
		t.Error("展开检索步骤后没有显示记忆卡片")
	}
	if _, ok := tt.Find("证据缩略图"); !ok {
		t.Error("展开检索步骤后没有显示证据缩略图")
	}
	uitest.CheckClean(t, tt)
}

func TestChatShowsEvidenceThumbnails(t *testing.T) {
	photoPath := uitest.WriteJPEG(t)
	const caption = "一对新人站在中式庭院的石阶上，女子身着红色长裙，红色绸带在风中飘扬，男子站在她身后微笑。背景是传统中式建筑群，有飞檐、石雕和香炉，天空阴沉。这是一张婚纱照。照片记录了这对新人在庭院里的婚纱时刻，周围有石阶、红灯笼和传统建筑，画面温暖而清晰，细节非常丰富。"
	m, tt := searchModelWithPaths(t, &sidecartest.Fake{Caption: "unused"}, []string{photoPath}, caption)
	tt.Frame()
	reply := ask(t, m, tt, "婚礼那天的照片")

	items := stepEvidenceAll(reply)
	if len(items) != 1 || items[0].ID == 0 || items[0].Caption != caption || items[0].OriginPath != photoPath {
		t.Fatalf("检索命中应带出照片描述与路径：%+v", items)
	}
	if !tt.HasText("已完成 ") {
		t.Error("完成状态行没有显示用时")
	}
	avatar, okAvatar := tt.Find("Ark 头像")
	ark, okArk := tt.Find("回复作者 Ark")
	if !okAvatar || !okArk {
		t.Fatalf("头像和 Ark 没有显示：avatar=%v ark=%v", okAvatar, okArk)
	}
	if avatar.X >= ark.X {
		t.Errorf("头像应在 Ark 左侧：avatarX=%.1f arkX=%.1f", avatar.X, ark.X)
	}
	if avatar.W < 24 || avatar.H < 24 {
		t.Errorf("头像尺寸不应小于 24px：W=%.1f H=%.1f", avatar.W, avatar.H)
	}
	trigger, ok := tt.Find("执行过程")
	if !ok {
		t.Fatal("完成状态行没有显示")
	}
	if trigger.Y <= ark.Y || trigger.Y <= avatar.Y {
		t.Errorf("完成状态行应在头像和 Ark 下一行：avatarY=%.1f arkY=%.1f triggerY=%.1f", avatar.Y, ark.Y, trigger.Y)
	}
	if d := trigger.X - avatar.X; d > 1 || d < -1 {
		t.Errorf("完成状态行应与头像左对齐：avatarX=%.1f triggerX=%.1f", avatar.X, trigger.X)
	}
	if _, ok := tt.Find("步骤记忆卡片"); ok {
		t.Error("记忆卡片应默认收在检索步骤内，不显示在正文之后")
	}
	if err := tt.Click("执行过程"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// 证据缩略图在工具卡的展开态里（§7.4）：面板展开后还要点开那一条工具。
	if err := tt.Click("方法名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	uitest.WaitUntil(t, tt, func() bool { return m.thumbs.Has(photoPath) })
	cards, okCards := tt.Find("步骤记忆卡片")
	if !okCards {
		t.Fatal("展开检索步骤后没有显示记忆卡片")
	}
	if cards.Y <= trigger.Y {
		t.Errorf("记忆卡片应在完成状态行下方展开：triggerY=%.1f cardsY=%.1f", trigger.Y, cards.Y)
	}
	if _, ok := tt.Find("证据缩略图"); !ok {
		t.Error("证据卡片没有显示缩略图")
	}
	if !tt.HasText(caption) {
		t.Error("证据卡片没有显示照片文字描述")
	}
	beforeTip := strings.Count(strings.Join(tt.Texts(), "\n"), caption)
	if err := tt.Hover("证据描述"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	if after := strings.Count(strings.Join(tt.Texts(), "\n"), caption); after <= beforeTip {
		t.Errorf("截断的照片描述应在悬浮后显示全文：悬浮前 %d 次，悬浮后 %d 次", beforeTip, after)
	}
	uitest.CheckClean(t, tt)
}

func TestChatSaysWhenSidecarIsDown(t *testing.T) {
	m, tt := searchModel(t, &sidecartest.Fake{HealthStatus: http.StatusServiceUnavailable})
	tt.Frame()
	reply := ask(t, m, tt, "找找照片")
	if len(stepEvidenceAll(reply)) != 0 || !strings.Contains(messageText(reply), "本地模型服务没有运行") {
		t.Errorf("本地服务没运行时应给出明确提示，实际 %q", messageText(reply))
	}
	uitest.CheckClean(t, tt)
}

func TestChatSaysWhenMemoryIsEmpty(t *testing.T) {
	m, tt := searchModel(t, &sidecartest.Fake{Caption: "unused"})
	tt.Frame()
	reply := ask(t, m, tt, "找找照片")
	if !strings.Contains(messageText(reply), "没有找到足够相关的照片") {
		t.Errorf("空库时应提示没有相关内容，实际 %q", messageText(reply))
	}
	uitest.CheckClean(t, tt)
}

func TestChatIgnoresWeakMatches(t *testing.T) {
	m, tt := searchModel(t, &sidecartest.Fake{EmbedVector: sidecartest.Vector(9)},
		"一对男女站在中式宫殿前，这是一张婚纱照")
	tt.Frame()
	reply := ask(t, m, tt, "hi")
	if len(stepEvidenceAll(reply)) != 0 || !strings.Contains(messageText(reply), "没有找到足够相关的照片") {
		t.Errorf("弱相关问句应提示没有足够相关的记忆，实际 %q", messageText(reply))
	}
	if tt.HasText("这是一张婚纱照") {
		t.Error("弱相关问句不应把唯一记忆显示成命中")
	}
	uitest.CheckClean(t, tt)
}
