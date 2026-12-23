package eval

import (
	"strings"
	"testing"
)

func TestParseJudgeResult(t *testing.T) {
	got, err := parseJudgeResult("```json\n{\"pass\":true,\"score\":5,\"grounded\":true,\"reason\":\"回答有证据支持\"}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Pass || got.Score != 5 || !got.Grounded || got.Reason == "" {
		t.Fatalf("judge 解析不正确：%+v", got)
	}
}

func TestParseJudgeResultRejectsBadOutput(t *testing.T) {
	for _, raw := range []string{
		"没有 JSON",
		`{"pass":true,"score":9,"reason":"x"}`,
		`{"pass":true,"score":3}`,
	} {
		if _, err := parseJudgeResult(raw); err == nil {
			t.Errorf("应拒绝非法 judge 输出：%q", raw)
		}
	}
}

func TestJudgePromptContainsRubric(t *testing.T) {
	prompt := judgePrompt(JudgeInput{Question: "q", Evidence: "e", FinalAnswer: "a", GroundTruth: []string{"事实"}, Grounded: true, Abstain: true})
	for _, want := range []string{"最终回答", "工具证据", "应覆盖的事实", "找不到/不知道", "grounded", "只输出一个 JSON"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("judge prompt 缺少 %q", want)
		}
	}
}
