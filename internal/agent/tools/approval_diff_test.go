package tools

import (
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/domain"
)

func TestApprovalDiffTextShowsChangeWithContext(t *testing.T) {
	got := approvalDiffText("# 风格\n\n- a\n- b\n- c\n- d\n- e\n", "# 风格\n\n- a\n- b\n- c\n- d\n- X\n")
	for _, want := range []string{"--- 修改前", "+++ 修改后", "  - c", "  - d", "- - e", "+ - X"} {
		if !strings.Contains(got, want) {
			t.Errorf("diff 应包含 %q：%q", want, got)
		}
	}
	if strings.Contains(got, "  - b") {
		t.Errorf("距离改动超过两行的上下文不应出现：%q", got)
	}
}

func TestApprovalDiffTextSeparatesDistantHunks(t *testing.T) {
	before := "0\n1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14\n"
	after := "0\none\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve\n13\n14\n"
	got := approvalDiffText(before, after)
	if strings.Count(got, "…\n") != 1 {
		t.Errorf("两处相距较远的改动之间应有一个省略号：%q", got)
	}
	for _, want := range []string{"- 1\n+ one", "- 12\n+ twelve"} {
		if !strings.Contains(got, want) {
			t.Errorf("diff 应包含 %q：%q", want, got)
		}
	}
}

func TestApprovalDiffTextNoChange(t *testing.T) {
	if got := approvalDiffText("same\n", "same\n"); got != "" {
		t.Errorf("内容相同时应返回空串，实际 %q", got)
	}
	if got := approvalDiffText("same", "same\n"); got == "" {
		t.Error("只有末尾换行不同也应留下提示")
	}
}

func TestBuildFileDiffLinesAndStats(t *testing.T) {
	diff := buildFileDiff("/tmp/note.md", "a\nb\nc\nd\ne\nf\n", "a\nB\nc\nd\ne\nf\n")
	if diff == nil {
		t.Fatal("内容不同应返回 diff")
	}
	if diff.Path != "/tmp/note.md" || diff.Added != 1 || diff.Deleted != 1 {
		t.Fatalf("路径或增删统计不正确：%#v", diff)
	}
	// 变化行 b/B 前后各保留两行上下文。
	wantOps := []string{domain.DiffOpContext, domain.DiffOpDeleted, domain.DiffOpAdded, domain.DiffOpContext, domain.DiffOpContext}
	if len(diff.Lines) != len(wantOps) {
		t.Fatalf("diff 行数 = %d，期望 %d：%#v", len(diff.Lines), len(wantOps), diff.Lines)
	}
	for i, want := range wantOps {
		if diff.Lines[i].Op != want {
			t.Errorf("第 %d 行 op = %q，期望 %q", i, diff.Lines[i].Op, want)
		}
	}
	if diff.Lines[1].Text != "b" || diff.Lines[1].OldLine != 2 || diff.Lines[2].Text != "B" || diff.Lines[2].NewLine != 2 {
		t.Fatalf("删除/新增行内容或行号不正确：%#v", diff.Lines)
	}
}

func TestBuildFileDiffNewFileAndGap(t *testing.T) {
	diff := buildFileDiff("/tmp/new.md", "", "a\n")
	if diff == nil || diff.Added != 1 || diff.Deleted != 0 {
		t.Fatalf("新文件应只有一行新增：%#v", diff)
	}
	if len(diff.Lines) != 1 || diff.Lines[0].Op != domain.DiffOpAdded || diff.Lines[0].NewLine != 1 {
		t.Fatalf("新文件的 diff 行不正确：%#v", diff.Lines)
	}

	before := "first\n" + strings.Repeat("same\n", 20) + "old\n" + strings.Repeat("same\n", 20)
	after := "FIRST\n" + strings.Repeat("same\n", 20) + "new\n" + strings.Repeat("same\n", 20)
	diff = buildFileDiff("/tmp/gap.md", before, after)
	if diff == nil {
		t.Fatal("有变化时应返回 diff")
	}
	foundGap := false
	for _, line := range diff.Lines {
		if line.Op == domain.DiffOpGap {
			foundGap = true
		}
	}
	if !foundGap {
		t.Fatalf("相距很远的改动之间应有 gap 行：%#v", diff.Lines)
	}
}

func TestBuildFileDiffTrailingNewlineOnly(t *testing.T) {
	if diff := buildFileDiff("/tmp/x.md", "same", "same\n"); diff != nil {
		t.Fatalf("只有末尾换行差异时没有行级 diff：%#v", diff)
	}
	if got := approvalDiffText("same", "same\n"); got == "" {
		t.Error("文本审批仍应提示有细微变化")
	}
}

func TestBuildFileDiffCleansInvisibleCharacters(t *testing.T) {
	diff := buildFileDiff("/tmp/note.md", "旧\u200B内容\n", "新\u202E内容\n")
	if diff == nil {
		t.Fatal("应有 diff")
	}
	for _, line := range diff.Lines {
		if strings.ContainsAny(line.Text, "\u200B\u202E") {
			t.Fatalf("diff 行不应包含不可见字符：%q", line.Text)
		}
	}
	if diff.Lines[0].Text != "旧内容" || diff.Lines[1].Text != "新内容" {
		t.Fatalf("应保留普通正文：%#v", diff.Lines)
	}
}
