package settings

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/skill"
)

var (
	extGoodFg    = s.LightDark(s.Hex("#166534"), s.Hex("#86efac"))
	extGoodBg    = s.LightDark(s.Hex("#edf9f1"), s.Hex("#173322"))
	extWarnFg    = s.LightDark(s.Hex("#a16207"), s.Hex("#fbbf24"))
	extWarnBg    = s.LightDark(s.Hex("#fff6e6"), s.Hex("#33291d"))
	extWarnLn    = s.LightDark(s.Hex("#f0d8b4"), s.Hex("#5a4a2a"))
	extBadFg     = s.LightDark(s.Hex("#b42318"), s.Hex("#fca5a5"))
	extBadBg     = s.LightDark(s.Hex("#fdeeee"), s.Hex("#331d1d"))
	extBadLn     = s.LightDark(s.Hex("#f4c7c3"), s.Hex("#5a2a2a"))
	extSoftBg    = s.LightDark(s.Hex("#fdf3e3"), s.Hex("#33291d"))
	extOffBg     = s.LightDark(s.Hex("#f3f4f6"), s.Hex("#22262e"))
	extToolsBg   = s.LightDark(s.Hex("#f8f9fb"), s.Hex("#1f232a"))
	extSwitchOff = s.LightDark(s.Hex("#d8dce3"), s.Hex("#3a414c"))
	extWhite     = s.Hex("#ffffff")
)

var (
	extCard = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(12, 16)), s.Radius(12), s.Gap(12),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Align(s.Start),
	)
	extIconBox = s.Of(
		s.Width(36), s.Height(36), s.Radius(10), s.Background(extSoftBg),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	)
	extIcon  = s.Of(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent))
	extTitle = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	extDesc  = s.Of(s.FontSize(13), s.LineHeight(1.45), s.TextColor(s.Palette.TextMuted), s.MaxLines(2))
	extMeta  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	extBody  = s.Of(s.FontSize(12), s.LineHeight(1.5), s.TextColor(s.Palette.TextMuted))
	extCode  = s.Of(
		s.Padding(s.Pad(1, 5)), s.Radius(5), s.Background(s.Palette.SurfaceHover),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12),
		s.TextColor(s.Palette.Text),
	)
	extPage    = s.Of(s.Width(s.Fill), s.Gap(12), s.Padding(s.Pad(14, 0, 0, 0)))
	extToolbar = s.Of(
		s.Width(s.Fill), s.Height(44), s.Align(s.Center), s.Gap(4),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)
	extTab = s.Of(
		s.Height(44), s.Padding(s.Pad(0, 12)), s.Margin(s.Pad(0, 10, 0, 0)), s.Radius(0),
		s.Background(s.Transparent), s.BorderWidth(0, 0, 2, 0), s.FontSize(14),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(s.Transparent), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Transparent)),
	)
	extGhostBtn = s.Of(
		s.Height(30), s.Padding(s.Pad(0, 11)), s.Radius(8), s.Gap(6),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	extPrimaryBtn = s.Of(
		s.Height(30), s.Padding(s.Pad(0, 11)), s.Radius(8), s.Gap(6),
		s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
		s.FontSize(12), s.FontWeight(s.Semibold), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.AccentHover), s.TextColor(s.Palette.AccentText)),
		s.Pressed(s.Background(s.Palette.AccentPressed), s.TextColor(s.Palette.AccentText)),
	)
	extSmallBtn = s.Of(
		s.Height(26), s.Padding(s.Pad(0, 10)), s.Radius(7),
		s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(extBadLn),
		s.TextColor(extBadFg), s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(extBadBg), s.TextColor(extBadFg)),
		s.Pressed(s.Background(extBadBg), s.TextColor(extBadFg)),
	)
	extLink = s.Of(
		s.Height(24), s.Padding(s.Pad(0, 4)), s.Radius(6), s.Background(s.Transparent),
		s.BorderWidth(0), s.TextColor(s.Palette.Accent), s.FontSize(12),
		s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.AccentPressed)),
	)
	extToolRow = s.Of(
		s.Width(s.Fill), s.MinHeight(30), s.Padding(s.Pad(4, 8)), s.Radius(7),
		s.Background(extToolsBg), s.Gap(10), s.Align(s.Center),
	)
	extSummary = s.Of(
		s.Padding(s.Pad(1, 6)), s.Radius(5), s.Background(s.Palette.SurfaceHover),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12),
		s.TextColor(s.Palette.Text),
	)
	extErrorBox = s.Of(
		s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(s.Pad(9, 11)),
		s.Radius(8), s.Background(extBadBg), s.BorderWidth(1), s.BorderColor(extBadLn),
	)
	extSwitchTrack = s.Of(
		s.Width(38), s.Height(22), s.Radius(999), s.Padding(3),
		s.Direction(s.Horizontal), s.Align(s.Center), s.BorderWidth(0),
		s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.45)),
	)
)

func extensionPanel(m *Model) func() {
	return func() {
		m.startExtensionsRefresh()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxWidth(920)).Children(func() {
			extensionToolbar(m)
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.TabPanels(m.ExtTab, extensionSkillsPage(m), extensionMCPPage(m))
			})
		})
		mcpFormDialog(m)
		mcpFileDialog(m)
	}
}

func extensionToolbar(m *Model) {
	ui.Row().Style(extToolbar).Children(func() {
		extensionTabButton(m, "技能", 0, "ext-tab-skills")
		extensionTabButton(m, "MCP 服务", 1, "ext-tab-mcp")
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		ui.Show(func() bool { return m.ExtTab.Get() == 0 }, func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				extensionActionButton("打开技能文件夹", icons.FolderOpen, false, "ext-skills-open", func() { m.OpenSkillsDir() })
				extensionActionButton("重新扫描", icons.RefreshCw, false, "ext-skills-rescan", func() { m.RescanExtensions() })
				extensionActionButton("添加技能", icons.Plus, true, "ext-skills-add", func() { m.AddSkill() })
			})
		})
		ui.Show(func() bool { return m.ExtTab.Get() == 1 }, func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				extensionActionButton("刷新状态", icons.RefreshCw, false, "ext-mcp-rescan", func() { m.RescanExtensions() })
				extensionActionButton("添加 MCP 服务", icons.Plus, true, "ext-mcp-add", func() { m.OpenAddMCPDialog() })
			})
		})
	})
}

func extensionTabButton(m *Model, label string, index int, key string) {
	selected := func() bool { return m.ExtTab.Get() == index }
	ui.Button(label).Key(key).Label(label).Style(extTab, s.Dynamic(func() s.Attr {
		if selected() {
			return s.Of(s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold), s.BorderColor(s.Palette.Accent))
		}
		return s.Of(s.TextColor(s.Palette.TextMuted), s.FontWeight(s.Medium), s.BorderColor(s.Transparent))
	})).OnClick(func() {
		if m.ExtTab.Get() != index {
			m.ExtTab.Set(index)
		}
	})
}

func extensionActionButton(label string, icon func() *ui.SVG, primary bool, key string, onClick func()) {
	var el ui.Element
	if primary {
		el = ui.PrimaryButton("")
	} else {
		el = ui.Button("")
	}
	style := extGhostBtn
	if primary {
		style = extPrimaryBtn
	}
	el.Key(key).Label(label).Style(style).OnClick(onClick).Children(func() {
		ui.Icon(icon()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
		ui.Text(label).Style(s.NoShrink(true))
	})
}

func extensionLinkButton(label, key string, onClick func()) {
	ui.Button(label).Key(key).Label(label).Style(extLink).OnClick(onClick)
}

func extensionBadge(label string, fg, bg s.Color, dot bool) ui.Element {
	return ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Padding(s.Pad(2, 7)), s.Radius(999), s.Background(bg), s.NoShrink(true)).Children(func() {
		if dot {
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(999), s.Background(fg), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}

func extensionSwitch(on *ui.Signal[bool], key, label string, disabled func() bool) ui.Element {
	el := ui.ToggleBase(on).Key(key).Label(label).Style(
		extSwitchTrack,
		s.Justify(func() s.Alignment {
			if on.Get() {
				return s.End
			}
			return s.Start
		}),
		s.Background(func() s.Color {
			if on.Get() {
				return s.Palette.Accent
			}
			return extSwitchOff
		}),
	).Children(func() {
		ui.Box().Style(s.Width(16), s.Height(16), s.Radius(999), s.Background(extWhite), s.NoShrink(true))
	})
	if disabled != nil {
		el = el.Disabled(disabled)
	}
	return el
}

func extensionStat(label string, value func() int) ui.Element {
	return ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
		ui.Text(func() string { return strconv.Itoa(value()) }).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
		ui.Text(label).Style(extMeta)
	})
}

func extensionProblemStat(label string, value func() int, tone func() s.Color) ui.Element {
	return ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
		ui.Text(func() string { return strconv.Itoa(value()) }).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(tone))
		ui.Text(label).Style(s.FontSize(12), s.TextColor(tone))
	})
}

func extensionReadyStat() ui.Element {
	return ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(999), s.Background(extGoodFg), s.NoShrink(true))
		ui.Text("全部就绪").Style(extMeta)
	})
}

func extensionStatsSeparator() ui.Element {
	return ui.Box().Style(s.Width(1), s.Height(11), s.Background(s.Palette.Border), s.NoShrink(true))
}

func extensionHint() ui.Element {
	return ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(icons.Clock()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted))
		ui.Text("修改在下一轮对话生效").Style(extMeta)
	})
}

func extensionFooter(text string) {
	ui.Row().Style(s.Gap(6), s.Align(s.Start), s.Padding(s.Pad(2, 0, 0, 0))).Children(func() {
		ui.Icon(icons.Shield()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(text).Style(extMeta, s.LineHeight(1.5))
	})
}

func extensionStatsRow(left []func(), right func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		for i, part := range left {
			if i > 0 {
				extensionStatsSeparator()
			}
			part()
		}
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		if right != nil {
			right()
		}
	})
}

func extensionSkillsPage(m *Model) func() {
	return func() {
		ui.Column().Style(extPage).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text("技能来自").Style(extBody)
				ui.Text("~/.myark/skills").Style(extCode)
				ui.Text("；启用且依赖满足的技能会在下一轮对话提供给模型。").Style(extBody)
			})
			extensionStatsRow([]func(){
				func() {
					extensionStat("个技能", func() int { total, _, _, _ := skillCounts(m.Skills.Get()); return total })
				},
				func() {
					extensionStat("个已启用", func() int { _, enabled, _, _ := skillCounts(m.Skills.Get()); return enabled })
				},
				func() {
					ui.Show(func() bool { _, _, _, invalid := skillCounts(m.Skills.Get()); return invalid > 0 }, func() {
						extensionProblemStat("个校验失败", func() int { _, _, _, n := skillCounts(m.Skills.Get()); return n }, func() s.Color { return extBadFg })
					})
					ui.Show(func() bool { _, _, unavailable, invalid := skillCounts(m.Skills.Get()); return invalid == 0 && unavailable > 0 }, func() {
						extensionProblemStat("个缺少依赖", func() int { _, _, n, _ := skillCounts(m.Skills.Get()); return n }, func() s.Color { return extWarnFg })
					})
					ui.Show(func() bool { _, _, unavailable, invalid := skillCounts(m.Skills.Get()); return unavailable+invalid == 0 }, func() {
						extensionReadyStat()
					})
				},
			}, nil)
			ui.Show(func() bool { return m.SkillsErr.Get() != "" }, func() {
				ui.Text(m.SkillsErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})
			ui.Show(func() bool { return len(m.Skills.Get()) == 0 }, func() {
				ui.Text("还没有技能。把包含 SKILL.md 的文件夹放进 ~/.myark/skills 后点击“重新扫描”，或点击“添加技能”选择文件夹。").Style(extMeta)
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.For(m.Skills, func(v skill.View) string { return v.Name }, func(v skill.View) {
					extensionSkillCard(m, v)
				})
			})
			extensionFooter("技能和依赖声明都保存在本机。修改会在下一轮对话生效，不会改变正在进行的对话。")
		})
	}
}

func skillCounts(views []skill.View) (total, enabled, unavailable, invalid int) {
	total = len(views)
	for _, v := range views {
		if !v.Valid {
			invalid++
			continue
		}
		if v.Enabled {
			enabled++
			if !v.Available {
				unavailable++
			}
		}
	}
	return total, enabled, unavailable, invalid
}

func extensionSkillCard(m *Model, v skill.View) {
	blocked := v.Valid && v.Enabled && !v.Available
	invalid := !v.Valid
	cardStyle := extCard
	if blocked {
		cardStyle = s.Of(extCard, s.BorderColor(extWarnLn))
	}
	if invalid {
		cardStyle = s.Of(extCard, s.BorderColor(extBadLn))
	}
	dim := s.When(!v.Enabled, s.Opacity(0.58))
	ui.Row().Style(cardStyle).Children(func() {
		ui.Column().Style(extIconBox, dim).Children(func() {
			ui.Icon(extensionSkillIcon(v)).Style(extIcon)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center), s.Wrap(true), dim).Children(func() {
					ui.Text(v.Name).Style(extTitle)
					extensionStatusBadge(v)
				})
				if v.Valid {
					on := ui.NewSignal(v.Enabled)
					extensionSwitch(on, "ext-skill-toggle-"+v.Name, "启用技能 "+v.Name, nil).OnChange(func() {
						if err := m.ToggleSkill(v.Name, on.Get()); err != nil {
							on.Set(v.Enabled)
						}
					})
				}
			})
			if v.Description != "" {
				ui.Text(v.Description).Style(extDesc, dim)
			}
			if invalid {
				if v.Error != "" {
					ui.Text(v.Error).Style(s.FontSize(12), s.TextColor(extBadFg))
				}
			} else {
				extensionSkillDependencies(m, v, dim)
			}
		})
	})
}

func extensionStatusBadge(v skill.View) ui.Element {
	switch {
	case !v.Valid:
		return extensionBadge("校验失败", extBadFg, extBadBg, true)
	case !v.Enabled:
		return extensionBadge("已关闭", s.Palette.TextMuted, extOffBg, true)
	case !v.Available:
		return extensionBadge("缺少依赖", extWarnFg, extWarnBg, true)
	default:
		return extensionBadge("已启用", extGoodFg, extGoodBg, true)
	}
}

func extensionSkillDependencies(m *Model, v skill.View, dim s.Attr) {
	if len(v.Requirements) == 0 {
		ui.Text("无特殊依赖").Style(extMeta, dim)
		return
	}
	missing := 0
	for _, req := range v.Requirements {
		if !req.OK {
			missing++
		}
	}
	if missing == 0 {
		ui.Text(fmt.Sprintf("依赖 %d 项 · 全部可用", len(v.Requirements))).Style(extMeta, dim)
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), dim).Children(func() {
		ui.Text(fmt.Sprintf("依赖 %d 项，缺少：", len(v.Requirements))).Style(extMeta)
		for _, req := range v.Requirements {
			if !req.OK {
				extensionRequirementChip(req)
			}
		}
		if extensionHasMissingMCP(v) {
			extensionLinkButton("查看 MCP 服务 →", "ext-skill-open-mcp-"+v.Name, func() { m.ExtTab.Set(1) })
		}
	})
}

func extensionRequirementChip(req skill.Requirement) ui.Element {
	label := req.Token
	status := "缺失"
	if strings.HasPrefix(req.Token, "mcp:") {
		label = strings.TrimPrefix(req.Token, "mcp:")
		status = "未连接"
	}
	return extensionBadge(label+" · "+status, extWarnFg, extWarnBg, true)
}

func extensionHasMissingMCP(v skill.View) bool {
	for _, req := range v.Requirements {
		if !req.OK && strings.HasPrefix(req.Token, "mcp:") {
			return true
		}
	}
	return false
}

func extensionSkillIcon(v skill.View) *ui.SVG {
	text := strings.ToLower(v.Name + " " + v.Description)
	switch {
	case strings.Contains(text, "旅行"), strings.Contains(text, "行程"), strings.Contains(text, "trip"), strings.Contains(text, "travel"):
		return icons.MapPin()
	case strings.Contains(text, "相册"), strings.Contains(text, "照片"), strings.Contains(text, "photo"), strings.Contains(text, "album"):
		return icons.Image()
	case strings.Contains(text, "周报"), strings.Contains(text, "报告"), strings.Contains(text, "总结"), strings.Contains(text, "weekly"), strings.Contains(text, "report"):
		return icons.BarChart()
	case strings.Contains(text, "晨间"), strings.Contains(text, "早报"), strings.Contains(text, "简报"), strings.Contains(text, "daily"), strings.Contains(text, "morning"):
		return icons.Sun()
	default:
		return icons.Sparkles()
	}
}

func extensionMCPPage(m *Model) func() {
	return func() {
		ui.Column().Style(extPage).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text("MCP 配置来自").Style(extBody)
				ui.Text("~/.myark/mcp.json").Style(extCode)
				ui.Text("。启用的工具直接提供给模型，工具的具体用法由技能正文说明。").Style(extBody)
			})
			extensionStatsRow([]func(){
				func() {
					extensionStat("个服务", func() int { total, _, _ := mcpCounts(m.MCP.Get()); return total })
				},
				func() {
					extensionStat("个已启用", func() int { _, enabled, _ := mcpCounts(m.MCP.Get()); return enabled })
				},
				func() {
					ui.Show(func() bool { _, _, failed := mcpCounts(m.MCP.Get()); return failed > 0 }, func() {
						extensionProblemStat("个连接失败", func() int { _, _, n := mcpCounts(m.MCP.Get()); return n }, func() s.Color { return extBadFg })
					})
					ui.Show(func() bool { _, _, failed := mcpCounts(m.MCP.Get()); return failed == 0 }, func() {
						extensionReadyStat()
					})
				},
			}, func() { extensionHint() })
			ui.Show(func() bool { return m.MCPErr.Get() != "" }, func() {
				ui.Text(m.MCPErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})
			ui.Show(func() bool { return len(m.MCP.Get()) == 0 }, func() {
				ui.Text("还没有 MCP 服务。点击“添加 MCP 服务”编辑 ~/.myark/mcp.json，保存后点击“刷新状态”。").Style(extMeta)
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.For(m.MCP, func(v mcp.ServerView) string { return v.ID }, func(v mcp.ServerView) {
					extensionMCPCard(m, v)
				})
			})
			extensionFooter("MCP 服务以当前用户权限运行，启停和工具暴露策略由你控制；服务端返回的风险标注不会自动获得授权。")
		})
	}
}

func mcpCounts(servers []mcp.ServerView) (total, enabled, failed int) {
	total = len(servers)
	for _, v := range servers {
		if v.Enabled {
			enabled++
			if v.Status == mcp.StatusError {
				failed++
			}
		}
	}
	return total, enabled, failed
}

func extensionMCPCard(m *Model, v mcp.ServerView) {
	errored := v.Enabled && v.Status == mcp.StatusError
	cardStyle := extCard
	if errored {
		cardStyle = s.Of(extCard, s.BorderColor(extBadLn))
	}
	dim := s.When(!v.Enabled, s.Opacity(0.58))
	ui.Row().Style(cardStyle).Children(func() {
		ui.Column().Style(extIconBox, dim).Children(func() {
			ui.Icon(icons.Plug()).Style(extIcon)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), dim).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(v.ID).Style(extTitle)
				if v.Name != "" && v.Name != v.ID {
					ui.Text(v.Name).Style(extMeta)
				}
				extensionBadge(v.Transport, s.Palette.TextMuted, extOffBg, false)
				extensionMCPStatusBadge(v)
			})
			if v.Summary != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
					ui.Text(v.Summary).Style(extSummary, s.SingleLine(true))
				})
			}
			if v.Err != "" && v.Enabled {
				ui.Row().Style(extErrorBox).Children(func() {
					ui.Icon(icons.CircleAlert()).Style(s.Width(15), s.Height(15), s.TextColor(extBadFg), s.NoShrink(true))
					ui.Text("无法连接："+v.Err).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(extBadFg))
					ui.Button("重试").Key("ext-mcp-retry-" + v.ID).Label("重试连接 MCP " + v.ID).Style(extSmallBtn).
						OnClick(func() { _ = m.ReconnectMCPServer(v.ID) })
				})
			}
			extensionMCPDependents(m, v)
			extensionMCPTools(m, v)
		})
		ui.Column().Style(s.NoShrink(true), s.Align(s.End), s.Gap(4)).Children(func() {
			on := ui.NewSignal(v.Enabled)
			extensionSwitch(on, "ext-mcp-toggle-"+v.ID, "启用 MCP 服务 "+v.ID, nil).OnChange(func() {
				if err := m.ToggleMCPServer(v.ID, on.Get()); err != nil {
					on.Set(v.Enabled)
				}
			})
			ui.Button("编辑").Key("ext-mcp-edit-" + v.ID).Label("编辑 MCP 服务 " + v.ID).Style(settingsQuietBtn).
				OnClick(func() { m.OpenEditMCPDialog(v.ID) })
		})
	})
}

func extensionMCPStatusBadge(v mcp.ServerView) ui.Element {
	switch {
	case !v.Enabled:
		return extensionBadge("已停用", s.Palette.TextMuted, extOffBg, true)
	case v.Status == mcp.StatusConnected:
		return extensionBadge("已连接", extGoodFg, extGoodBg, true)
	case v.Status == mcp.StatusConnecting:
		return extensionBadge("连接中", extWarnFg, extWarnBg, true)
	case v.Status == mcp.StatusError:
		return extensionBadge("连接失败", extBadFg, extBadBg, true)
	default:
		return extensionBadge("未连接", s.Palette.TextMuted, extOffBg, true)
	}
}

func extensionMCPDependents(m *Model, v mcp.ServerView) {
	skills := extensionSkillsUsingServer(m.Skills.Peek(), v.ID)
	if len(skills) == 0 {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Text(fmt.Sprintf("被 %d 个技能依赖", len(skills))).Style(extMeta)
		for _, name := range skills {
			ui.Text(name).Style(s.Padding(s.Pad(1, 7)), s.Radius(999), s.Background(extOffBg), s.FontSize(12), s.TextColor(s.Palette.Text))
		}
		extensionLinkButton("查看技能 →", "ext-mcp-open-skills-"+v.ID, func() { m.ExtTab.Set(0) })
	})
}

func extensionSkillsUsingServer(views []skill.View, serverID string) []string {
	token := "mcp:" + serverID
	out := make([]string, 0)
	for _, v := range views {
		if !v.Valid {
			continue
		}
		for _, req := range v.Requirements {
			if req.Token == token {
				out = append(out, v.Name)
				break
			}
		}
	}
	return out
}

func extensionMCPTools(m *Model, v mcp.ServerView) {
	enabled := 0
	for _, t := range v.Tools {
		if t.Enabled {
			enabled++
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.PaddingTop(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("工具").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			ui.Text(fmt.Sprintf("%d 个工具 · %d 个启用", len(v.Tools), enabled)).Style(extMeta)
		})
		if len(v.Tools) == 0 {
			ui.Text("尚未发现工具。连接成功后工具列表会出现在这里。").Style(extMeta)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.For(v.Tools, func(t mcp.ToolView) string { return t.RawName }, func(t mcp.ToolView) {
				extensionMCPToolRow(m, v, t)
			})
		})
	})
}

func extensionMCPToolRow(m *Model, v mcp.ServerView, t mcp.ToolView) {
	ui.Row().Style(extToolRow).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(t.RawName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.SingleLine(true))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MaxLines(2))
			}
			ui.Text("模型工具名："+t.ExposedName).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		on := ui.NewSignal(t.Enabled)
		extensionSwitch(on, "ext-mcp-tool-toggle-"+v.ID+"-"+t.RawName, "启用 MCP 工具 "+t.RawName, func() bool {
			return v.Status != mcp.StatusConnected
		}).OnChange(func() {
			if err := m.ToggleMCPTool(v.ID, t.RawName, on.Get()); err != nil {
				on.Set(t.Enabled)
			}
		})
	})
}
