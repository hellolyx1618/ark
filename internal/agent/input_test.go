package agent

import (
	"bytes"
	"context"
	"strings"
	"testing"

	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func pngBytes() []byte {
	return []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("a", 32))
}

func TestBuildRunMessageTextAndImage(t *testing.T) {
	data := pngBytes()
	in := RunInput{Parts: []InputPart{
		{Text: "  图里是什么  "},
		{Image: &ImageInput{Data: data, MIMEType: "image/png", Name: "a.png"}},
	}}
	content, err := buildRunMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if content.Role != genai.RoleUser || len(content.Parts) != 2 {
		t.Fatalf("消息结构不正确：%+v", content)
	}
	if content.Parts[0].Text != "图里是什么" {
		t.Fatalf("文本 part = %q", content.Parts[0].Text)
	}
	blob := content.Parts[1].InlineData
	if blob == nil || blob.MIMEType != "image/png" || blob.DisplayName != "a.png" || !bytes.Equal(blob.Data, data) {
		t.Fatalf("图片 part 不正确：%+v", content.Parts[1])
	}
	if in.PromptText() != "  图里是什么  " || !in.HasImages() {
		t.Fatalf("PromptText/HasImages 不正确：%q %v", in.PromptText(), in.HasImages())
	}
}

func TestBuildRunMessageImageOnly(t *testing.T) {
	in := RunInput{Parts: []InputPart{{Image: &ImageInput{Data: pngBytes(), MIMEType: "image/png"}}}}
	content, err := buildRunMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].InlineData == nil {
		t.Fatalf("纯图片轮次应只有一个 InlineData part：%+v", content)
	}
	if in.PromptText() != "" {
		t.Fatalf("纯图片轮次 PromptText 应为空：%q", in.PromptText())
	}
}

func TestBuildRunMessageResumeRejectsParts(t *testing.T) {
	entries := []aguitypes.ResumeEntry{{InterruptID: "i1", Status: aguitypes.ResumeStatusCancelled}}
	cases := []RunInput{
		{Resume: entries, Parts: []InputPart{{Text: "继续"}}},
		{Resume: entries, Parts: []InputPart{{Image: &ImageInput{Data: pngBytes(), MIMEType: "image/png"}}}},
	}
	for _, in := range cases {
		if _, err := buildRunMessage(in); err == nil || !strings.Contains(err.Error(), "恢复审批") {
			t.Fatalf("恢复审批带内容应报错，实际 %v", err)
		}
	}
}

func TestValidateRunInputMultimodal(t *testing.T) {
	r := &Runner{}
	ctx := context.Background()
	img := func() InputPart {
		return InputPart{Image: &ImageInput{Data: pngBytes(), MIMEType: "image/png"}}
	}
	if err := r.validateRunInput(ctx, RunInput{}); err == nil {
		t.Fatal("空输入应报错")
	}
	if err := r.validateRunInput(ctx, RunInput{Parts: []InputPart{img()}}); err != nil {
		t.Fatalf("纯图片输入应通过校验：%v", err)
	}
	tooMany := make([]InputPart, MaxImagesPerTurn+1)
	for i := range tooMany {
		tooMany[i] = img()
	}
	if err := r.validateRunInput(ctx, RunInput{Parts: tooMany}); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatalf("超出张数上限应报错，实际 %v", err)
	}
	big := InputPart{Image: &ImageInput{Data: make([]byte, MaxImageBytes+1), MIMEType: "image/png"}}
	if err := r.validateRunInput(ctx, RunInput{Parts: []InputPart{big}}); err == nil || !strings.Contains(err.Error(), "10 MB") {
		t.Fatalf("超出大小上限应报错，实际 %v", err)
	}
	badMIME := InputPart{Image: &ImageInput{Data: []byte("not an image"), MIMEType: "image/png"}}
	if err := r.validateRunInput(ctx, RunInput{Parts: []InputPart{badMIME}}); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("非法图片格式应报错，实际 %v", err)
	}
	entries := []aguitypes.ResumeEntry{{InterruptID: "i1", Status: aguitypes.ResumeStatusCancelled}}
	if err := r.validateRunInput(ctx, RunInput{SessionID: "s1", Resume: entries, Parts: []InputPart{img()}}); err == nil || !strings.Contains(err.Error(), "恢复审批") {
		t.Fatalf("恢复审批带图片应报错，实际 %v", err)
	}
}

func TestSessionTitleImageOnly(t *testing.T) {
	if got, _ := (&Runner{}).sessionTitleWithUsage(context.Background(), ""); got != "图片提问" {
		t.Fatalf("纯图片标题 = %q", got)
	}
}

func TestEstimateMessagesTokensCapsImageWeight(t *testing.T) {
	image := &genai.Part{InlineData: &genai.Blob{
		MIMEType: "image/png",
		Data:     make([]byte, 1<<20),
	}}
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{{Parts: []*genai.Part{{Text: "你好"}, image}}}}
	w := estimateContextWeights(req)
	if w.messages <= 0 || w.messages > 5000 {
		t.Fatalf("图片权重不应按 base64 字符数放大：%v", w.messages)
	}
}
