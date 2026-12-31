package chat

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/hellolyx1618/ark/internal/domain"
)

// fileDiffView 画一份结构化文件 diff：顶部是增删统计，下面是 mygo 的只读
// 差分视图（统一布局、语法高亮、行号，改动词内联高亮）。审批卡片和
// write/edit 的展开详情共用这一份。
func fileDiffView(act *ActivityState, diff *domain.FileDiff) {
	if diff == nil {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fileDiffStatsText(diff)).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("差异统计")
		})
		editor.DiffView(act.fileDiffState(diff)).
			Style(s.Width(s.Fill), s.NoShrink(true)).Label("文件差异")
	})
}

func fileDiffStatsText(diff *domain.FileDiff) string {
	if diff == nil {
		return ""
	}
	return fmt.Sprintf("+%d −%d", diff.Added, diff.Deleted)
}

// fileDiffState 返回活动当前 diff 的只读差分视图状态。差异指针变化时新建
// 状态并重建局部补丁，避免信号更新时重建视图丢失展开状态。
func (a *ActivityState) fileDiffState(diff *domain.FileDiff) *editor.DiffState {
	if a.diffView == nil || a.diffViewShown != diff {
		st := &editor.DiffState{
			Layout:      editor.DiffUnified,
			Wrap:        true,
			FitContent:  true,
			NoCaretFind: true,
		}
		st.SetPatch(fileDiffPatch(diff))
		a.diffView = st
		a.diffViewShown = diff
	}
	return a.diffView
}

// fileDiffPatch 把结构化的逐行差异转成 mygo 的局部补丁：省略行把差异拆成
// 多个 hunk，每行带 +/-/空格前缀，hunk 头带上真实的原文件与新文件行号。
func fileDiffPatch(diff *domain.FileDiff) editor.FilePatch {
	patch := editor.FilePatch{OldName: diff.Path, NewName: diff.Path}
	if diff == nil {
		return patch
	}
	var cur *editor.PatchHunk
	flush := func() {
		if cur == nil || len(cur.Lines) == 0 {
			cur = nil
			return
		}
		hunk := *cur
		if hunk.OldLines == 0 {
			hunk.OldStart = 0
		}
		if hunk.NewLines == 0 {
			hunk.NewStart = 0
		}
		patch.Hunks = append(patch.Hunks, hunk)
		cur = nil
	}
	for _, line := range diff.Lines {
		if line.Op == domain.DiffOpGap {
			flush()
			continue
		}
		var prefix string
		switch line.Op {
		case domain.DiffOpContext:
			prefix = " "
		case domain.DiffOpAdded:
			prefix = "+"
		case domain.DiffOpDeleted:
			prefix = "-"
		default:
			continue
		}
		if cur == nil {
			cur = &editor.PatchHunk{}
		}
		cur.Lines = append(cur.Lines, prefix+line.Text)
		if line.Op != domain.DiffOpAdded {
			cur.OldLines++
			if cur.OldStart == 0 {
				cur.OldStart = line.OldLine
			}
		}
		if line.Op != domain.DiffOpDeleted {
			cur.NewLines++
			if cur.NewStart == 0 {
				cur.NewStart = line.NewLine
			}
		}
	}
	flush()
	return patch
}
