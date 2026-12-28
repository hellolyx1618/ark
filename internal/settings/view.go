package settings

import (
	"context"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/imagegen"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/memory"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/uikit"
)

const (
	settingsNavWidth        float32 = 168
	localPanelSplitMinWidth float32 = 640
)

var settingsSections = [...]struct {
	Label   string
	Icon    func() *ui.SVG
	Enabled bool
}{
	{"对话模型", icons.MessageSquare, true},
	{"本地模型", icons.Cpu, true},
	{"助手人设", icons.Sparkles, true},
	{"记忆", icons.Brain, true},
	{"扩展", icons.Blocks, true},
	{"图像生成", icons.Image, imagegen.Enabled},
}

var (
	localCard = s.Of(
		s.Padding(16),
		s.Background(s.Palette.Surface),
		s.Radius(12),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	)
	localStatusPill = s.Of(
		s.Gap(6),
		s.Align(s.Center),
		s.Padding(s.Pad(4, 9)),
		s.Radius(999),
		s.Background(s.Palette.SurfaceHover),
	)
	settingsInput = s.Of(
		s.Height(40),
		s.Padding(s.Pad(9, 12)),
		s.Background(s.Palette.Surface),
		s.Radius(10),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.FontSize(14),
	)
	settingsSecretWrap = s.Of(settingsInput, s.Padding(0), s.Align(s.Center))
	personalTextArea   = s.Of(settingsInput, s.Padding(s.Pad(12, 14)), s.LineHeight(1.6))
	settingsSecretText = s.Of(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Padding(s.Pad(9, 12)), s.Background(s.Transparent), s.BorderWidth(0),
		s.FontSize(14),
	)
	settingsRevealBtn = s.Of(
		s.Width(36), s.Height(36), s.NoShrink(true), s.Padding(0), s.Radius(8),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	settingsSaveBtn = s.Of(
		s.Height(34),
		s.MinWidth(76),
		s.Padding(s.Pad(0, 18)),
		s.Radius(8),
		s.FontSize(13),
		s.FontWeight(s.Semibold),
	)
	settingsTestBtn = s.Of(
		settingsSaveBtn,
		s.Background(s.Palette.Surface),
		s.TextColor(s.Palette.Text),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted)),
	)
	settingsQuietBtn = s.Of(
		s.Padding(s.Pad(2, 4)),
		s.Radius(6),
		s.Background(s.Transparent),
		s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted),
		s.FontSize(12),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	settingsAdvancedBtn  = s.Of(settingsQuietBtn, s.Padding(s.Pad(4, 0)))
	settingsRowActionBtn = s.Of(
		s.Height(30), s.Padding(s.Pad(0, 12)), s.Radius(8),
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted)),
	)
	settingsRowActivateBtn = s.Of(
		s.Height(30), s.Padding(s.Pad(0, 8)), s.Radius(8),
		s.Background(s.Transparent), s.TextColor(s.Palette.Accent),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Accent)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	settingsRowDeleteBtn = s.Of(
		s.Height(30), s.Padding(s.Pad(0, 10)), s.Radius(8),
		s.Background(s.Transparent), s.TextColor(s.Palette.Danger),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Danger)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	settingsAddProviderBtn = s.Of(
		s.Width(s.Fill), s.Height(46), s.Radius(12),
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.BorderStyle(s.Dashed),
		s.FontSize(14), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	personalSaveBtn = s.Of(
		s.Height(30),
		s.Padding(s.Pad(3, 12)),
		s.Radius(7),
		s.FontSize(12),
		s.FontWeight(s.Medium),
	)
	localSecondaryBtn = s.Of(
		s.Padding(s.Pad(5, 11)),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.Text),
		s.FontSize(12),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted)),
	)
	localPrimaryBtn = s.Of(
		s.Padding(s.Pad(5, 11)),
		s.Radius(8),
		s.Background(s.Palette.Accent),
		s.TextColor(s.Palette.AccentText),
		s.FontSize(12),
		s.FontWeight(s.Semibold),
		s.Hover(s.Background(s.Palette.AccentHover), s.TextColor(s.Palette.AccentText)),
		s.Pressed(s.Background(s.Palette.AccentPressed), s.TextColor(s.Palette.AccentText)),
		s.Disabled(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted)),
	)
	localModelPrimaryBtn = s.Of(
		localPrimaryBtn,
		s.Height(32),
		s.MinWidth(68),
		s.Padding(s.Pad(0, 16)),
		s.FontSize(13),
	)
	localMutedText    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	localDetailPrefix = s.Of(localMutedText, s.NoShrink(true), s.SingleLine(true))
	localDetailLink   = s.Of(s.FontSize(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
	settingsNavList   = s.Of(
		s.Direction(s.Vertical), s.Align(s.Stretch), s.Width(settingsNavWidth),
		s.AlignSelf(s.Start), s.NoShrink(true), s.Gap(2),
	)
	settingsNavItem = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Height(38), s.Justify(s.Start), s.Gap(10),
		s.Padding(s.Pad(0, 10)), s.Radius(9), s.BorderWidth(0),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
		s.FontSize(14), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(uikit.NavHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Checked(s.Background(uikit.NavOn), s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold)),
		s.Focused(s.TextColor(s.Palette.Text)),
	)
)

// View 画设置页：左侧竖向导航切换对话模型、本地模型、助手人设与记忆；
// 图像生成入口由 imagegen.Enabled 控制，入口隐藏时面板代码仍保留。
func View(m *Model) {
	field := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.TextInput(value).Placeholder(placeholder).Key("settings-"+label).Style(settingsInput, s.Width(s.Fill))
		})
	}
	secretField := func(label string, value *ui.Signal[string], placeholder string) {
		show := ui.NewSignal(false)
		var input *ui.TextInputElement
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Row().Style(settingsSecretWrap).Children(func() {
				input = ui.TextInput(value).Placeholder(placeholder).Password(func() bool { return !show.Get() })
				input.Key("settings-" + label).Style(settingsSecretText)
				ui.ToggleBase(show).Key("settings-" + label + "-visible").Label("显示 " + label).
					Style(settingsRevealBtn).Children(func() {
					ui.Icon(func() *ui.SVG {
						if show.Get() {
							return icons.EyeOff()
						}
						return icons.Eye()
					}).Style(s.Width(16), s.Height(16))
				})
			})
			ui.Show(func() bool { return strings.TrimSpace(value.Get()) != "" }, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(2), s.Align(s.Center)).Children(func() {
					ui.Text(func() string { return "已填写 " + maskSecret(value.Get()) }).
						Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Button("替换").Key("settings-" + label + "-replace").Label("替换 " + label).
						Style(settingsQuietBtn).OnClick(func() {
						if input == nil {
							return
						}
						input.Focus()
						input.SetTextSelection(0, utf8.RuneCountInString(value.Peek()))
					})
					ui.Button("清除").Key("settings-" + label + "-clear").Label("清除 " + label).
						Style(settingsQuietBtn).OnClick(func() { value.Set("") })
				})
			})
		})
	}

	providers := m.registry.List()
	providerIDs := make([]string, 0, len(providers))
	providerLabels := make(map[string]string, len(providers))
	providerPresets := make(map[string]llm.Provider, len(providers))
	for _, p := range providers {
		id := string(p.ID)
		providerLabels[id] = p.Label
		providerPresets[id] = p
		if p.Hidden {
			continue
		}
		providerIDs = append(providerIDs, id)
	}
	providerName := func(id string) string {
		if label, ok := providerLabels[id]; ok {
			return label
		}
		return id
	}

	// 换供应商时带出它的默认模型与接口地址。首帧 prev 是零值，
	// 所以不会在打开设置页时覆盖已经保存的配置。
	ui.Watch(m.Provider.Get, func(id, prev string) {
		if prev == "" || prev == id {
			return
		}
		if m.skipProviderPreset == id {
			// 这次变化来自载入已保存的连接，模型和地址已经在连接里一起
			// 设置好了，不能被供应商预设覆盖。
			m.skipProviderPreset = ""
			return
		}
		m.skipProviderPreset = ""
		preset, ok := providerPresets[id]
		if !ok {
			return
		}
		m.Model.Set(preset.DefaultModel)
		m.BaseURL.Set(preset.DefaultBaseURL)
		m.Status.Set("")
	})

	conversationAdvanced := ui.NewSignal(false)
	imageAdvanced := ui.NewSignal(false)

	// connectionEditor 是一套模型的编辑表单，用在「添加模型提供商」和
	// 行内展开编辑两种场景；同一时间只会有一份挂载。
	connectionEditor := func() {
		ui.Column().Label("连接编辑").Style(localCard, s.Width(s.Fill), s.Align(s.Stretch),
			s.Padding(20), s.Gap(16)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if m.EditingConnection.Get() == newConnectionID {
							return "添加模型提供商"
						}
						if conn, ok := connectionByID(m.Connections.Get(), m.EditingConnection.Get()); ok {
							return "编辑 " + m.connectionTitle(conn)
						}
						return "编辑连接"
					}).Style(s.Grow(1), s.FontSize(15), s.FontWeight(s.Semibold))
					connectionBadge(m.conversationCheckView)
				})
				ui.Text("API Key 只保存在这台设备，仅用于访问上面的接口地址。").Style(localMutedText)
			})
			field("名称", m.Name, "留空则按供应商与模型自动命名")
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("供应商").Style(s.FontSize(13), s.FontWeight(s.Medium))
				ui.SelectNamed(m.Provider, providerIDs, providerName).Label("供应商选择").
					Key("settings-provider").Style(settingsInput, s.Width(s.Fill))
			})
			field("模型", m.Model, "填写供应商提供的模型名称")
			secretField("API Key", m.APIKey, "sk-...")
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				ui.Button(func() string {
					if conversationAdvanced.Get() {
						return "收起高级设置"
					}
					return "高级设置 · 接口地址"
				}).Key("settings-conversation-advanced").Style(settingsAdvancedBtn).OnClick(func() {
					conversationAdvanced.Set(!conversationAdvanced.Peek())
				})
			})
			ui.Show(func() bool { return conversationAdvanced.Get() }, func() {
				field("接口地址", m.BaseURL, "https://…")
			})
			connectionDetail(m.conversationCheckView)
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center),
				s.Padding(s.Pad(16, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(func() string {
					return saveStatusText(m.ConvSaving.Get(), m.Status.Get(), m.conversationDraftKey() != m.ConvSaved.Get())
				}).Label("保存状态").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Button("取消").Key("settings-conversation-cancel").Style(settingsTestBtn).
					Disabled(func() bool { return m.ConvSaving.Get() }).
					OnClick(func() { m.cancelConversationEdit() })
				ui.Button(func() string {
					view := m.conversationCheckView()
					if view.Fresh && view.Phase == CheckChecking {
						return "测试中…"
					}
					return "测试连接"
				}).Key("settings-test").Style(settingsTestBtn).Disabled(func() bool {
					view := m.conversationCheckView()
					return view.Fresh && view.Phase == CheckChecking
				}).OnClick(func() { m.testConversation() })
				ui.PrimaryButton("保存").Key("settings-save").Style(settingsSaveBtn).
					Disabled(func() bool { return m.ConvSaving.Get() }).
					OnClick(func() { m.saveConversation() })
			})
		})
	}

	// connectionRow 是列表里的一套已保存连接：名称、当前状态与操作。
	connectionRow := func(conn llm.Connection) {
		title := m.connectionTitle(conn)
		ui.Column().Label("连接："+title).Style(localCard, s.Width(s.Fill),
			s.Padding(s.Pad(14, 16)), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(m.connectionName(conn)).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true))
						ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Column().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(func() s.Color {
								if m.ActiveConnection.Get() == conn.ID {
									return s.Palette.Success
								}
								return s.Palette.TextMuted
							}))
							ui.Text(func() string {
								if m.ActiveConnection.Get() == conn.ID {
									return "当前使用"
								}
								return "已保存"
							}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
								if m.ActiveConnection.Get() == conn.ID {
									return s.Palette.Success
								}
								return s.Palette.TextMuted
							}))
						})
					})
					ui.Text(m.connectionSummary(conn)).Style(localMutedText, s.SingleLine(true))
				})
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Show(func() bool { return m.ActiveConnection.Get() != conn.ID }, func() {
						ui.Button("设为当前").Key("connection-activate-" + conn.ID).
							Label("设为当前 " + title).Style(settingsRowActivateBtn).
							Disabled(func() bool { return m.connectionActionsDisabled() }).
							OnClick(func() { m.activateConnection(conn.ID) })
					})
					ui.Button("编辑").Key("connection-edit-" + conn.ID).
						Label("编辑 " + title).Style(settingsRowActionBtn).
						Disabled(func() bool { return m.connectionActionsDisabled() }).
						OnClick(func() { m.editConnection(conn.ID) })
					ui.Show(func() bool { return len(m.Connections.Get()) > 1 }, func() {
						ui.Button("删除").Key("connection-delete-" + conn.ID).
							Label("删除 " + title).Style(settingsRowDeleteBtn).
							Disabled(func() bool { return m.connectionActionsDisabled() }).
							OnClick(func() { m.deleteConnection(conn.ID) })
					})
				})
			})
		})
	}

	conversationPanel := func() {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Label("对话模型配置").Style(s.Width(s.Fill), s.MaxWidth(640), s.Gap(14),
				s.Padding(s.Pad(0, 0, 24))).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text("模型").Style(s.FontSize(18), s.FontWeight(s.Semibold))
					ui.Text("填入各提供商的 API 密钥即可使用其模型。对话使用标记为「当前使用」的一套。").Style(localMutedText)
				})
				ui.Show(func() bool { return m.EditingConnection.Get() == newConnectionID }, connectionEditor)
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.For(m.Connections, func(conn llm.Connection) string { return conn.ID },
						func(conn llm.Connection) {
							ui.Show(func() bool { return m.EditingConnection.Get() != conn.ID }, func() {
								connectionRow(conn)
							})
							ui.Show(func() bool { return m.EditingConnection.Get() == conn.ID }, connectionEditor)
						})
				})
				ui.Show(func() bool { return m.EditingConnection.Get() == "" }, func() {
					ui.Button("＋ 添加模型提供商").Key("settings-connection-new").Label("添加模型提供商").
						Style(settingsAddProviderBtn).Disabled(func() bool { return m.ConvSaving.Get() }).
						OnClick(func() { m.startNewConnection() })
				})
				ui.Show(func() bool { return m.EditingConnection.Get() == "" && m.Status.Get() != "" }, func() {
					ui.Text(m.Status).Label("连接保存状态").Style(s.FontSize(12), s.TextColor(func() s.Color {
						return settingsStatusColor(m.Status.Get())
					}))
				})
			})
		})
	}
	localPanel := func() {
		m.startRefresh()
		ui.ScrollView().Label("本地模型设置内容").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			panel := ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 0, 24)))
			width := panel.Size()
			panel.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(16), s.Align(s.Start)).Children(func() {
					ui.Column().Style(s.Gap(12), s.Dynamic(func() s.Attr {
						if w := width.Get().Width; w > 0 && w < localPanelSplitMinWidth {
							return s.Width(s.Fill)
						}
						return s.Of(s.Width(s.Percent(32)), s.MinWidth(220), s.MaxWidth(304))
					})).Children(func() {
						ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(12), s.MinHeight(104)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Text("本地服务").Style(s.Grow(1), s.FontSize(15), s.FontWeight(s.Semibold))
								ui.Row().Style(localStatusPill).Children(func() {
									ui.Column().Style(s.Width(8), s.Height(8), s.Radius(999), s.Background(func() s.Color {
										return stateColor(m.ServiceState.Get())
									}))
									ui.Text(func() string { return serviceLabel(m.ServiceState.Get()) }).Style(s.FontWeight(s.Semibold))
								})
							})
							ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Button("启动").Key("local-service-start").Style(localPrimaryBtn, s.Grow(1)).
									Disabled(func() bool {
										state := m.ServiceState.Get()
										return state != sidecar.StateStopped && state != sidecar.StateError
									}).
									OnClick(func() {
										m.runAction("本地服务已启动", func(ctx context.Context) error { return m.local.StartLocalService(ctx) })
									})
								ui.Button("关闭").Key("local-service-stop").Style(localSecondaryBtn, s.Grow(1)).
									Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
									OnClick(func() {
										m.runAction("本地服务已关闭", func(context.Context) error { return m.local.StopLocalService() })
									})
								ui.Button("重启").Key("local-service-restart").Style(localSecondaryBtn, s.Grow(1)).
									Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
									OnClick(func() {
										m.runAction("本地服务已重启", func(ctx context.Context) error { return m.local.RestartLocalService(ctx) })
									})
							})
							ui.Text(func() string {
								if m.ServiceState.Get() != sidecar.StateError {
									return ""
								}
								return m.ServiceError.Get()
							}).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
							ui.Text(func() string { return runningLocalModelsText(m.LocalModels.Get()) }).Style(localMutedText)
						})
						ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(5), s.MinHeight(104)).Children(func() {
							ui.Text("本地服务内存").Style(localMutedText)
							ui.Text(func() string {
								return uikit.FormatMemoryBytes(m.MemoryStats.Get().RSSBytes)
							}).Style(s.FontSize(18), s.FontWeight(s.Semibold))
							ui.ProgressBar(func() float64 {
								return memoryUsage(m.MemoryStats.Get())
							}).Label("本地服务内存占用").Style(s.Width(s.Fill), s.Height(5))
							ui.Text(func() string {
								stats := m.MemoryStats.Get()
								if stats.PeakBytes <= 0 {
									return "每秒刷新"
								}
								return "峰值 " + uikit.FormatMemoryBytes(stats.PeakBytes) + " · 每秒刷新"
							}).Style(localMutedText)
						})
						ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(10)).Children(func() {
							// 标题和紧凑的保存按钮同一行，选择框与说明在下方整行显示。
							ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
								ui.Text("模型下载镜像").Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true),
									s.FontSize(14), s.FontWeight(s.Semibold))
								ui.Button("保存").Key("hf-endpoint-save").Label("保存镜像设置").Style(localPrimaryBtn).
									OnClick(func() { m.saveEndpoint() })
							})
							ui.Select(m.EndpointMode, endpointModes).Label("镜像选择").Key("hf-endpoint-mode").
								Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
									s.BorderWidth(1), s.BorderColor(s.Palette.Border))
							ui.Show(func() bool { return m.EndpointMode.Get() == modeCustom }, func() {
								ui.TextInput(m.EndpointValue).Placeholder("https://...").Label("自定义镜像地址").Key("hf-endpoint-custom").
									Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
										s.BorderWidth(1), s.BorderColor(s.Palette.Border))
							})
							ui.Text(m.EndpointMsg).Style(localMutedText)
							ui.Text("镜像用于 Hugging Face 与人脸模型下载；仅影响新下载。").Style(localMutedText)
						})
					})
					ui.Column().Style(s.Basis(360), s.Grow(1), s.MinWidth(0), s.Gap(12)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 2, 8)), s.Gap(10), s.Align(s.Center),
							s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Selectable().Children(func() {
							ui.Text("内置模型").Style(s.FontSize(15), s.FontWeight(s.Semibold))
							ui.Text(func() string {
								return localModelsHeaderSummary(m.ServiceState.Get(), m.LocalModels.Get(), m.MemoryStats.Get(), m.DownloadJobs.Get())
							}).Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						})
						ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
							ui.For(m.LocalModels, func(model service.LocalModelView) string { return model.ID }, func(model service.LocalModelView) {
								localModelRow(m, model)
							})
						})
					})
				})
			})
		})
	}
	assistantPanel := func() {
		if m.contextFiles != nil {
			c := ui.Current()
			go m.loadPersonal(c)
		}
		personalField := func(label, desc, key, name string, file contextfiles.File, value *ui.Signal[string], limit, height float64) {
			ui.Column().Style(s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Text(label).Style(s.FontSize(14), s.FontWeight(s.Semibold))
					ui.Spacer().Style(s.Grow(1))
					ui.Text(func() string {
						return strconv.Itoa(utf8.RuneCountInString(value.Get())) + " / " + strconv.Itoa(int(limit))
					}).Style(s.FontSize(12), s.TextColor(func() s.Color {
						if utf8.RuneCountInString(value.Get()) > int(limit) {
							return s.Palette.Danger
						}
						return s.Palette.TextMuted
					}))
					ui.Button("保存").Key("contextFiles-save-" + key).Label("保存" + name).Style(personalSaveBtn).OnClick(func() {
						c := ui.Current()
						m.savePersonal(c, file, value, name)
					})
				})
				if desc != "" {
					ui.Text(desc).Style(localMutedText)
				}
				ui.TextArea(value).Key("contextFiles-"+key).Label(key+"-input").Style(personalTextArea, s.Height(height))
			})
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 0, 24, 0))).Children(func() {
				ui.Column().Label("助手人设").Style(localCard, s.Width(s.Fill), s.MaxWidth(900),
					s.Align(s.Stretch), s.Padding(24), s.Gap(20)).Children(func() {
					ui.Column().Style(s.Gap(6)).Children(func() {
						ui.Text("助手人设").Style(s.FontSize(16), s.FontWeight(s.Semibold))
						ui.Text("直接编辑两份 Markdown 文件。它们会在对话开始时作为人设背景注入，不覆盖系统规则和工具权限。").Style(localMutedText)
					})
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
					personalField("助手身份 · IDENTITY.md", "它是谁：名字、身份与整体气质。这是 Markdown 原文，修改后可直接看到最终设定。", "identity", "助手身份", contextfiles.Identity, m.Identity, contextfiles.IdentityLimit, 150)
					personalField("表达风格 · SOUL.md", "它怎样说话：语气、措辞、回答习惯与边界。同样按 Markdown 原文编辑。", "soul", "表达风格", contextfiles.Soul, m.Soul, contextfiles.SoulLimit, 190)
					ui.Show(func() bool { return m.PersonalMsg.Get() != "" }, func() {
						ui.Row().Style(s.Width(s.Fill),
							s.Padding(s.Pad(12, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
							ui.Text(m.PersonalMsg).Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						})
					})
				})
			})
		})
	}
	memoryPanel := func() {
		memory.Panel(m.Memory)
	}
	imagePanel := func() {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(14), s.Width(s.Fill), s.Padding(s.Pad(0, 0, 24))).Children(func() {
				ui.Column().Label("图像生成配置").Style(localCard, s.Width(s.Fill), s.MaxWidth(640),
					s.Align(s.Stretch), s.Padding(20), s.Gap(16)).Children(func() {
					ui.Column().Style(s.Gap(4)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
							ui.Text("图像生成").Style(s.Grow(1), s.FontSize(15), s.FontWeight(s.Semibold))
							connectionBadge(m.imageCheckView)
						})
						ui.Text("用于在对话中生成图片；与对话模型分开配置，默认使用 OpenAI 兼容的 Images API。").Style(localMutedText)
					})
					field("图像供应商", m.ImageProvider, "openai")
					field("图像模型", m.ImageModel, "gpt-image-1")
					secretField("图像 API Key", m.ImageAPIKey, "sk-...")
					ui.Row().Style(s.Width(s.Fill)).Children(func() {
						ui.Button(func() string {
							if imageAdvanced.Get() {
								return "收起高级设置"
							}
							return "高级设置 · 图像接口地址"
						}).Key("settings-image-advanced").Style(settingsAdvancedBtn).OnClick(func() {
							imageAdvanced.Set(!imageAdvanced.Peek())
						})
					})
					ui.Show(func() bool { return imageAdvanced.Get() }, func() {
						field("图像接口地址", m.ImageBaseURL, "https://api.openai.com/v1")
					})
					connectionDetail(m.imageCheckView)
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center),
						s.Padding(s.Pad(16, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Text(func() string {
							return saveStatusText(m.ImageSaving.Get(), m.ImageStatus.Get(), m.imageDraftKey() != m.ImageSaved.Get())
						}).Label("图像设置保存状态").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						ui.Button(func() string {
							view := m.imageCheckView()
							if view.Fresh && view.Phase == CheckChecking {
								return "测试中…"
							}
							return "测试连接"
						}).Key("settings-image-test").Style(settingsTestBtn).Disabled(func() bool {
							view := m.imageCheckView()
							return view.Fresh && view.Phase == CheckChecking
						}).OnClick(func() { m.testImage() })
						ui.PrimaryButton("保存图像设置").Key("settings-image-save").Style(settingsSaveBtn).
							Disabled(func() bool { return m.ImageSaving.Get() }).
							OnClick(func() { m.saveImage() })
					})
				})
			})
		})
	}
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("设置").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MaxWidth(1080), s.Padding(s.Pad(16, 20)), s.Gap(14)).Children(func() {
			ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Gap(28), s.Align(s.Stretch)).Children(func() {
				settingsNav(m.Tab)
				panels := []func(){conversationPanel, localPanel, assistantPanel, memoryPanel, extensionPanel(m)}
				if imagegen.Enabled {
					panels = append(panels, imagePanel)
				}
				ui.TabPanels(m.Tab, panels...)
			})
		})
	})
}

// settingsNav 画设置分类的竖向导航。TabsBase 保留方向键、Home/End
// 与标签页的无障碍语义，外观则是轻量的图标导航。
func settingsNav(selected *ui.Signal[int]) {
	tabs := ui.TabsBase(selected)
	tabs.List.Label("设置导航").Style(settingsNavList).Children(func() {
		for _, section := range settingsSections {
			if !section.Enabled {
				continue
			}
			tabs.Tab().Label(section.Label).Style(settingsNavItem).Children(func() {
				ui.Icon(section.Icon()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				ui.Text(section.Label).Style(s.SingleLine(true), s.MinWidth(0))
			})
		}
	})
}

func connectionBadge(view func() connectionView) {
	ui.Row().Style(localStatusPill).Children(func() {
		ui.Column().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(func() s.Color {
			return view().Tone
		}))
		ui.Text(func() string { return view().Badge }).Style(s.FontSize(12), s.FontWeight(s.Semibold))
	})
}

// settingsStatusColor 让列表下方的保存/切换/删除状态按结果着色。
func settingsStatusColor(status string) s.Color {
	for _, prefix := range []string{"保存失败", "删除失败", "切换失败", "读取", "未接入服务"} {
		if strings.HasPrefix(status, prefix) {
			return s.Palette.Danger
		}
	}
	return s.Palette.TextMuted
}

func connectionDetail(view func() connectionView) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(8), s.Background(s.Palette.SurfaceHover)).Children(func() {
		ui.Text(func() string { return view().Detail }).Style(s.Grow(1), s.FontSize(12), s.LineHeight(1.5),
			s.TextColor(func() s.Color {
				if view().Phase == CheckFailed {
					return s.Palette.Danger
				}
				return s.Palette.TextMuted
			}))
	})
}

func localModelRow(m *Model, model service.LocalModelView) {
	state := func() localModelState {
		job, hasJob := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
		return deriveLocalModelState(model, job, hasJob, m.LocalOp.Get())
	}
	ui.Column().Key("local-model-"+model.ID).Label("本地模型："+model.Label).
		Style(localCard, s.Width(s.Fill), s.Gap(10)).
		Selectable().
		Children(func() {
			if model.GroupFirst {
				ui.Text(model.GroupLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Margin(s.Pad(0, 0, 2)))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					ui.Text(model.Label).Style(s.FontWeight(s.Semibold))
					if model.DetailURL != "" {
						ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Text(model.DetailPrefix).Style(localDetailPrefix)
							ui.Link(model.DetailLabel, model.DetailURL).Style(localDetailLink).Tooltip(model.DetailLabel)
						})
					}
					ui.Text("预计内存 " + model.Memory).Style(localMutedText)
					ui.Show(func() bool { return state().Reason != "" }, func() {
						ui.Text(func() string { return state().Reason }).Style(s.FontSize(12), s.TextColor(func() s.Color {
							return localPhaseReasonColor(state().Phase)
						}))
					})
					ui.Show(func() bool {
						op := m.LocalOp.Get()
						return op.ModelID == model.ID && op.Error != ""
					}, func() {
						ui.Text(func() string { return m.LocalOp.Get().Error }).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
					})
				})
				ui.Column().Style(s.Gap(8), s.Align(s.End), s.NoShrink(true)).Children(func() {
					ui.Row().Style(localStatusPill).Children(func() {
						ui.Column().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(func() s.Color {
							return localPhaseColor(state().Phase)
						}))
						ui.Text(func() string { return state().Label }).Style(s.FontSize(12), s.FontWeight(s.Semibold))
					})
					ui.Show(func() bool { return state().Phase == localPhaseStarting }, func() {
						ui.Button("启动中…").Key("local-model-starting-" + model.ID).Style(localSecondaryBtn).Disabled(true)
					})
					ui.Show(func() bool { return state().Phase == localPhaseStopping }, func() {
						ui.Button("停止中…").Key("local-model-stopping-" + model.ID).Style(localSecondaryBtn).Disabled(true)
					})
					ui.Show(func() bool { return state().Phase == localPhaseRunning }, func() {
						if canStopLocalModel(model) {
							ui.Button("停止").Key("local-model-stop-" + model.ID).Style(localSecondaryBtn).
								Label("停止 " + model.Label).
								Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
								OnClick(func() { m.stopLocalModel(model) })
						} else if model.Pinned {
							ui.Text("常驻，随服务启停").Style(localMutedText)
						}
					})
					ui.Show(func() bool { return localPhaseAllowsDownload(state().Phase, model) }, func() {
						ui.Button(downloadLabel(model)).Key("local-model-download-" + model.ID).Style(localModelPrimaryBtn).
							Label(downloadLabel(model) + " " + model.Label).
							Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { m.downloadLocalModel(model) })
					})
					ui.Show(func() bool { return state().Phase == localPhaseDownloaded && model.Loadable }, func() {
						ui.Button("运行").Key("local-model-run-" + model.ID).Style(localModelPrimaryBtn).
							Label("运行 " + model.Label).
							Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { m.runLocalModel(model) })
					})
				})
			})
			// 下载中的进度区横跨整张卡片，取消按钮和进度条同宽对齐；
			// 状态徽标仍在上方标题行的右侧。
			ui.Show(func() bool { return state().Phase == localPhaseDownloading }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(s.Pad(10, 0, 0, 0)),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(func() string {
							job, hasJob := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
							if !hasJob {
								return "正在准备下载"
							}
							return formatDownloadAmount(job)
						}).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
						ui.Spacer().Style(s.Grow(1))
						ui.Text(func() string {
							job, hasJob := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
							if !hasJob {
								return ""
							}
							return downloadPercentText(job)
						}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					})
					ui.ProgressBar(func() float64 {
						return downloadProgressValue(m.DownloadJobs.Get(), model.ID)
					}).Label("下载进度").Style(s.Width(s.Fill), s.Height(6))
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Text(func() string {
							job, hasJob := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
							if !hasJob {
								return ""
							}
							return formatDownloadSpeed(job)
						}).Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						ui.Button("取消下载").Key("local-model-cancel-" + model.ID).Style(localSecondaryBtn).
							Disabled(func() bool {
								if m.ServiceState.Get() != sidecar.StateReady {
									return true
								}
								_, hasJob := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
								return !hasJob
							}).
							OnClick(func() { m.cancelLocalDownload(model) })
					})
				})
			})
		})
}

func localModelsHeaderSummary(state sidecar.State, models []service.LocalModelView, memory sidecar.MemoryStats, jobs map[string]service.LocalDownloadJob) string {
	if state != sidecar.StateReady {
		return "本地服务未启动，暂时不能运行模型"
	}
	running := 0
	for _, model := range models {
		if localModelRunning(model) {
			running++
		}
	}
	downloading := 0
	seen := map[string]struct{}{}
	for _, job := range jobs {
		if job.Status == "downloading" {
			if _, ok := seen[job.ModelID]; !ok {
				seen[job.ModelID] = struct{}{}
				downloading++
			}
		}
	}
	if running == 0 {
		if downloading > 0 {
			return "正在下载 " + strconv.Itoa(downloading) + " 个模型"
		}
		return "下载后点运行，无需重启"
	}
	summary := "运行中 " + strconv.Itoa(running) + " 个"
	if downloading > 0 {
		summary += " · 下载中 " + strconv.Itoa(downloading) + " 个"
	}
	if memory.RSSBytes > 0 {
		summary += " · 本地服务内存 " + uikit.FormatMemoryBytes(memory.RSSBytes)
	}
	return summary
}

func localPhaseColor(phase localModelPhase) s.Color {
	switch phase {
	case localPhaseDownloading, localPhaseStarting, localPhaseStopping, localPhaseInterrupted:
		return s.Palette.Warning
	case localPhaseDownloadFail:
		return s.Palette.Danger
	case localPhaseRunning:
		return s.Palette.Success
	default:
		return s.Palette.TextMuted
	}
}

func localPhaseReasonColor(phase localModelPhase) s.Color {
	switch phase {
	case localPhaseDownloadFail:
		return s.Palette.Danger
	case localPhaseInterrupted:
		return s.Palette.Warning
	default:
		return s.Palette.TextMuted
	}
}

func formatDownloadAmount(job service.LocalDownloadJob) string {
	switch {
	case job.TotalBytes > 0:
		return formatByteCount(job.DownloadedBytes) + " / " + formatByteCount(job.TotalBytes)
	case job.DownloadedBytes > 0:
		return "已下载 " + formatByteCount(job.DownloadedBytes)
	default:
		return "正在准备下载"
	}
}

func downloadPercentText(job service.LocalDownloadJob) string {
	fraction := downloadFraction(job)
	if fraction < 0 {
		return ""
	}
	pct := fraction * 100
	if pct < 10 {
		// 2 MB / 275 MB 在整数百分比里会显示成 0%，看起来像卡住了。
		return strconv.FormatFloat(pct, 'f', 1, 64) + "%"
	}
	return strconv.Itoa(int(pct+0.5)) + "%"
}

func formatDownloadSpeed(job service.LocalDownloadJob) string {
	if job.SpeedBytesPerSecond <= 0 {
		return ""
	}
	text := formatByteCount(job.SpeedBytesPerSecond) + "/s"
	if remaining := job.TotalBytes - job.DownloadedBytes; remaining > 0 {
		seconds := float64(remaining) / float64(job.SpeedBytesPerSecond)
		text += " · 预计剩余约 " + formatRemainingTime(seconds)
	}
	return text
}

func formatRemainingTime(seconds float64) string {
	if seconds < 1 {
		return "不到 1 秒"
	}
	total := int(math.Ceil(seconds))
	if total < 60 {
		return strconv.Itoa(total) + " 秒"
	}
	minutes := total / 60
	rest := total % 60
	if minutes < 60 {
		if rest == 0 {
			return strconv.Itoa(minutes) + " 分钟"
		}
		return strconv.Itoa(minutes) + " 分 " + strconv.Itoa(rest) + " 秒"
	}
	hours := minutes / 60
	minutes %= 60
	if minutes == 0 {
		return strconv.Itoa(hours) + " 小时"
	}
	return strconv.Itoa(hours) + " 小时 " + strconv.Itoa(minutes) + " 分"
}

func formatByteCount(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	if bytes < 1024 {
		return strconv.FormatInt(bytes, 10) + " B"
	}
	value := float64(bytes)
	units := []string{"KB", "MB", "GB", "TB"}
	for _, unit := range units {
		value /= 1024
		if value < 1024 || unit == "TB" {
			return strconv.FormatFloat(value, 'f', 1, 64) + " " + unit
		}
	}
	return strconv.FormatInt(bytes, 10) + " B"
}

func downloadLabel(model service.LocalModelView) string {
	switch model.DownloadStatus {
	case service.DownloadCancelled:
		return "重新下载"
	case "download_failed", service.DownloadInterrupted:
		return "重试下载"
	default:
		return "下载"
	}
}

func serviceLabel(state sidecar.State) string {
	switch state {
	case sidecar.StateReady:
		return "已就绪"
	case sidecar.StateStarting:
		return "启动中"
	case sidecar.StateStopping:
		return "停止中"
	case sidecar.StateError:
		return "异常"
	default:
		return "已停止"
	}
}

func stateColor(state sidecar.State) s.Color {
	switch state {
	case sidecar.StateReady:
		return s.Palette.Success
	case sidecar.StateStarting, sidecar.StateStopping:
		return s.Palette.Warning
	case sidecar.StateError, sidecar.StateStopped:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func memoryUsage(stats sidecar.MemoryStats) float64 {
	if stats.PeakBytes <= 0 || stats.RSSBytes <= 0 {
		return 0
	}
	value := float64(stats.RSSBytes) / float64(stats.PeakBytes)
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}
