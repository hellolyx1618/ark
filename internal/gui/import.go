package gui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/app"
)

// ---------- 导入任务页 ----------

func sameImportTasks(a, b []app.ImportTask) bool {
	return slices.EqualFunc(a, b, func(x, y app.ImportTask) bool {
		return x.ID == y.ID && x.Title == y.Title && x.Status == y.Status &&
			x.Total == y.Total && x.Done == y.Done && x.Success == y.Success &&
			x.Failed == y.Failed && x.Skipped == y.Skipped &&
			x.CurrentPath == y.CurrentPath && x.Error == y.Error && x.Hidden == y.Hidden
	})
}

func sameImportItems(a, b []app.ImportTaskItem) bool {
	return slices.EqualFunc(a, b, func(x, y app.ImportTaskItem) bool {
		return x.ID == y.ID && x.State == y.State && x.Stage == y.Stage &&
			x.Error == y.Error && x.RetryCount == y.RetryCount
	})
}

// pickPhotos 弹出系统照片选择框；取消时返回空切片。
func pickPhotos() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择照片",
		Message:     "选择要导入的照片（可多选）",
		ButtonLabel: "选择",
		Filters: []mygo.FileFilter{{
			Name:       "照片",
			Extensions: []string{"jpg", "jpeg", "png", "heic", "heif", "webp", "gif", "bmp", "tif", "tiff"},
		}},
		Multiple: true,
	})
}

// pickFolders 弹出系统文件夹选择框；取消时返回空切片。
func pickFolders() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择文件夹",
		Message:     "选择要导入照片的文件夹（可多选）",
		ButtonLabel: "选择",
		Multiple:    true,
		Directory:   true,
	})
}

func selectedPathIcon(path string) string {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return "📁"
	}
	return "🖼️"
}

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

func importPage(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Selectable().Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
			ui.Text("导入").Label("页面标题").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.ScrollView().Style(s.Padding(s.Pad(6, 20, 20))).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1080), s.Margin(s.Pad(0, s.AutoMargin)), s.Gap(12)).Children(func() {
				newTaskSection(sh)
				ui.Show(func() bool { return sh.ImportError.Get() != "" }, func() {
					notice(func() string { return sh.ImportError.Get() }, s.Palette.Danger)
				})
				taskLayout(sh)
				upcomingSection()
			})
		})
	})
}

func newTaskSection(sh *Shell) {
	ui.Column().Label("新建任务卡片").Style(s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Radius(10),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(12), s.Padding(s.Pad(7, 0)), s.Align(s.Center)).Children(func() {
			ui.MenuButton("＋ 选择", func(m *ui.Menu) {
				m.Item("照片（可多选）").OnClick(sh.pickPhotos)
				m.Item("文件夹（可多选）").OnClick(sh.pickFolders)
			}).Key("pick-menu").Style(addBtn, s.Padding(s.Pad(6, 12)), s.MinWidth(112)).
				Disabled(func() bool { return sh.Svc == nil || sh.picking })
			ui.Column().Style(s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("新建导入任务").Style(s.FontWeight(s.Semibold))
				ui.Text("照片或文件夹可多选，按顺序执行。").
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.4))
			})
			ui.Spacer().Style(s.Grow(1))
			ui.PrimaryButton("创建任务").Key("create-task").Style(primaryBtn).
				Disabled(func() bool { return len(sh.SelectedPaths.Get()) == 0 }).
				DimDisabled(false).OnClick(sh.createImportTask)
		})
		ui.Show(func() bool { return len(sh.SelectedPaths.Get()) > 0 }, func() {
			ui.For(sh.SelectedPaths, func(path string) string { return path }, func(path string) {
				ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Radius(8),
					s.Background(s.Palette.SurfaceHover), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10)).Children(func() {
					ui.Text(selectedPathIcon(path))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(filepath.Base(path)).Style(s.SingleLine(true), s.FontWeight(s.Medium))
						ui.Text(shortPath(path)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
					ui.Button("移除").Key("remove-picked-" + path).Style(quietBtn).OnClick(func() {
						sh.SelectedPaths.Update(func(paths []string) []string {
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

func upcomingSection() {
	ui.Column().Label("即将支持").Style(s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Radius(10),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10)).Children(func() {
		ui.Text("即将支持").Style(s.FontSize(14), s.FontWeight(s.Semibold))
		ui.Row().Style(s.Gap(8)).Children(func() {
			for _, label := range []string{"定位轨迹", "微信朋友圈与聊天记录", "购物与账单"} {
				ui.Text(label).Style(s.Padding(s.Pad(3, 10)), s.Radius(999), s.FontSize(12),
					s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted))
			}
		})
	})
}

func taskLayout(sh *Shell) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
		ui.Column().Label("任务列表栏").Style(s.Width(360), s.NoShrink(true), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(s.Palette.Border), s.Margin(s.Pad(0, 0, 10, 0))).Children(func() {
				tabButton(sh, "active", "进行中")
				tabButton(sh, "done", "已完成")
			})
			ui.For(sh.VisibleImportTasks, func(t app.ImportTask) string { return t.ID }, func(t app.ImportTask) {
				taskCard(sh, t)
			})
			ui.Show(func() bool { return len(sh.VisibleImportTasks.Get()) == 0 }, func() {
				ui.Text(func() string {
					if sh.ImportTab.Get() == "active" {
						return "没有进行中的任务"
					}
					return "还没有已完成的任务"
				}).Style(s.Padding(s.Pad(18, 12)), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Column().Label("任务详情面板").Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(16)), s.Radius(10),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.MinHeight(260)).Children(func() {
			ui.Show(func() bool { return sh.activeTask() != nil }, func() {
				taskDetail(sh)
			}, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					ui.Text("还没有导入任务").Style(s.FontSize(16), s.FontWeight(s.Medium))
					ui.Text("在上方填写路径创建任务，或让 Agent 在对话里直接创建。").
						Style(s.TextColor(s.Palette.TextMuted))
				})
			})
		})
	})
}

func tabButton(sh *Shell, id, label string) {
	on := func() bool { return sh.ImportTab.Get() == id }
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
			ui.Text(func() string { return strconv.Itoa(sh.tabCount(id)) }).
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
	}).OnClick(func() { sh.ImportTab.Set(id) })
}

func taskCard(sh *Shell, t app.ImportTask) {
	ui.ButtonBase().Label(t.ID).Key("task-"+t.ID).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(10),
		s.Justify(s.Start), s.Gap(8), s.Dynamic(func() s.Attr {
			if sh.ActiveTaskID.Get() == t.ID {
				return taskCardSel
			}
			return taskCardOff
		})).Children(func() {
		ui.Text(func() string {
			if t.SourceKind == "agent" {
				return "🤖"
			}
			return "📁"
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(t.ID).Style(s.SingleLine(true), s.FontWeight(s.Semibold))
			ui.Text(func() string { return importSourceLabel(t) }).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Text(func() string { return strconv.Itoa(t.Done) + " / " + strconv.Itoa(t.Total) }).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		statusChip(t.Status, "task-status-"+t.ID)
	}).OnClick(func() { sh.selectTask(t.ID) })
}

func taskDetail(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Start)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return ""
					}
					return t.ID
				}).Label("任务详情任务ID").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(s.Semibold), s.SingleLine(true))
				ui.Box().Label("任务详情状态").Style(s.Padding(s.Pad(2, 8)), s.Radius(999), s.NoShrink(true),
					s.FontSize(11), s.Background(func() s.Color {
						t := sh.activeTask()
						if t == nil {
							return s.Palette.SurfaceHover
						}
						return statusColor(t.Status).Alpha(0.15)
					}), s.TextColor(func() s.Color {
						t := sh.activeTask()
						if t == nil {
							return s.Palette.TextMuted
						}
						return statusColor(t.Status)
					})).Children(func() {
					ui.Text(func() string {
						t := sh.activeTask()
						if t == nil {
							return ""
						}
						return statusLabel(t.Status)
					})
				})
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return ""
					}
					return "来源：" + importSourceLabel(*t)
				}).Label("任务详情来源").
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
			ui.Show(func() bool {
				t := sh.activeTask()
				return t != nil && (t.SourceKind == "agent" || taskCanHide(t.Status))
			}, func() {
				ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
					ui.Show(func() bool {
						t := sh.activeTask()
						return t != nil && t.SourceKind == "agent"
					}, func() {
						ui.Button("查看来源").Key("task-view-source").Style(quietBtn).OnClick(sh.viewTaskSource)
					})
					ui.Show(func() bool {
						t := sh.activeTask()
						return t != nil && taskCanHide(t.Status)
					}, func() {
						ui.Button("移除").Label("从列表移除").Key("task-hide").Style(quietBtn).OnClick(func() {
							t := sh.activeTask()
							if t == nil {
								return
							}
							sh.runImportAction(func(ctx context.Context) error { return sh.Svc.HideImportTask(ctx, t.ID) })
						})
					})
				})
			})
		})
		ui.Column().Style(s.Padding(s.Pad(14)), s.Radius(10), s.Background(s.Palette.SurfaceHover),
			s.Gap(6), s.Margin(s.Pad(14, 0, 12, 0))).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text("导入进度").Style(s.TextColor(s.Palette.TextMuted))
				ui.Spacer().Style(s.Grow(1))
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return "0%"
					}
					return strconv.Itoa(int(t.Percent()*100)) + "%"
				}).Style(s.FontSize(22), s.FontWeight(s.Semibold))
			})
			ui.ProgressBar(func() float64 {
				t := sh.activeTask()
				if t == nil {
					return 0
				}
				return t.Percent()
			}).Label("任务导入进度").Style(s.Width(s.Fill), s.Height(8))
			ui.Show(func() bool {
				t := sh.activeTask()
				return t != nil && t.CurrentPath != ""
			}, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text("●").Style(s.FontSize(10), s.TextColor(s.Palette.Accent))
					ui.Text(func() string {
						t := sh.activeTask()
						if t == nil {
							return ""
						}
						return filepath.Base(t.CurrentPath)
					}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					ui.Spacer().Style(s.Grow(1))
					ui.Text(func() string {
						t := sh.activeTask()
						if t == nil {
							return ""
						}
						return strconv.Itoa(t.Done) + "/" + strconv.Itoa(t.Total)
					}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				})
			})
		})
		ui.Text(func() string {
			return "共 " + sh.taskStat("total") + " 个文件 · 已处理 " + sh.taskStat("done") +
				" · 已入库 " + sh.taskStat("success") + " · 失败 " + sh.taskStat("failed") +
				" · 跳过 " + sh.taskStat("skipped")
		}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		ui.Show(func() bool { return len(sh.VisibleImportItems.Get()) > 0 }, func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Row().Style(s.Padding(s.Pad(10, 0, 6, 0)), s.Align(s.Center)).Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text("文件明细").Style(s.FontWeight(s.Semibold))
						ui.Text(func() string {
							if sh.ImportShowAll.Get() {
								return "· 全部"
							}
							return "· 最近 4 项"
						}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
					ui.Spacer().Style(s.Grow(1))
					ui.Button(func() string {
						if sh.ImportShowAll.Get() {
							return "收起"
						}
						return "查看全部"
					}).Key("task-view-all").Style(linkBtn).OnClick(func() {
						sh.ImportShowAll.Set(!sh.ImportShowAll.Get())
					})
				})
				ui.For(sh.VisibleImportItems, func(it app.ImportTaskItem) int64 { return it.ID }, func(it app.ImportTaskItem) {
					taskFileRow(it)
				})
			})
		})
		ui.Show(func() bool { return sh.activeTask() != nil }, func() {
			taskActions(sh)
		})
	})
}

func taskFileRow(it app.ImportTaskItem) {
	mark := map[string]string{
		app.StoreItemSucceeded: "✓", app.StoreItemFailed: "!", app.StoreItemRunning: "…",
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(9, 10)), s.Radius(8), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10)).Children(func() {
		ui.Text(mark[it.State]).Style(s.Width(16), s.TextAlign(s.Center), s.TextColor(itemStateColor(it.State)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(filepath.Base(it.Path)).Style(s.SingleLine(true), s.FontWeight(s.Medium))
			ui.Text(func() string {
				if it.Error == "" {
					return it.Stage
				}
				return friendly(it.Error, it.Path)
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Text(func() string { return itemStateLabel(it.State) }).
			Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	})
}

func taskActions(sh *Shell) {
	ui.Row().Style(s.Gap(8), s.Margin(s.Pad(12, 0, 0))).Children(func() {
		action := func(label, key string, fn func(context.Context, string) error, styles ...s.Attr) {
			attrs := append([]s.Attr{subtleBtn}, styles...)
			ui.Button(label).Key(key).Style(attrs...).OnClick(func() {
				t := sh.activeTask()
				if t == nil {
					return
				}
				sh.runImportAction(func(ctx context.Context) error { return fn(ctx, t.ID) })
			})
		}
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && t.Status == app.StoreTaskRunning
		}, func() {
			action("暂停", "task-pause", func(ctx context.Context, id string) error { return sh.Svc.PauseImportTask(ctx, id) })
			action("取消任务", "task-cancel-running", func(ctx context.Context, id string) error { return sh.Svc.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && t.Status == app.StoreTaskPaused
		}, func() {
			action("继续", "task-resume", func(ctx context.Context, id string) error { return sh.Svc.ResumeImportTask(ctx, id) }, primaryBtn)
			action("取消任务", "task-cancel-paused", func(ctx context.Context, id string) error { return sh.Svc.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && t.Status == app.StoreTaskQueued
		}, func() {
			action("立即开始", "task-start", func(ctx context.Context, id string) error { return sh.Svc.StartImportTask(ctx, id) }, primaryBtn)
			action("取消任务", "task-cancel-queued", func(ctx context.Context, id string) error { return sh.Svc.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && (t.Status == app.StoreTaskPartial || t.Status == app.StoreTaskFailed)
		}, func() {
			ui.Button(func() string {
				t := sh.activeTask()
				if t == nil {
					return "重试"
				}
				return "重试 " + strconv.Itoa(t.Failed) + " 项"
			}).Key("task-retry-failed").Label("重试失败项").Style(primaryBtn).OnClick(func() {
				t := sh.activeTask()
				if t == nil {
					return
				}
				sh.runImportAction(func(ctx context.Context) error { return sh.Svc.RetryImportTask(ctx, t.ID, nil) })
			})
			action("忽略失败项", "task-ignore-failed", func(ctx context.Context, id string) error {
				_, err := sh.Svc.IgnoreFailedImportItems(ctx, id)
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

// ---------- 任务数据 ----------

func (sh *Shell) startImportEvents() {
	if sh.importSubscribed || sh.Svc == nil {
		return
	}
	sh.importSubscribed = true
	c := ui.Current()
	ctx, cancel := context.WithCancel(context.Background())
	events, unsubscribe, err := sh.Svc.SubscribeImportTask(ctx, "")
	if err != nil {
		sh.importSubscribed = false
		cancel()
		return
	}
	ui.OnCleanup(func() {
		cancel()
		unsubscribe()
		sh.importSubscribed = false
	})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				c.Post(func() { sh.applyImportEvent(ev) })
			}
		}
	}()
}

func (sh *Shell) applyImportEvent(ev app.ImportTaskEvent) {
	if ev.Task != nil {
		tasks := slices.Clone(sh.ImportTasks.Get())
		found := false
		for i := range tasks {
			if tasks[i].ID == ev.TaskID {
				tasks[i] = *ev.Task
				found = true
				break
			}
		}
		if !found {
			tasks = append([]app.ImportTask{*ev.Task}, tasks...)
		}
		sh.setImportTasks(tasks)
	}
	if ev.TaskID == sh.ActiveTaskID.Get() || ev.Item != nil {
		sh.refreshActiveTaskItems()
	}
	sh.Memories.Set(sh.Svc.MemoryCount())
}

// checkSidecar 在后台探测本地模型服务是否在运行，并把结果写到 Sidecar。
func (sh *Shell) checkSidecar() {
	if sh.Svc == nil || sh.checking {
		return
	}
	sh.checking = true
	c := ui.Current()
	go func() {
		ready := sh.Svc.SidecarReady()
		c.Post(func() {
			sh.checking = false
			sh.Sidecar.Set(ready)
		})
	}()
}

func (sh *Shell) refreshImportTasks() {
	if sh.Svc == nil {
		return
	}
	c := ui.Current()
	go func() {
		tasks, err := sh.Svc.ListImportTasks(context.Background(), 0)
		if err != nil {
			return
		}
		c.Post(func() { sh.setImportTasks(tasks) })
	}()
}

func (sh *Shell) setImportTasks(tasks []app.ImportTask) {
	// 事件来自后台 goroutine，可能乱序到达；旧快照不能覆盖较新的状态。
	current := sh.ImportTasks.Get()
	for i := range tasks {
		for _, old := range current {
			if old.ID == tasks[i].ID && !tasks[i].UpdatedAt.IsZero() && old.UpdatedAt.After(tasks[i].UpdatedAt) {
				tasks[i] = old
				break
			}
		}
	}
	sh.ImportTasks.Set(slices.Clone(tasks))
	active := sh.ActiveTaskID.Get()
	if len(tasks) == 0 {
		sh.ActiveTaskID.Set("")
		sh.ImportItems.Set(nil)
		return
	}
	for _, t := range tasks {
		if t.ID == active {
			return
		}
	}
	for _, t := range tasks {
		if t.IsActive() {
			sh.selectTask(t.ID)
			return
		}
	}
	sh.selectTask(tasks[0].ID)
}

func (sh *Shell) selectTask(id string) {
	sh.ActiveTaskID.Set(id)
	sh.ImportShowAll.Set(false)
	sh.refreshActiveTaskItems()
}

func (sh *Shell) refreshActiveTaskItems() {
	if sh.Svc == nil {
		return
	}
	id := sh.ActiveTaskID.Get()
	if id == "" {
		sh.ImportItems.Set(nil)
		return
	}
	c := ui.Current()
	go func() {
		_, items, err := sh.Svc.GetImportTask(context.Background(), id)
		if err != nil {
			return
		}
		c.Post(func() { sh.ImportItems.Set(items) })
	}()
}

func (sh *Shell) runImportAction(fn func(context.Context) error) {
	if sh.Svc == nil {
		return
	}
	sh.ImportError.Set("")
	c := ui.Current()
	go func() {
		if err := fn(context.Background()); err != nil {
			c.Post(func() { sh.ImportError.Set(err.Error()) })
		}
		tasks, err := sh.Svc.ListImportTasks(context.Background(), 0)
		if err == nil {
			c.Post(func() {
				sh.setImportTasks(tasks)
				sh.refreshActiveTaskItems()
			})
		}
	}()
}

func (sh *Shell) pickPhotos() {
	sh.pickPaths(sh.PickPhotos, "照片")
}

func (sh *Shell) pickFolders() {
	sh.pickPaths(sh.PickFolders, "文件夹")
}

func (sh *Shell) pickPaths(pick func() ([]string, error), label string) {
	if sh.Svc == nil || sh.picking || pick == nil {
		return
	}
	sh.picking = true
	c := ui.Current()
	go func() {
		paths, err := pick()
		c.Post(func() {
			sh.picking = false
			switch {
			case err != nil:
				sh.ImportError.Set("没能打开" + label + "选择框（" + err.Error() + "）")
			case len(paths) > 0:
				seen := map[string]bool{}
				selected := slices.Clone(sh.SelectedPaths.Get())
				for _, p := range selected {
					seen[p] = true
				}
				for _, p := range paths {
					if !seen[p] {
						seen[p] = true
						selected = append(selected, p)
					}
				}
				sh.SelectedPaths.Set(selected)
			}
		})
	}()
}

func (sh *Shell) createImportTask() {
	paths := slices.Clone(sh.SelectedPaths.Get())
	if sh.Svc == nil || len(paths) == 0 {
		return
	}
	sh.SelectedPaths.Set(nil)
	sh.runImportAction(func(ctx context.Context) error {
		_, err := sh.Svc.CreateImportTask(ctx, paths, app.ImportSource{Kind: "manual"}, app.ImportOptions{})
		return err
	})
}

func (sh *Shell) viewTaskSource() {
	t := sh.activeTask()
	if t == nil || t.SourceRef == "" {
		return
	}
	sh.openConversation(strings.SplitN(t.SourceRef, ":", 2)[0])
}

// ---------- 侧栏与辅助 ----------

func (sh *Shell) tabCount(tab string) int {
	n := 0
	for _, t := range sh.ImportTasks.Get() {
		if (tab == "active") == t.IsActive() {
			n++
		}
	}
	return n
}

func (sh *Shell) activeTask() *app.ImportTask {
	id := sh.ActiveTaskID.Get()
	if id == "" {
		return nil
	}
	tasks := sh.ImportTasks.Get()
	for i := range tasks {
		if tasks[i].ID == id {
			return &tasks[i]
		}
	}
	return nil
}

func (sh *Shell) runningImportTask() *app.ImportTask {
	tasks := sh.ImportTasks.Get()
	for i := range tasks {
		if tasks[i].Status == app.StoreTaskRunning {
			return &tasks[i]
		}
	}
	return nil
}

func (sh *Shell) hasQueuedImport() bool {
	for _, t := range sh.ImportTasks.Get() {
		if t.Status == app.StoreTaskQueued || t.Status == app.StoreTaskPaused {
			return true
		}
	}
	return false
}

func (sh *Shell) statusText() string {
	if t := sh.runningImportTask(); t != nil {
		return "处理中 " + strconv.Itoa(int(t.Percent()*100)) + "%"
	}
	n := 0
	for _, t := range sh.ImportTasks.Get() {
		if t.Status == app.StoreTaskQueued || t.Status == app.StoreTaskPaused {
			n++
		}
	}
	switch {
	case n > 0:
		return strconv.Itoa(n) + " 个任务排队中"
	case sh.Sidecar.Get():
		return "已就绪"
	default:
		return "本地服务未启动"
	}
}

func (sh *Shell) taskStat(which string) string {
	t := sh.activeTask()
	if t == nil {
		return "0"
	}
	switch which {
	case "total":
		return strconv.Itoa(t.Total)
	case "done":
		return strconv.Itoa(t.Done)
	case "success":
		return strconv.Itoa(t.Success)
	case "failed":
		return strconv.Itoa(t.Failed)
	case "skipped":
		return strconv.Itoa(t.Skipped)
	}
	return "0"
}

func statusLabel(status string) string {
	switch status {
	case app.StoreTaskQueued:
		return "排队中"
	case app.StoreTaskRunning:
		return "进行中"
	case app.StoreTaskPaused:
		return "已暂停"
	case app.StoreTaskSucceeded:
		return "已完成"
	case app.StoreTaskPartial:
		return "部分失败"
	case app.StoreTaskFailed:
		return "失败"
	case app.StoreTaskCanceled:
		return "已取消"
	}
	return status
}

func statusColor(status string) s.Color {
	switch status {
	case app.StoreTaskRunning:
		return s.Palette.Accent
	case app.StoreTaskPartial, app.StoreTaskFailed:
		return s.Palette.Danger
	case app.StoreTaskSucceeded:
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

func itemStateLabel(state string) string {
	switch state {
	case app.StoreItemSucceeded:
		return "已入库"
	case app.StoreItemFailed:
		return "失败"
	case app.StoreItemRunning:
		return "处理中"
	case app.StoreItemSkipped:
		return "已跳过"
	case app.StoreItemCanceled:
		return "已取消"
	}
	return "等待中"
}

func itemStateColor(state string) s.Color {
	switch state {
	case app.StoreItemSucceeded:
		return s.Palette.Success
	case app.StoreItemFailed:
		return s.Palette.Danger
	case app.StoreItemRunning:
		return s.Palette.Accent
	}
	return s.Palette.TextMuted
}

func taskCanHide(status string) bool {
	return status == app.StoreTaskSucceeded || status == app.StoreTaskCanceled
}

func importSourceLabel(t app.ImportTask) string {
	if t.SourceKind == "agent" {
		return "Agent 创建"
	}
	return "手动创建"
}

func firstPath(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

func shortPath(path string) string {
	if path == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return filepath.Join("~", rel)
		}
	}
	return path
}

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
