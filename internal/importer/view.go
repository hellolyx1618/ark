package importer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/uikit"
)

var (
	addBtn     = s.Of(s.Padding(s.Pad(5, 12)), s.Radius(8))
	primaryBtn = s.Of(s.Padding(s.Pad(6, 14)), s.Radius(8),
		s.Disabled(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted)))
	subtleBtn = s.Of(s.Padding(s.Pad(5, 10)), s.Radius(8), s.Background(s.Palette.Surface))
	quietBtn  = s.Of(s.Padding(s.Pad(3, 5)), s.Radius(6), s.Background(s.Transparent), s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)))
	linkBtn = s.Of(s.Padding(s.Pad(2, 4)), s.Background(s.Transparent), s.BorderWidth(0),
		s.TextColor(s.Palette.Accent), s.Cursor(s.CursorPointer),
		s.Hover(s.TextColor(s.Palette.AccentHover)))
	taskCardSel = s.Of(s.Background(s.Palette.Surface), s.BorderWidth(1, 1, 1, 3), s.BorderColor(s.Palette.Accent))
	taskCardOff = s.Of(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Hover(s.BorderColor(s.Palette.Accent.Alpha(0.45))))
)

// View 画导入页：新建任务、任务列表与任务详情。
func View(m *Model) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Selectable().Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
			ui.Text("导入").Label("页面标题").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.ScrollView().Style(s.Padding(s.Pad(6, 20, 20))).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1080), s.Margin(s.Pad(0, s.AutoMargin)), s.Gap(12)).Children(func() {
				newTaskSection(m)
				ui.Show(func() bool { return m.Error.Get() != "" }, func() {
					notice(func() string { return m.Error.Get() }, s.Palette.Danger)
				})
				taskLayout(m)
			})
		})
	})
}

func newTaskSection(m *Model) {
	ui.Column().Label("新建任务卡片").Style(s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Radius(10),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(12), s.Padding(s.Pad(7, 0)), s.Align(s.Center)).Children(func() {
			ui.Button("").Label("选择照片或文件夹").Key("pick-menu").
				Style(addBtn, s.Padding(s.Pad(6, 12)), s.MinWidth(112)).
				Disabled(func() bool { return m.imports == nil || m.picking }).
				Menu(func(menu *ui.Menu) {
					menu.Item("照片（可多选）").OnClick(func() { m.pick("photos") })
					menu.Item("文件夹（可多选）").OnClick(func() { m.pick("folders") })
				}).Children(func() {
				ui.Icon(icons.Plus()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				ui.Text("选择")
				ui.Icon(icons.ChevronDown()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			})
			ui.Column().Style(s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("新建导入任务").Style(s.FontWeight(s.Semibold))
				ui.Text("照片或文件夹可多选，按顺序执行。").
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.4))
				ui.Text("照片和 EXIF 只在本机处理，不上传。").
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.4))
			})
			ui.Spacer().Style(s.Grow(1))
			ui.PrimaryButton("创建任务").Key("create-task").Style(primaryBtn).
				Disabled(func() bool { return len(m.SelectedPaths.Get()) == 0 }).
				DimDisabled(false).OnClick(func() { m.createTask() })
		})
		ui.Show(func() bool { return len(m.SelectedPaths.Get()) > 0 }, func() {
			ui.Text(func() string { return selectedPathsSummary(m.SelectedPaths.Get()) }).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.For(m.SelectedPaths, func(path string) string { return path }, func(path string) {
				ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Radius(8),
					s.Background(s.Palette.SurfaceHover), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10)).Children(func() {
					ui.Icon(selectedPathIcon(path)).Style(s.Width(18), s.Height(18), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(filepath.Base(path)).Style(s.SingleLine(true), s.FontWeight(s.Medium))
						ui.Text(uikit.ShortPath(path)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
					ui.Button("移除").Key("remove-picked-" + path).Style(quietBtn).OnClick(func() {
						m.SelectedPaths.Update(func(paths []string) []string {
							out := make([]string, 0, len(paths)-1)
							for _, p := range paths {
								if p != path {
									out = append(out, p)
								}
							}
							return out
						})
					})
				})
			})
		})
	})
}

func taskLayout(m *Model) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
		ui.Column().Label("任务列表栏").Style(s.Width(360), s.NoShrink(true), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(s.Palette.Border), s.Margin(s.Pad(0, 0, 10, 0))).Children(func() {
				tabButton(m, "active", "进行中")
				tabButton(m, "done", "已完成")
			})
			ui.Dynamic(func() {
				for _, group := range groupImportTasks(m.VisibleTasks.Get()) {
					if group.Label != "" {
						ui.Text(group.Label).Style(s.Padding(s.Pad(6, 2, 0, 2)), s.FontSize(11),
							s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					}
					for _, t := range group.Tasks {
						taskCard(m, t)
					}
				}
			})
			ui.Show(func() bool { return len(m.VisibleTasks.Get()) == 0 }, func() {
				ui.Text(func() string {
					if m.Tab.Get() == "active" {
						return "没有进行中的任务"
					}
					return "还没有已完成的任务"
				}).Style(s.Padding(s.Pad(18, 12)), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Column().Label("任务详情面板").Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(16)), s.Radius(10),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.MinHeight(260)).Children(func() {
			ui.Show(func() bool { return m.activeTask() != nil }, func() {
				taskDetail(m)
			}, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					ui.Text(func() string {
						if m.Tab.Get() == "active" {
							return "没有进行中的导入任务"
						}
						return "还没有导入的照片"
					}).Style(s.FontSize(16), s.FontWeight(s.Medium))
					ui.Text("在上方选择照片或文件夹创建任务，或让 Agent 在对话里直接创建。").
						Style(s.TextColor(s.Palette.TextMuted))
				})
			})
		})
	})
}

func tabButton(m *Model, id, label string) {
	on := func() bool { return m.Tab.Get() == id }
	ui.ButtonBase().Label(label).Key("task-tab-"+id).Style(s.Padding(s.Pad(5, 2, 8, 2)),
		s.Background(s.Transparent), s.BorderWidth(0, 0, 2, 0),
		s.BorderColor(func() s.Color {
			if on() {
				return s.Palette.Accent
			}
			return s.Transparent
		}), s.TextColor(func() s.Color {
			if on() {
				return s.Palette.Text
			}
			return s.Palette.TextMuted
		}), s.FontWeight(func() s.Weight {
			if on() {
				return s.Semibold
			}
			return s.Regular
		}), s.Margin(s.Pad(0, 0, -2, 0)), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Text(label)
			ui.Text(func() string { return strconv.Itoa(m.tabCount(id)) }).
				Style(s.MinWidth(18), s.Padding(s.Pad(0, 5)), s.Radius(999), s.TextAlign(s.Center),
					s.FontSize(11), s.Background(func() s.Color {
						if on() {
							return s.Palette.Accent.Alpha(0.15)
						}
						return s.Palette.SurfaceHover
					}), s.TextColor(func() s.Color {
						if on() {
							return s.Palette.Accent
						}
						return s.Palette.TextMuted
					}))
		})
	}).OnClick(func() { m.switchTab(id) })
}

func taskCard(m *Model, t service.ImportTask) {
	ui.ButtonBase().Label(t.ID).Key("task-"+t.ID).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(10),
		s.Justify(s.Start), s.Gap(8), s.Dynamic(func() s.Attr {
			if m.ActiveTaskID.Get() == t.ID {
				return taskCardSel
			}
			return taskCardOff
		})).Children(func() {
		ui.Icon(taskSourceIcon(t)).Style(s.Width(18), s.Height(18), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(func() string {
				if m.Tab.Get() == "done" {
					return taskListTitle(t)
				}
				return taskDisplayTitle(t)
			}).Style(s.SingleLine(true), s.FontWeight(s.Semibold))
			ui.Show(func() bool { return m.Tab.Get() == "active" }, func() {
				ui.Text(func() string { return sourceLabel(t) }).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Text(func() string { return strconv.Itoa(t.Done) + " / " + strconv.Itoa(t.Total) }).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
		ui.Show(func() bool { return m.Tab.Get() != "done" || t.Status != service.StoreTaskSucceeded }, func() {
			statusChip(t.Status, "task-status-"+t.ID)
		})
	}).OnClick(func() { m.selectTask(t.ID) })
}

func taskDetail(m *Model) {
	ui.Column().Style(s.Grow(1), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						t := m.activeTask()
						if t == nil {
							return ""
						}
						return taskDisplayTitle(*t)
					}).Label("任务详情标题").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true))
					ui.Box().Label("任务详情状态").Style(s.Padding(s.Pad(2, 8)), s.Radius(999), s.NoShrink(true),
						s.FontSize(11), s.Background(func() s.Color {
							t := m.activeTask()
							if t == nil {
								return s.Palette.SurfaceHover
							}
							return statusColor(t.Status).Alpha(0.15)
						}), s.TextColor(func() s.Color {
							t := m.activeTask()
							if t == nil {
								return s.Palette.TextMuted
							}
							return statusColor(t.Status)
						})).Children(func() {
						ui.Text(func() string {
							t := m.activeTask()
							if t == nil {
								return ""
							}
							return statusLabel(t.Status)
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						t := m.activeTask()
						if t == nil {
							return ""
						}
						return "来源：" + sourceLabel(*t)
					}).Label("任务详情来源").
						Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					ui.Text(func() string {
						t := m.activeTask()
						if t == nil {
							return ""
						}
						return "任务 ID：" + t.ID
					}).Label("任务详情任务ID").
						Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
			})
			ui.Show(func() bool {
				t := m.activeTask()
				return t != nil && (t.SourceKind == "agent" || taskCanHide(t.Status))
			}, func() {
				ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
					ui.Show(func() bool {
						t := m.activeTask()
						return t != nil && t.SourceKind == "agent"
					}, func() {
						ui.Button("查看来源").Key("task-view-source").Style(quietBtn).OnClick(func() { m.viewSource() })
					})
					ui.Show(func() bool {
						t := m.activeTask()
						return t != nil && taskCanHide(t.Status)
					}, func() {
						ui.Button("").Label("更多任务操作").Key("task-more").
							Style(quietBtn, s.Width(26), s.Height(26), s.Padding(0), s.Align(s.Center), s.Justify(s.Center)).
							Menu(func(menu *ui.Menu) {
								menu.Item("从列表移除").OnClick(func() {
									t := m.activeTask()
									if t == nil {
										return
									}
									m.runAction(func(ctx context.Context) error { return m.imports.HideImportTask(ctx, t.ID) })
								})
							}).Children(func() {
							ui.Icon(icons.Ellipsis()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
						})
					})
				})
			})
		})
		ui.Show(func() bool {
			t := m.activeTask()
			return t != nil && taskShowsProgress(t.Status)
		}, func() {
			ui.Column().Style(s.Padding(s.Pad(14)), s.Radius(10), s.Background(s.Palette.SurfaceHover),
				s.Gap(6), s.Margin(s.Pad(14, 0, 12, 0))).Children(func() {
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					ui.Text("导入进度").Style(s.TextColor(s.Palette.TextMuted))
					ui.Spacer().Style(s.Grow(1))
					ui.Text(func() string {
						t := m.activeTask()
						if t == nil {
							return "0%"
						}
						return strconv.Itoa(int(t.Percent()*100)) + "%"
					}).Style(s.FontSize(22), s.FontWeight(s.Semibold))
				})
				ui.ProgressBar(func() float64 {
					t := m.activeTask()
					if t == nil {
						return 0
					}
					return t.Percent()
				}).Label("任务导入进度").Style(s.Width(s.Fill), s.Height(8))
				ui.Show(func() bool {
					t := m.activeTask()
					return t != nil && t.CurrentPath != ""
				}, func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.Dot()).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.Accent))
						ui.Text(func() string {
							t := m.activeTask()
							if t == nil {
								return ""
							}
							return filepath.Base(t.CurrentPath)
						}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						ui.Spacer().Style(s.Grow(1))
						ui.Text(func() string {
							t := m.activeTask()
							if t == nil {
								return ""
							}
							return strconv.Itoa(t.Done) + "/" + strconv.Itoa(t.Total)
						}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				t := m.activeTask()
				if t == nil {
					return ""
				}
				return taskSummaryLine(*t)
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Spacer().Style(s.Grow(1))
			ui.Show(func() bool { return m.viewPhotosFn != nil && len(m.importedPhotoIDs()) > 0 }, func() {
				ui.PrimaryButton(func() string { return fmt.Sprintf("查看这 %d 张照片", len(m.importedPhotoIDs())) }).
					Key("task-view-photos").Label("查看这次导入的照片").Style(primaryBtn).OnClick(func() {
					ids := m.importedPhotoIDs()
					if m.viewPhotosFn != nil && len(ids) > 0 {
						m.viewPhotosFn(ids)
					}
				})
			})
		})
		ui.Show(func() bool { return len(m.VisibleItems.Get()) > 0 }, func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Row().Style(s.Padding(s.Pad(10, 0, 6, 0)), s.Align(s.Center)).Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text("照片明细").Style(s.FontWeight(s.Semibold))
						ui.Text(func() string {
							if m.ShowAll.Get() || len(m.Items.Get()) <= 4 {
								return "· 全部"
							}
							return "· 最近 4 项"
						}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
					ui.Spacer().Style(s.Grow(1))
					ui.Show(func() bool { return len(m.Items.Get()) > 4 }, func() {
						ui.Button(func() string {
							if m.ShowAll.Get() {
								return "收起"
							}
							return "查看全部"
						}).Key("task-view-all").Style(linkBtn).OnClick(func() {
							m.ShowAll.Set(!m.ShowAll.Get())
						})
					})
				})
				ui.For(m.VisibleItems, func(it service.ImportTaskItem) int64 { return it.ID }, func(it service.ImportTaskItem) {
					taskFileRow(it)
				})
			})
		})
		ui.Show(func() bool { return m.activeTask() != nil }, func() {
			taskActions(m)
		})
	})
}

func taskFileRow(it service.ImportTaskItem) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(9, 10)), s.Radius(8), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10)).Children(func() {
		ui.Icon(itemStateIcon(it.State)).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(itemStateColor(it.State)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(filepath.Base(it.Path)).Style(s.SingleLine(true), s.FontWeight(s.Medium))
			ui.Text(func() string { return itemDetailLabel(it) }).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Text(func() string { return itemStateLabel(it.State) }).
			Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	})
}

func taskActions(m *Model) {
	ui.Row().Style(s.Gap(8), s.Margin(s.Pad(12, 0, 0))).Children(func() {
		action := func(label, key string, fn func(context.Context, string) error, styles ...s.Attr) {
			attrs := append([]s.Attr{subtleBtn}, styles...)
			ui.Button(label).Key(key).Style(attrs...).OnClick(func() {
				t := m.activeTask()
				if t == nil {
					return
				}
				m.runAction(func(ctx context.Context) error { return fn(ctx, t.ID) })
			})
		}
		ui.Show(func() bool {
			t := m.activeTask()
			return t != nil && t.Status == service.StoreTaskRunning
		}, func() {
			action("暂停", "task-pause", func(ctx context.Context, id string) error { return m.imports.PauseImportTask(ctx, id) })
			action("取消任务", "task-cancel-running", func(ctx context.Context, id string) error { return m.imports.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := m.activeTask()
			return t != nil && t.Status == service.StoreTaskPaused
		}, func() {
			action("继续", "task-resume", func(ctx context.Context, id string) error { return m.imports.ResumeImportTask(ctx, id) }, primaryBtn)
			action("取消任务", "task-cancel-paused", func(ctx context.Context, id string) error { return m.imports.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := m.activeTask()
			return t != nil && t.Status == service.StoreTaskQueued
		}, func() {
			action("立即开始", "task-start", func(ctx context.Context, id string) error { return m.imports.StartImportTask(ctx, id) }, primaryBtn)
			action("取消任务", "task-cancel-queued", func(ctx context.Context, id string) error { return m.imports.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := m.activeTask()
			return t != nil && (t.Status == service.StoreTaskPartial || t.Status == service.StoreTaskFailed)
		}, func() {
			ui.Button(func() string {
				t := m.activeTask()
				if t == nil {
					return "重试"
				}
				return "重试 " + strconv.Itoa(t.Failed) + " 项"
			}).Key("task-retry-failed").Label("重试失败项").Style(primaryBtn).OnClick(func() {
				t := m.activeTask()
				if t == nil {
					return
				}
				m.runAction(func(ctx context.Context) error { return m.imports.RetryImportTask(ctx, t.ID, nil) })
			})
			action("忽略失败项", "task-ignore-failed", func(ctx context.Context, id string) error {
				_, err := m.imports.IgnoreFailedImportItems(ctx, id)
				return err
			})
		})
	})
}

// notice 是一块提示区域。
func notice[V ui.StringValue](text V, color s.Color) {
	ui.Text(text).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(8), s.Background(s.Palette.Surface),
		s.TextColor(color), s.LineHeight(1.5))
}

// ---------- 展示文案 ----------

func selectedPathsSummary(paths []string) string {
	photos, dirs := 0, 0
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			dirs++
			continue
		}
		photos++
	}
	parts := make([]string, 0, 2)
	if photos > 0 {
		parts = append(parts, strconv.Itoa(photos)+" 张照片")
	}
	if dirs > 0 {
		parts = append(parts, strconv.Itoa(dirs)+" 个文件夹")
	}
	if len(parts) == 0 {
		return ""
	}
	return "已选 " + strings.Join(parts, " + ")
}

type importTaskGroup struct {
	Label string
	Tasks []service.ImportTask
}

// groupImportTasks 按本地日期给任务分组；列表已经按创建时间倒序，所以连续
// 相同日期的任务为一组。没有创建时间的旧任务 / 测试数据不显示日期头。
func groupImportTasks(tasks []service.ImportTask) []importTaskGroup {
	groups := make([]importTaskGroup, 0)
	for _, t := range tasks {
		label := ""
		if !t.CreatedAt.IsZero() {
			at := t.CreatedAt.Local()
			label = at.Format("1月2日")
			if at.Year() != time.Now().Year() {
				label = at.Format("2006年1月2日")
			}
		}
		if len(groups) == 0 || groups[len(groups)-1].Label != label {
			groups = append(groups, importTaskGroup{Label: label})
		}
		groups[len(groups)-1].Tasks = append(groups[len(groups)-1].Tasks, t)
	}
	return groups
}

// taskListTitle 是任务卡上的短标题：日期已经由分组头给出，卡片里只留时间。
func taskListTitle(t service.ImportTask) string {
	if t.Title != "" && t.Title != t.ID {
		return t.Title
	}
	count := t.Total
	if count <= 0 {
		count = len(t.Paths)
	}
	if !t.CreatedAt.IsZero() {
		if count > 0 {
			return fmt.Sprintf("%s 导入 · %d 张照片", t.CreatedAt.Local().Format("15:04"), count)
		}
		return t.CreatedAt.Local().Format("15:04") + " 导入"
	}
	return taskDisplayTitle(t)
}

func taskDisplayTitle(t service.ImportTask) string {
	if t.Title != "" && t.Title != t.ID {
		return t.Title
	}
	count := t.Total
	if count <= 0 {
		count = len(t.Paths)
	}
	when := ""
	if !t.CreatedAt.IsZero() {
		when = t.CreatedAt.Local().Format("1月2日 15:04")
	}
	switch {
	case when != "" && count > 0:
		return fmt.Sprintf("%s 导入 · %d 张照片", when, count)
	case when != "":
		return when + " 导入"
	case count > 0:
		return fmt.Sprintf("导入 %d 张照片", count)
	}
	return "导入照片"
}

func taskSummaryLine(t service.ImportTask) string {
	if t.Total == 0 && (t.Status == service.StoreTaskQueued || t.Status == service.StoreTaskRunning) {
		return "正在扫描照片…"
	}
	if t.Status == service.StoreTaskSucceeded {
		summary := fmt.Sprintf("已导入 %d 张照片", t.Success)
		if t.Skipped > 0 {
			summary += fmt.Sprintf(" · 跳过 %d 张", t.Skipped)
		}
		return summary
	}
	summary := fmt.Sprintf("共 %d 张照片 · 已处理 %d", t.Total, t.Done)
	if t.Success > 0 {
		summary += fmt.Sprintf(" · 已导入 %d", t.Success)
	}
	if t.Failed > 0 {
		summary += fmt.Sprintf(" · 失败 %d", t.Failed)
	}
	if t.Skipped > 0 {
		summary += fmt.Sprintf(" · 跳过 %d", t.Skipped)
	}
	return summary
}

// importedPhotoIDs 取当前任务里已经成功入库的照片 ID；“查看这次导入的照片”
// 用它把媒体库筛到这一批照片。明细还没加载完时返回空，按钮等信号更新后出现。
func (m *Model) importedPhotoIDs() []int64 {
	t := m.activeTask()
	if t == nil {
		return nil
	}
	var ids []int64
	for _, item := range m.Items.Get() {
		if item.TaskID == t.ID && item.State == service.StoreItemSucceeded && item.PhotoID != 0 {
			ids = append(ids, item.PhotoID)
		}
	}
	return ids
}

func selectedPathIcon(path string) *ui.SVG {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return icons.Folder()
	}
	return icons.FileImage()
}

func taskSourceIcon(t service.ImportTask) *ui.SVG {
	if t.SourceKind == "agent" {
		return icons.Bot()
	}
	return icons.Folder()
}

func statusLabel(status string) string {
	switch status {
	case service.StoreTaskQueued:
		return "排队中"
	case service.StoreTaskRunning:
		return "进行中"
	case service.StoreTaskPaused:
		return "已暂停"
	case service.StoreTaskSucceeded:
		return "已完成"
	case service.StoreTaskPartial:
		return "部分失败"
	case service.StoreTaskFailed:
		return "失败"
	case service.StoreTaskCanceled:
		return "已取消"
	}
	return status
}

func statusColor(status string) s.Color {
	switch status {
	case service.StoreTaskRunning:
		return s.Palette.Accent
	case service.StoreTaskPartial, service.StoreTaskFailed:
		return s.Palette.Danger
	case service.StoreTaskSucceeded:
		return s.Palette.Success
	}
	return s.Palette.TextMuted
}

func statusChip(status, label string) {
	color := statusColor(status)
	ui.Box().Label(label).Style(s.Padding(s.Pad(2, 8)), s.Radius(999), s.NoShrink(true),
		s.Background(color.Alpha(0.15)), s.TextColor(color), s.FontSize(11)).Children(func() {
		ui.Text(statusLabel(status))
	})
}

// stageLabel 把服务层内部阶段名变成给用户看的中文。扫描阶段包含画面描述和
// 向量化，界面只知道粗阶段，所以用「读取画面描述」而不是泄漏 scan。
func stageLabel(stage string) string {
	switch stage {
	case "scan":
		return "读取画面描述"
	case "embed":
		return "生成向量"
	case "store":
		return "写入媒体库"
	}
	return ""
}

func itemDetailLabel(it service.ImportTaskItem) string {
	if it.Error != "" {
		return friendly(it.Error, it.Path)
	}
	switch it.State {
	case service.StoreItemSkipped:
		return "照片已在媒体库中，已跳过"
	case service.StoreItemCanceled:
		return "已取消，不会继续处理"
	case service.StoreItemFailed:
		return "导入失败，请重试"
	}
	if label := stageLabel(it.Stage); label != "" {
		return label
	}
	switch it.State {
	case service.StoreItemRunning:
		return "处理中"
	case service.StoreItemSucceeded:
		return "已导入"
	case service.StoreItemPending:
		return "等待处理"
	}
	return ""
}

func itemStateLabel(state string) string {
	switch state {
	case service.StoreItemSucceeded:
		return "已导入"
	case service.StoreItemFailed:
		return "失败"
	case service.StoreItemRunning:
		return "处理中"
	case service.StoreItemSkipped:
		return "已跳过"
	case service.StoreItemCanceled:
		return "已取消"
	}
	return "等待中"
}

func itemStateColor(state string) s.Color {
	switch state {
	case service.StoreItemSucceeded:
		return s.Palette.Success
	case service.StoreItemFailed:
		return s.Palette.Danger
	case service.StoreItemRunning:
		return s.Palette.Accent
	}
	return s.Palette.TextMuted
}

func itemStateIcon(state string) *ui.SVG {
	switch state {
	case service.StoreItemSucceeded:
		return icons.Check()
	case service.StoreItemFailed:
		return icons.CircleAlert()
	case service.StoreItemRunning:
		return icons.LoaderCircle()
	case service.StoreItemSkipped:
		return icons.CircleMinus()
	case service.StoreItemCanceled:
		return icons.CircleX()
	default:
		return icons.Clock()
	}
}

// taskShowsProgress 只给排队 / 进行中 / 暂停的任务画进度。完成、取消的
// 结果已经确定；失败和部分失败也已有确定结果，不该再显示 100% 误导成完成。
func taskShowsProgress(status string) bool {
	switch status {
	case service.StoreTaskQueued, service.StoreTaskRunning, service.StoreTaskPaused:
		return true
	}
	return false
}

// taskCanHide 报告任务是否可以从列表移除。失败 / 部分失败也是终态结果：
// 用户可以重试或忽略，也可以选择不再看这条记录；隐藏不会删已导入的照片。
func taskCanHide(status string) bool {
	switch status {
	case service.StoreTaskSucceeded, service.StoreTaskCanceled, service.StoreTaskFailed, service.StoreTaskPartial:
		return true
	}
	return false
}

func sourceLabel(t service.ImportTask) string {
	if t.SourceKind == "agent" {
		return "Agent 创建"
	}
	return "手动创建"
}

// friendly 把内部错误改写成用户能照着做的话。
func friendly(message, path string) string {
	for _, prefix := range []string{"ark/pipeline: ", "ark/sidecar: ", "ark/store: ", "ark: "} {
		message = strings.ReplaceAll(message, prefix, "")
	}
	message = strings.ReplaceAll(message, "加工照片 "+path+"：", "")
	message = strings.TrimSpace(strings.ReplaceAll(message, "本地服务拒绝了请求：", ""))
	if strings.Contains(message, "本地服务暂不可用") {
		switch {
		case strings.Contains(message, "connection refused"), strings.Contains(message, "dial tcp"), strings.Contains(message, "no such host"):
			return "本地服务未启动，请在“设置 → 本地模型”启动后重试。"
		case strings.Contains(message, "尚未下载"):
			return "本地服务缺少所需模型，请在“设置 → 本地模型”下载后重试。"
		case strings.Contains(message, "尚未就绪"):
			return "本地服务还在准备模型，请稍后重试。"
		default:
			return "本地服务暂不可用，请稍后重试。"
		}
	}
	return message
}
