package memory

import (
	"strconv"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
)

var (
	memoryCardStyle = s.Of(
		s.Padding(20),
		s.Background(s.Palette.Surface),
		s.Radius(12),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	)
	memoryTextAreaStyle = s.Of(
		s.Padding(s.Pad(12, 14)),
		s.Background(s.Palette.Surface),
		s.Radius(10),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.FontSize(14),
		s.LineHeight(1.6),
	)
	memorySaveBtnStyle = s.Of(
		s.Height(34),
		s.MinWidth(76),
		s.Padding(s.Pad(0, 18)),
		s.Radius(8),
		s.FontSize(13),
		s.FontWeight(s.Semibold),
	)
	memoryQuietBtnStyle = s.Of(
		s.Padding(s.Pad(4, 8)),
		s.Radius(7),
		s.Background(s.Transparent),
		s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted),
		s.FontSize(12),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
	)
	memoryDialogStyle = s.Of(
		s.Width(460),
		s.Padding(s.Pad(22)),
		s.Radius(18),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	)
	memoryDangerBtnStyle = s.Of(
		s.Height(32),
		s.Padding(s.Pad(0, 14)),
		s.Radius(8),
		s.Background(s.Palette.Danger),
		s.TextColor(s.Palette.Surface),
		s.FontSize(12),
		s.FontWeight(s.Semibold),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.Danger)),
	)
	memoryCancelBtnStyle = s.Of(
		s.Height(32),
		s.Padding(s.Pad(0, 14)),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface),
		s.TextColor(s.Palette.Text),
		s.FontSize(12),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	memoryMutedText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

// Panel 画设置里的“记忆”分页：长期记忆和用户档案各用一个 Markdown 编辑器。
func Panel(m *Model) {
	if m.store != nil {
		c := ui.Current()
		go m.load(c)
	}
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(900),
			s.Padding(s.Pad(0, 0, 24, 0)), s.Gap(14)).Children(func() {
			ui.Text("长期记忆与用户档案都是本机的 Markdown 文件；修改保存后，新对话开始时生效。").Style(memoryMutedText)
			editorMemory(m)
			editorUser(m)
		})
	})
	clearDialog(m)
}

// editorMemory/editorUser 分开写，避免用标签字符串决定保存哪个信号。
func editorMemory(m *Model) {
	ui.Column().Label("长期记忆").Style(memoryCardStyle, s.Width(s.Fill), s.Gap(16)).Children(func() {
		memoryHeader(m)
		ui.Text("跨会话保留的事实、偏好与结论。整份文件按 Markdown 原文保存，会话开始时进入冻结快照。").Style(memoryMutedText)
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text("每条记忆是一个顶格的 Markdown 列表项（例如 “- ”）；缩进的子项、续行属于上一条，空行不算新条目。").
				Label("长期记忆条目规则").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				return strconv.Itoa(len(contextfiles.MemoryEntries(m.Memory.Get()))) + " 条记忆"
			}).Label("长期记忆条目数").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		})
		ui.TextArea(m.Memory).Key("memory-input").Label("长期记忆 Markdown 输入").
			Placeholder("# 长期记忆\n\n- 用户喜欢周末去爬山\n- 用户不吃香菜").
			Style(memoryTextAreaStyle, s.Height(300))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string { return m.MemoryMsg.Get() }).Label("长期记忆保存状态").
				Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Button("清空长期记忆").Key("memory-clear").Style(memoryQuietBtnStyle).
				OnClick(func() { m.ClearOpen.Set(true) })
		})
	})
}

func editorUser(m *Model) {
	ui.Column().Label("用户档案").Style(memoryCardStyle, s.Width(s.Fill), s.Gap(16)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text("关于你").Style(s.FontSize(15), s.FontWeight(s.Semibold))
			ui.Text("· USER.md").Style(memoryMutedText)
			ui.Spacer().Style(s.Grow(1))
			ui.Text(func() string {
				return strconv.Itoa(utf8.RuneCountInString(m.User.Get())) + " / " + strconv.Itoa(contextfiles.UserLimit)
			}).Label("用户档案字数").Style(s.FontSize(12), s.TextColor(func() s.Color {
				if utf8.RuneCountInString(m.User.Get()) > contextfiles.UserLimit {
					return s.Palette.Danger
				}
				return s.Palette.TextMuted
			}))
			ui.Button("保存").Key("user-save").Label("保存用户档案").
				Style(memorySaveBtnStyle).OnClick(func() { m.saveUser() })
		})
		ui.Text("你的称呼、背景、偏好与习惯。会和长期记忆一起在对话开始时进入快照。").Style(memoryMutedText)
		ui.TextArea(m.User).Key("user-input").Label("用户档案 Markdown 输入").
			Placeholder("# 关于你\n\n- 称呼：老李\n- 常住城市：杭州").
			Style(memoryTextAreaStyle, s.Height(180))
		ui.Text(func() string { return m.UserMsg.Get() }).Label("用户档案保存状态").
			Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}

func memoryHeader(m *Model) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text("长期记忆").Style(s.FontSize(15), s.FontWeight(s.Semibold))
		ui.Text("· MEMORY.md").Style(memoryMutedText)
		ui.Spacer().Style(s.Grow(1))
		ui.Text(func() string {
			return strconv.Itoa(utf8.RuneCountInString(m.Memory.Get())) + " / " + strconv.Itoa(contextfiles.MemoryLimit)
		}).Label("长期记忆字数").Style(s.FontSize(12), s.TextColor(func() s.Color {
			if utf8.RuneCountInString(m.Memory.Get()) > contextfiles.MemoryLimit {
				return s.Palette.Danger
			}
			return s.Palette.TextMuted
		}))
		ui.Button("保存").Key("memory-save").Label("保存长期记忆").
			Style(memorySaveBtnStyle).OnClick(func() { m.saveMemory() })
	})
}

func clearDialog(m *Model) {
	ui.Dialog(m.ClearOpen, func(panel ui.Element) {
		panel.Style(memoryDialogStyle)
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text("清空长期记忆？").Style(s.FontSize(18), s.FontWeight(s.Semibold))
			ui.Text("会删除 MEMORY.md 的全部内容，无法恢复。用户档案和助手人设不受影响。").Style(memoryMutedText)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
				ui.Button("取消").Key("memory-clear-cancel").Style(memoryCancelBtnStyle).
					OnClick(func() { m.ClearOpen.Set(false) })
				ui.Button("确认清空").Key("memory-clear-confirm").Label("确认清空长期记忆").
					Style(memoryDangerBtnStyle).OnClick(func() {
					m.confirmClear(ui.Current())
				})
			})
		})
	})
}
