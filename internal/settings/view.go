package settings

import (
	"context"
	"strconv"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/icons"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/sidecar"
	"ark/internal/uikit"
)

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
	localMutedText    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	localDetailPrefix = s.Of(localMutedText, s.NoShrink(true), s.SingleLine(true))
	localDetailLink   = s.Of(s.FontSize(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
)

// View 画设置页：四个标签页分别是对话模型、本地模型、个性化与图像生成。
func View(m *Model) {
	showKey := ui.NewSignal(false)
	field := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.TextInput(value).Placeholder(placeholder).Key("settings-" + label).Style(settingsInput)
		})
	}
	secretField := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Row().Style(settingsSecretWrap).Children(func() {
				input := ui.TextInput(value).Placeholder(placeholder).Password(func() bool { return !showKey.Get() })
				input.Key("settings-" + label).Style(settingsSecretText)
				ui.ToggleBase(showKey).Key("settings-" + label + "-visible").Label("显示 " + label).
					Style(settingsRevealBtn).Children(func() {
					ui.Icon(func() *ui.SVG {
						if showKey.Get() {
							return icons.EyeOff()
						}
						return icons.Eye()
					}).Style(s.Width(16), s.Height(16))
				})
			})
		})
	}
	conversationPanel := func() {
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			ui.Column().Label("对话模型配置").Style(localCard, s.Width(s.Fill), s.MaxWidth(640),
				s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Padding(20), s.Gap(18)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text("连接信息").Style(s.FontSize(15), s.FontWeight(s.Semibold))
					ui.Text("默认使用 DeepSeek；密钥只保存在本机数据库，不会随代码提交。").Style(localMutedText)
				})
				field("供应商", m.Provider, "deepseek")
				field("模型", m.Model, "deepseek-v4-flash")
				field("接口地址", m.BaseURL, "https://api.deepseek.com")
				secretField("API Key", m.APIKey, "sk-...")
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center),
					s.Padding(s.Pad(16, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
					ui.Text(m.Status).Label("保存状态").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.PrimaryButton("保存").Key("settings-save").Style(settingsSaveBtn).OnClick(func() { m.saveConversation() })
				})
			})
		})
	}
	localPanel := func() {
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			m.startRefresh()
			ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Width(s.Percent(32)), s.MinWidth(220), s.MaxWidth(304), s.Gap(12)).Children(func() {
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
						ui.Text("模型下载镜像").Style(localMutedText)
						ui.Select(m.EndpointMode, endpointModes).Label("镜像选择").Key("hf-endpoint-mode").
							Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
								s.BorderWidth(1), s.BorderColor(s.Palette.Border))
						ui.Show(func() bool { return m.EndpointMode.Get() == modeCustom }, func() {
							ui.TextInput(m.EndpointValue).Placeholder("https://...").Label("自定义镜像地址").Key("hf-endpoint-custom").
								Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
									s.BorderWidth(1), s.BorderColor(s.Palette.Border))
						})
						ui.Button("保存镜像设置").Key("hf-endpoint-save").Style(localPrimaryBtn, s.Width(s.Fill)).
							OnClick(func() { m.saveEndpoint() })
						ui.Text(m.EndpointMsg).Style(localMutedText)
						ui.Text("镜像用于 Hugging Face 与人脸模型下载；仅影响新下载。").Style(localMutedText)
					})
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 2, 8)), s.Gap(10), s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Selectable().Children(func() {
						ui.Text("内置模型").Style(s.FontSize(15), s.FontWeight(s.Semibold))
						ui.Text("下载后点运行，无需重启").Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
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
		if m.personal != nil {
			c := ui.Current()
			go m.loadPersonal(c)
		}
		personalField := func(label, desc, key, name string, file personal.File, value *ui.Signal[string], limit, height float64) {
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
					ui.Button("保存").Key("personal-save-" + key).Label("保存" + name).Style(personalSaveBtn).OnClick(func() {
						c := ui.Current()
						m.savePersonal(c, file, value, name)
					})
				})
				if desc != "" {
					ui.Text(desc).Style(localMutedText)
				}
				ui.TextArea(value).Key("personal-"+key).Label(key+"-input").Style(personalTextArea, s.Height(height))
			})
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 24, 24, 24))).Children(func() {
				ui.Column().Label("个性化").Style(localCard, s.Width(s.Fill), s.MaxWidth(900),
					s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Padding(24), s.Gap(20)).Children(func() {
					ui.Column().Style(s.Gap(6)).Children(func() {
						ui.Text("个性化").Style(s.FontSize(16), s.FontWeight(s.Semibold))
						ui.Text("管理助手人设、你的档案与长期记忆；这些内容作为背景注入，不覆盖系统规则和工具权限。").Style(localMutedText)
					})
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
					personalField("助手身份（≤200 字符）", "定义助手的名字、身份与整体气质。作为人设背景注入对话，不覆盖系统规则。", "identity", "助手身份", personal.Identity, m.Identity, personal.IdentityLimit, 150)
					personalField("表达风格（≤2000 字符）", "调整助手的语气、措辞与回答习惯。属于人设背景，不覆盖系统规则和工具限制。", "soul", "表达风格", personal.Soul, m.Soul, personal.SoulLimit, 190)
					personalField("用户档案（≤1000 字符）", "记录你希望助手长期了解的信息，例如称呼、背景与习惯。每轮作为背景注入对话。", "user", "用户档案", personal.User, m.User, personal.UserLimit, 150)
					personalField("长期记忆（≤4000 字符）", "跨会话保留的重要信息与结论。助手按需读取，经你明确要求或确认后才写入。", "memory", "长期记忆", personal.Memory, m.Memory, personal.MemoryLimit, 210)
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
	imagePanel := func() {
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			ui.Column().Label("图像生成配置").Style(localCard, s.Width(s.Fill), s.MaxWidth(640),
				s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Padding(20), s.Gap(18)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text("图像生成").Style(s.FontSize(15), s.FontWeight(s.Semibold))
					ui.Text("用于 generate_image 工具；与对话模型分开配置，默认使用 OpenAI 兼容 Images API。").Style(localMutedText)
				})
				field("图像供应商", m.ImageProvider, "openai")
				field("图像模型", m.ImageModel, "gpt-image-1")
				field("图像接口地址", m.ImageBaseURL, "https://api.openai.com/v1")
				secretField("图像 API Key", m.ImageAPIKey, "sk-...")
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center),
					s.Padding(s.Pad(16, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
					ui.Text(m.ImageStatus).Label("图像设置保存状态").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.PrimaryButton("保存图像设置").Key("settings-image-save").Style(settingsSaveBtn).OnClick(func() { m.saveImage() })
				})
			})
		})
	}
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("设置").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MaxWidth(1080), s.Padding(s.Pad(16, 20)), s.Gap(14)).Children(func() {
			ui.Tabs(m.Tab, "对话模型", "本地模型", "个性化", "图像生成")
			ui.TabPanels(m.Tab, conversationPanel, localPanel, assistantPanel, imagePanel)
		})
	})
}

func localModelRow(m *Model, model service.LocalModelView) {
	ui.Column().Key("local-model-"+model.ID).Label("本地模型："+model.Label).
		Style(localCard, s.Width(s.Fill), s.Gap(10)).
		Selectable().
		Children(func() {
			if model.GroupFirst {
				ui.Text(model.GroupLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Margin(s.Pad(0, 0, 2)))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					ui.Text(model.Label).Style(s.FontWeight(s.Semibold))
					if model.DetailURL != "" {
						ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Text(model.DetailPrefix).Style(localDetailPrefix)
							ui.Link(model.DetailLabel, model.DetailURL).Style(localDetailLink).Tooltip(model.DetailLabel)
						})
					}
					ui.Text("预计内存 " + model.Memory).Style(localMutedText)
					ui.Show(func() bool {
						job, ok := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
						return ok && job.Status == "downloading"
					}, func() {
						ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text("下载进度").Style(localMutedText)
								ui.Text(func() string {
									job, ok := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
									if !ok {
										return ""
									}
									return formatDownloadProgress(job)
								}).Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
							})
							ui.ProgressBar(func() float64 {
								return downloadProgressValue(m.DownloadJobs.Get(), model.ID)
							}).Label("下载进度").Style(s.Width(s.Fill), s.Height(6))
						})
					})
					ui.Show(func() bool {
						job, ok := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
						return ok && job.Error != "" && (job.Status == "download_failed" || job.Status == service.DownloadInterrupted)
					}, func() {
						ui.Text(func() string {
							job, ok := downloadJobForModel(m.DownloadJobs.Get(), model.ID)
							if !ok {
								return ""
							}
							return job.Error
						}).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
					})
				})
				ui.Column().Style(s.Gap(8), s.Align(s.End), s.NoShrink(true)).Children(func() {
					ui.Row().Style(localStatusPill).Children(func() {
						ui.Column().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(func() s.Color {
							return modelStateColor(model)
						}))
						ui.Text(modelStateLabel(model)).Style(s.FontSize(12), s.FontWeight(s.Semibold))
					})
					switch {
					case model.DownloadStatus == "downloading":
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("下载中").Key("local-model-downloading-" + model.ID).Style(localSecondaryBtn).Disabled(true)
							ui.Button("取消下载").Key("local-model-cancel-" + model.ID).Style(localSecondaryBtn).
								Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
								OnClick(func() { m.cancelLocalDownload(model) })
						})
					case !model.Downloaded && model.Downloadable:
						ui.Button(downloadLabel(model)).Key("local-model-download-" + model.ID).Style(localSecondaryBtn).
							Label(downloadLabel(model) + " " + model.Label).
							Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { m.downloadLocalModel(model) })
					case model.Downloaded && model.Loadable && !localModelRunning(model) && model.RuntimeStatus != "loading":
						ui.Button("运行").Key("local-model-run-" + model.ID).Style(localSecondaryBtn).
							Label("运行 " + model.Label).
							Disabled(func() bool { return m.ServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { m.runLocalModel(model) })
					}
				})
			})
		})
}

func formatDownloadProgress(job service.LocalDownloadJob) string {
	if job.TotalBytes > 0 {
		return uikit.FormatMemoryBytes(job.DownloadedBytes) + " / " + uikit.FormatMemoryBytes(job.TotalBytes) + " · " + strconv.Itoa(job.Progress) + "%"
	}
	if job.DownloadedBytes > 0 {
		return "已下载 " + uikit.FormatMemoryBytes(job.DownloadedBytes)
	}
	return "正在准备下载"
}

func modelStateLabel(model service.LocalModelView) string {
	switch {
	case model.DownloadStatus == "downloading":
		return "下载中"
	case model.DownloadStatus == service.DownloadInterrupted:
		return "下载中断"
	case model.DownloadStatus == service.DownloadCancelled:
		return "已取消"
	case model.DownloadStatus == "download_failed":
		return "下载失败"
	case !model.Downloaded:
		return "未下载"
	case model.RuntimeStatus == "unsupported":
		return "已下载 · 暂不支持运行"
	case model.RuntimeStatus == "loading":
		return "加载中"
	case localModelRunning(model):
		return "运行中"
	default:
		return "已下载"
	}
}

func modelStateColor(model service.LocalModelView) s.Color {
	switch {
	case model.DownloadStatus == "downloading" || model.RuntimeStatus == "loading":
		return s.Palette.Warning
	case model.DownloadStatus == "download_failed" || model.DownloadStatus == service.DownloadInterrupted:
		return s.Palette.Danger
	case model.DownloadStatus == service.DownloadCancelled:
		return s.Palette.TextMuted
	case model.Downloaded && localModelRunning(model):
		return s.Palette.Success
	default:
		return s.Palette.TextMuted
	}
}

func downloadLabel(model service.LocalModelView) string {
	if model.DownloadStatus == service.DownloadCancelled {
		return "重新下载"
	}
	if model.DownloadStatus == "download_failed" || model.DownloadStatus == service.DownloadInterrupted {
		return "重试下载"
	}
	return "下载"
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
