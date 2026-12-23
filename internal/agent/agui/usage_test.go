package agui

import (
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

func TestMergeUsageSumsGroupsWithoutMutatingDst(t *testing.T) {
	dst := []events.TokenUsage{{
		Provider: "p1", Model: "m1",
		InputTokens: events.TokenCount(10), OutputTokens: events.TokenCount(5), TotalTokens: events.TokenCount(15),
	}}
	src := []events.TokenUsage{
		{
			Provider: "p1", Model: "m1",
			InputTokens: events.TokenCount(20), OutputTokens: events.TokenCount(7), TotalTokens: events.TokenCount(27),
		},
		{
			Provider: "p1", Model: "m2",
			InputTokens: events.TokenCount(1), OutputTokens: events.TokenCount(2), TotalTokens: events.TokenCount(3),
		},
	}
	got := MergeUsage(dst, src)
	if len(got) != 2 {
		t.Fatalf("分组数 = %d，期望 2", len(got))
	}
	if *got[0].InputTokens != 30 || *got[0].OutputTokens != 12 || *got[0].TotalTokens != 42 {
		t.Fatalf("同组用量未累加：%+v", got[0])
	}
	if *got[1].TotalTokens != 3 {
		t.Fatalf("新模型分组 = %+v", got[1])
	}
	if *dst[0].TotalTokens != 15 {
		t.Fatalf("MergeUsage 不应修改 dst：%+v", dst)
	}
}
