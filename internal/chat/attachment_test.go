package chat

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBuildHistoryTurnRestoresImageAttachment(t *testing.T) {
	data := testPNG(t)
	now := time.Unix(1700000000, 0)
	user := &session.Event{
		ID:           "u1",
		InvocationID: "inv-1",
		Author:       "user",
		Timestamp:    now,
		Content: &genai.Content{
			Role: genai.RoleUser,
			Parts: []*genai.Part{
				{Text: "这张图里是什么"},
				{InlineData: &genai.Blob{MIMEType: "image/png", Data: data, DisplayName: "a.png"}},
			},
		},
	}
	assistant := &session.Event{
		ID:           "a1",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		Timestamp:    now.Add(time.Second),
		Content:      genai.NewContentFromText("一只猫", genai.RoleModel),
	}
	turn := buildHistoryTurn(NewSession("s1", "测试"), invocationGroup{
		InvocationID: "inv-1",
		Events:       []*session.Event{user, assistant},
	})
	if turn == nil || turn.Prompt != "这张图里是什么" || turn.Final.Peek() != "一只猫" {
		t.Fatalf("历史轮次文本不正确：%+v", turn)
	}
	attachments := turn.Attachments.Peek()
	if len(attachments) != 1 || !bytes.Equal(attachments[0].Data, data) || attachments[0].MIMEType != "image/png" {
		t.Fatalf("历史图片附件未还原：%+v", attachments)
	}
}

func TestTurnSnapshotAttachmentRefsOmitBytes(t *testing.T) {
	data := testPNG(t)
	turn := NewTurn("t1", "看看")
	turn.Attachments.Set([]ImageAttachment{{
		ID: "att-1", Name: "a.png", MIMEType: "image/png", Size: int64(len(data)), Data: data,
	}})
	snap := turn.ToSnapshot()
	if len(snap.Attachments) != 1 || snap.Attachments[0].ID != "att-1" || snap.Attachments[0].MIMEType != "image/png" {
		t.Fatalf("快照附件引用不正确：%+v", snap.Attachments)
	}
	if strings.Contains(string(mustJSON(t, snap)), "iVBOR") {
		t.Fatal("快照不应包含图片字节")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNormalizeAttachmentFormatsAndLimits(t *testing.T) {
	data := testPNG(t)
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	att, err := normalizeAttachment(path)
	if err != nil {
		t.Fatal(err)
	}
	if att.Name != "photo.png" || att.MIMEType == "" || len(att.Data) == 0 {
		t.Fatalf("规范化结果不正确：%+v", att)
	}
	if _, err := agent.SupportedImageMIME(att.Data); err != nil {
		t.Fatalf("规范化后的图片应可发送：%v", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.png")
	if err := os.WriteFile(bad, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeAttachment(bad); err == nil {
		t.Fatal("非法图片应报错")
	}

	big := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(big, make([]byte, agent.MaxImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeAttachment(big); err == nil || !strings.Contains(err.Error(), "10 MB") {
		t.Fatalf("超限图片应报错，实际 %v", err)
	}
}

func TestSendMultimodalClearsDraftAttachments(t *testing.T) {
	runner := &fakeChatRunner{events: []aguiev.Event{
		aguiev.NewRunStartedEvent("session-1", "run-1"),
		aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
		aguiev.NewTextMessageContentEvent("msg-1", "看到了"),
		aguiev.NewTextMessageEndEvent("msg-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-1", aguiev.WithSuccessOutcome()),
	}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		View(m)
	}, 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	att := ImageAttachment{ID: "att-1", Name: "a.png", MIMEType: "image/png", Size: 10, Data: testPNG(t)}
	m.Attachments.Set([]ImageAttachment{att})
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("这是什么")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		in, ok := runner.inputAt(0)
		return ok && len(in.Parts) == 2 && in.HasImages()
	})
	in, _ := runner.inputAt(0)
	if in.PromptText() != "这是什么" || in.Parts[1].Image == nil || in.Parts[1].Image.Name != "a.png" {
		t.Fatalf("发送的多模态输入不正确：%+v", in.Parts)
	}
	if len(m.Attachments.Peek()) != 0 || m.Draft.Peek() != "" {
		t.Fatalf("发送后草稿应清空：%q / %+v", m.Draft.Peek(), m.Attachments.Peek())
	}
}

func TestComposerAttachmentChipsAndBubble(t *testing.T) {
	runner := &fakeChatRunner{events: []aguiev.Event{
		aguiev.NewRunStartedEvent("session-1", "run-1"),
		aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
		aguiev.NewTextMessageContentEvent("msg-1", "看到了"),
		aguiev.NewTextMessageEndEvent("msg-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-1", aguiev.WithSuccessOutcome()),
	}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		View(m)
	}, 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	att := ImageAttachment{ID: "att-1", Name: "a.png", MIMEType: "image/png", Size: 10, Data: testPNG(t)}
	m.Attachments.Set([]ImageAttachment{att})
	tt.Frame()
	if _, ok := tt.Find("移除图片 a.png"); !ok {
		t.Fatal("输入框应显示待发送图片 chip")
	}
	if err := tt.Click("移除图片 a.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(m.Attachments.Peek()) != 0 {
		t.Fatalf("点击移除后应清空附件：%+v", m.Attachments.Peek())
	}
	m.Attachments.Set([]ImageAttachment{att})
	tt.Frame()
	// 仅凭图片也应能点击发送按钮，不依赖文字。
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		in, ok := runner.inputAt(0)
		return ok && in.HasImages()
	})
	if _, ok := tt.Find("用户图片 a.png"); !ok {
		t.Fatal("用户气泡应显示已发送图片缩略图")
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("存在一次性信号读取：%v", untracked)
	}
	if static := tt.StaticEffects(); len(static) > 0 {
		t.Fatalf("存在静态副作用：%v", static)
	}
}
