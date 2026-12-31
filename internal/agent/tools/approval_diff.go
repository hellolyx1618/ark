package tools

import (
	"strconv"
	"strings"

	"github.com/hellolyx1618/ark/internal/utils"

	"github.com/hellolyx1618/ark/internal/domain"
)

// approvalDiffLine 是审批 diff 里的一行：op 为 ' '（未变）、'-'（删除）、'+'（新增）。
type approvalDiffLine struct {
	op   byte
	text string
}

// buildFileDiff 把 before/after 的逐行差异整理成界面用的 FileDiff。
// 只有内容不同才返回非 nil；Added/Deleted 是全文的增减行数，不受上下文裁剪影响。
func buildFileDiff(path, before, after string) *domain.FileDiff {
	if before == after {
		return nil
	}
	ops := lineDiff(approvalSplitLines(before), approvalSplitLines(after))
	diff := &domain.FileDiff{Path: path}

	const contextLines = 2
	include := make([]bool, len(ops))
	changed := false
	for i, op := range ops {
		switch op.op {
		case '+':
			diff.Added++
		case '-':
			diff.Deleted++
		}
		if op.op == ' ' {
			continue
		}
		changed = true
		start := i - contextLines
		if start < 0 {
			start = 0
		}
		end := i + contextLines
		if end >= len(ops) {
			end = len(ops) - 1
		}
		for j := start; j <= end; j++ {
			include[j] = true
		}
	}
	if !changed {
		return nil
	}

	oldNo, newNo := 0, 0
	lastIncluded := -1
	for i, op := range ops {
		var line domain.FileDiffLine
		switch op.op {
		case ' ':
			oldNo++
			newNo++
			line = domain.FileDiffLine{Op: domain.DiffOpContext, Text: utils.CleanInvisibleText(op.text), OldLine: oldNo, NewLine: newNo}
		case '-':
			oldNo++
			line = domain.FileDiffLine{Op: domain.DiffOpDeleted, Text: utils.CleanInvisibleText(op.text), OldLine: oldNo}
		case '+':
			newNo++
			line = domain.FileDiffLine{Op: domain.DiffOpAdded, Text: utils.CleanInvisibleText(op.text), NewLine: newNo}
		}
		if !include[i] {
			continue
		}
		if lastIncluded >= 0 && i > lastIncluded+1 {
			gap := i - lastIncluded - 1
			diff.Lines = append(diff.Lines, domain.FileDiffLine{
				Op:   domain.DiffOpGap,
				Text: "⋯ " + strconv.Itoa(gap) + " 行未修改",
			})
		}
		diff.Lines = append(diff.Lines, line)
		lastIncluded = i
	}
	return diff
}

// approvalDiffText 生成给用户审批时看的纯文本逐行 diff：只展示变化行和前后各两行
// 上下文，不相邻的改动之间用省略号隔开。before 与 after 相同则返回空串。
func approvalDiffText(before, after string) string {
	diff := buildFileDiff("", before, after)
	if diff == nil {
		if before != after {
			return "（内容有细微变化）"
		}
		return ""
	}

	var b strings.Builder
	b.WriteString("--- 修改前\n+++ 修改后\n")
	for _, line := range diff.Lines {
		switch line.Op {
		case domain.DiffOpGap:
			b.WriteString("…\n")
		case domain.DiffOpContext:
			b.WriteString("  " + line.Text + "\n")
		case domain.DiffOpAdded:
			b.WriteString("+ " + line.Text + "\n")
		case domain.DiffOpDeleted:
			b.WriteString("- " + line.Text + "\n")
		}
	}
	return b.String()
}

func approvalSplitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// lineDiff 返回两段文本按行比较的操作序列：相同行保留，删除行标 '-'，新增行标 '+'。
func lineDiff(a, b []string) []approvalDiffLine {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	ops := make([]approvalDiffLine, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		ops = append(ops, approvalDiffLine{' ', line})
	}
	ops = append(ops, lcsLineDiff(a[prefix:len(a)-suffix], b[prefix:len(b)-suffix])...)
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, approvalDiffLine{' ', line})
	}
	return ops
}

// lcsLineDiff 用最长公共子序列求中间段的行 diff；人设文件有字符上限，
// 这里的最坏情况（约千行）仍然很小。
func lcsLineDiff(a, b []string) []approvalDiffLine {
	n, m := len(a), len(b)
	width := m + 1
	dp := make([]int32, (n+1)*width)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			idx := i*width + j
			if a[i] == b[j] {
				dp[idx] = dp[(i+1)*width+j+1] + 1
			} else if dp[(i+1)*width+j] >= dp[i*width+j+1] {
				dp[idx] = dp[(i+1)*width+j]
			} else {
				dp[idx] = dp[i*width+j+1]
			}
		}
	}

	ops := make([]approvalDiffLine, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, approvalDiffLine{' ', a[i]})
			i++
			j++
		case dp[(i+1)*width+j] >= dp[i*width+j+1]:
			ops = append(ops, approvalDiffLine{'-', a[i]})
			i++
		default:
			ops = append(ops, approvalDiffLine{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, approvalDiffLine{'-', a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, approvalDiffLine{'+', b[j]})
	}
	return ops
}
