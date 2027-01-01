package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

// 护栏类停止的错误码：这些是单轮预算或循环保护触发的中止，不是系统故障，
// 界面用「本轮已停止」提示卡呈现，不当作红色报错。
const (
	stopCodeModelCallBudget = "model_call_budget"
	stopCodeTokenBudget     = "token_budget"
	stopCodeToolCallBudget  = "tool_call_budget"
	stopCodeToolLoop        = "tool_loop"
	stopCodeToolErrorStreak = "tool_error_streak"
	stopCodeWallClock       = "wall_clock_exceeded"
)

func isBudgetStopCode(code string) bool {
	switch code {
	case stopCodeModelCallBudget, stopCodeTokenBudget, stopCodeToolCallBudget,
		stopCodeToolLoop, stopCodeToolErrorStreak, stopCodeWallClock:
		return true
	default:
		return false
	}
}

// stoppedTurnCard 是护栏类停止的提示卡：说明原因与已保留内容，提供「继续本轮」。
func stoppedTurnCard(m *Model, sess *Session, turn *Turn) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(s.Pad(12, 14)), s.Radius(10),
		s.Background(uikit.SoftBg), s.BorderWidth(1), s.BorderColor(uikit.WarnBorder)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.AlertTriangle()).Label("停止图标").
				Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(uikit.WarnFg))
			ui.Text("本轮已停止").Style(s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)).Label("停止标题")
		})
		ui.Show(func() bool { return strings.TrimSpace(turn.Error.Get().Message) != "" }, func() {
			ui.Text(func() string { return turn.Error.Get().Message }).
				Style(s.FontSize(14), s.LineHeight(1.5), s.TextColor(s.Palette.Text)).Label("停止说明").Selectable()
		})
		ui.Text(func() string { return stopHint(turn.Error.Get().Code) }).
			Style(s.FontSize(13), s.LineHeight(1.45), s.TextColor(s.Palette.TextMuted)).Label("停止提示")

		ui.Show(func() bool { return canContinueTurn(sess, turn) }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.PrimaryButton("继续本轮").Key("continue-turn-"+turn.ID).Label("继续本轮").
					Style(uikit.PrimaryButton, s.Height(30), s.Padding(s.Pad(0, 12))).
					OnClick(func() { m.continueTurn(sess, turn) })
			})
		})
	})
}

func stopHint(code string) string {
	switch code {
	case stopCodeToolLoop, stopCodeToolErrorStreak:
		return "已完成的步骤和生成的文件都已保留，可以补充任务说明或调整后再试。"
	default:
		return "已完成的步骤和生成的文件都已保留，可以继续接着做。"
	}
}
