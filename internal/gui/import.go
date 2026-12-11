package gui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	subtleBtn   = s.Of(s.Padding(s.Pad(5, 10)), s.Radius(8), s.Background(s.Palette.Surface))
	taskCardSel = s.Of(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
	taskCardOff = s.Of(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
)

func importPage(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("导入").Style(s.FontSize(15), s.FontWeight(s.Semibold))
				ui.Text("每个导入都是可追踪的任务；Agent 与手动导入共用同一套任务、进度和失败重试。").
					Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.ScrollView().Style(s.Padding(s.Pad(16, 20))).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1080), s.Margin(s.Pad(0, s.AutoMargin)), s.Gap(12)).Children(func() {
				newTaskSection(sh)
				ui.Show(func() bool { return sh.ImportError.Get() != "" }, func() {
					notice(func() string { return sh.ImportError.Get() }, s.Palette.Danger)
				})
				taskLayout(sh)
				localModels(sh)
			})
		})
	})
}

func newTaskSection(sh *Shell) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 14)), s.Radius(10), s.Background(s.Palette.Surface), s.Gap(8)).Children(func() {
		ui.Text("新建导入任务").Style(s.FontWeight(s.Semibold))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.MenuButton("＋ 选择", func(m *ui.Menu) {
				m.Item("照片（可多选）").OnClick(sh.pickPhotos)
				m.Item("文件夹（可多选）").OnClick(sh.pickFolders)
			}).Key("pick-menu").Style(addBtn).
				Disabled(func() bool { return sh.Svc == nil || sh.picking })
			ui.Text("照片和文件夹可以一起加入同一任务；任务串行执行，排队任务会在当前任务结束后自动开始。").
				Style(s.TextColor(s.Palette.TextMuted), s.LineHeight(1.5))
		})
		ui.Show(func() bool { return len(sh.SelectedPaths.Get()) == 0 }, func() {
			ui.Text("还没有选择照片或文件夹。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}, func() {
			ui.For(sh.SelectedPaths, func(path string) string { return path }, func(path string) {
				ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(7, 9)), s.Radius(8), s.Background(s.Palette.Background), s.Gap(7)).Children(func() {
					ui.Text(selectedPathIcon(path))
					ui.Text(filepath.Base(path)).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					ui.Text(shortPath(path)).Style(s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					ui.Button("移除").Key("remove-picked-" + path).Style(subtleBtn).OnClick(func() {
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
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Spacer().Style(s.Grow(1))
			ui.PrimaryButton("创建任务").Key("create-task").Style(primaryBtn).
				Disabled(func() bool { return len(sh.SelectedPaths.Get()) == 0 }).
				DimDisabled(false).OnClick(sh.createImportTask)
		})
	})
}

func taskLayout(sh *Shell) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Width(268), s.NoShrink(true), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Gap(4)).Children(func() {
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
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(12, 14)), s.Radius(10),
			s.Background(s.Palette.Surface), s.MinHeight(260)).Children(func() {
			ui.Show(func() bool { return sh.activeTask() != nil }, func() {
				taskDetail(sh)
			}, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					ui.Text("还没有导入任务").Style(s.FontSize(16), s.FontWeight(s.Medium))
					ui.Text("选择照片或文件夹并创建任务后，进度和失败原因会显示在这里。").
						Style(s.TextColor(s.Palette.TextMuted))
				})
			})
		})
	})
}

func tabButton(sh *Shell, id, label string) {
	on := func() bool { return sh.ImportTab.Get() == id }
	ui.ButtonBase().Label(label).Key("task-tab-"+id).Style(s.Padding(s.Pad(5, 10)), s.Radius(8), s.Grow(1),
		s.Background(func() s.Color {
			if on() {
				return s.Palette.Accent
			}
			return s.Palette.Background
		}), s.TextColor(func() s.Color {
			if on() {
				return s.Palette.Background
			}
			return s.Palette.Text
		})).Children(func() {
		ui.Text(label)
		ui.Text(func() string { return strconv.Itoa(sh.tabCount(id)) })
	}).OnClick(func() { sh.ImportTab.Set(id) })
}

func taskCard(sh *Shell, t app.ImportTask) {
	ui.ButtonBase().Label(t.Title).Key("task-"+t.ID).Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Radius(8),
		s.Justify(s.Start), s.Gap(6), s.Dynamic(func() s.Attr {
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
			ui.Text(t.Title).Style(s.SingleLine(true), s.FontWeight(s.Medium))
			ui.Text(func() string { return importSourceLabel(t) + " · " + shortPath(firstPath(t.Paths)) }).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Box().Label("task-progress-track-"+t.ID).
					Style(s.Grow(1), s.Height(4), s.Radius(999), s.Background(s.Palette.Border)).Children(func() {
					ui.Box().Label("task-progress-fill-"+t.ID).
						Style(s.Width(func() s.Length { return s.Percent(float32(t.Percent() * 100)) }), s.Height(4), s.Radius(999), s.Background(s.Palette.Accent))
				})
				ui.Text(func() string { return strconv.Itoa(t.Done) + "/" + strconv.Itoa(t.Total) }).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Text(func() string { return statusLabel(t.Status) }).
			Style(s.FontSize(11), s.TextColor(func() s.Color { return statusColor(t.Status) }))
	}).OnClick(func() { sh.selectTask(t.ID) })
}

func taskDetail(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				t := sh.activeTask()
				if t == nil {
					return ""
				}
				return statusLabel(t.Status)
			}).Style(s.FontSize(12), s.TextColor(func() s.Color {
				t := sh.activeTask()
				if t == nil {
					return s.Palette.TextMuted
				}
				return statusColor(t.Status)
			}))
			ui.Text(func() string {
				t := sh.activeTask()
				if t == nil {
					return ""
				}
				return t.Title
			}).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			ui.Text(func() string {
				t := sh.activeTask()
				if t == nil {
					return ""
				}
				return "#" + t.ID
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})
		ui.Text(func() string {
			t := sh.activeTask()
			if t == nil {
				return ""
			}
			return strings.Join(t.Paths, " · ") + " · " + importSourceLabel(*t) + " · " + taskAge(*t)
		}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.5))
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && t.SourceKind == "agent"
		}, func() {
			ui.Row().Style(s.Gap(8), s.Padding(s.Pad(8, 10)), s.Radius(8), s.Background(s.Palette.Background)).Children(func() {
				ui.Text("🤖 Agent 创建").Style(s.FontWeight(s.Medium))
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return ""
					}
					return t.SourceRef
				}).Style(s.Grow(1), s.MinWidth(0), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Button("查看来源").Key("task-view-source").Style(subtleBtn).OnClick(sh.viewTaskSource)
			})
		})
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text("导入进度").Style(s.FontWeight(s.Medium))
				ui.Spacer().Style(s.Grow(1))
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return "0%"
					}
					return strconv.Itoa(int(t.Percent()*100)) + "%"
				}).Style(s.FontWeight(s.Semibold))
			})
			ui.ProgressBar(func() float64 {
				t := sh.activeTask()
				if t == nil {
					return 0
				}
				return t.Percent()
			}).Label("任务导入进度")
			ui.Text(func() string {
				t := sh.activeTask()
				if t == nil || t.CurrentPath == "" {
					return ""
				}
				return "正在处理 " + filepath.Base(t.CurrentPath) + " · " + strconv.Itoa(t.Done) + "/" + strconv.Itoa(t.Total)
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			stat := func(label string, value func() string) {
				ui.Column().Style(s.Grow(1), s.Padding(s.Pad(8, 10)), s.Radius(8), s.Background(s.Palette.Background), s.Gap(2)).Children(func() {
					ui.Text(label).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					ui.Text(value).Style(s.FontWeight(s.Medium))
				})
			}
			stat("文件总数", func() string { return sh.taskStat("total") })
			stat("已处理", func() string { return sh.taskStat("done") })
			stat("已入库", func() string { return sh.taskStat("success") })
			stat("失败 / 跳过", func() string { return sh.taskStat("failed") + " / " + sh.taskStat("skipped") })
		})
		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				if sh.ImportShowAll.Get() {
					return "文件明细 · 全部"
				}
				return "文件明细 · 最近 4 项"
			}).Style(s.FontWeight(s.Medium))
			ui.Spacer().Style(s.Grow(1))
			ui.Button(func() string {
				if sh.ImportShowAll.Get() {
					return "收起"
				}
				return "查看全部"
			}).Key("task-view-all").Style(subtleBtn).OnClick(func() {
				sh.ImportShowAll.Set(!sh.ImportShowAll.Get())
			})
		})
		ui.For(sh.VisibleImportItems, func(it app.ImportTaskItem) int64 { return it.ID }, func(it app.ImportTaskItem) {
			taskFileRow(it)
		})
		ui.Show(func() bool { return len(sh.VisibleImportItems.Get()) == 0 }, func() {
			ui.Text("还没有文件明细。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(8, 2)))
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
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(6, 8)), s.Radius(8), s.Background(s.Palette.Background), s.Gap(8)).Children(func() {
		ui.Text(mark[it.State]).Style(s.Width(14), s.TextColor(func() s.Color {
			if it.State == app.StoreItemFailed {
				return s.Palette.Danger
			}
			return s.Palette.TextMuted
		}))
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(filepath.Base(it.Path)).Style(s.SingleLine(true))
			ui.Text(func() string {
				if it.Error == "" {
					return it.Stage
				}
				return friendly(it.Error, it.Path)
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Text(func() string { return itemStateLabel(it.State) }).
			Style(s.FontSize(11), s.TextColor(func() s.Color {
				if it.State == app.StoreItemFailed {
					return s.Palette.Danger
				}
				return s.Palette.TextMuted
			}))
	})
}

func taskActions(sh *Shell) {
	ui.Row().Style(s.Gap(8), s.Margin(s.Pad(6, 0, 0))).Children(func() {
		action := func(label, key string, fn func(context.Context, string) error) {
			ui.Button(label).Key(key).Style(subtleBtn).OnClick(func() {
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
			action("继续", "task-resume", func(ctx context.Context, id string) error { return sh.Svc.ResumeImportTask(ctx, id) })
			action("取消任务", "task-cancel-paused", func(ctx context.Context, id string) error { return sh.Svc.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && t.Status == app.StoreTaskQueued
		}, func() {
			action("立即开始", "task-start", func(ctx context.Context, id string) error { return sh.Svc.StartImportTask(ctx, id) })
			action("取消任务", "task-cancel-queued", func(ctx context.Context, id string) error { return sh.Svc.CancelImportTask(ctx, id) })
		})
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && (t.Status == app.StoreTaskPartial || t.Status == app.StoreTaskFailed)
		}, func() {
			ui.ButtonBase().Label("重试失败项").Key("task-retry-failed").Style(subtleBtn).Children(func() {
				ui.Text(func() string {
					t := sh.activeTask()
					if t == nil {
						return "重试"
					}
					return "重试 " + strconv.Itoa(t.Failed) + " 项"
				})
			}).OnClick(func() {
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
		ui.Show(func() bool {
			t := sh.activeTask()
			return t != nil && (t.Status == app.StoreTaskSucceeded || t.Status == app.StoreTaskCanceled)
		}, func() {
			action("从列表移除", "task-hide", func(ctx context.Context, id string) error { return sh.Svc.HideImportTask(ctx, id) })
		})
	})
}

func localModels(sh *Shell) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 14)), s.Radius(10), s.Background(s.Palette.Surface), s.Gap(8)).Children(func() {
		ui.Text("本地模型").Style(s.FontWeight(s.Semibold))
		ui.Row().Children(func() {
			ui.Text("照片描述 · Qwen3-VL-4B-Instruct-4bit").Style(s.Grow(1))
			ui.Text("已就绪").Style(s.TextColor(s.Palette.Success))
		})
		ui.Row().Children(func() {
			ui.Text("视频转写 · Qwen3-ASR-1.7B").Style(s.Grow(1))
			ui.Text("未下载").Style(s.TextColor(s.Palette.Warning))
			ui.Button("去设置").Key("models-settings").Style(subtleBtn).OnClick(func() { sh.Page.Set("settings") })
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
	sh.Conv.Set(strings.SplitN(t.SourceRef, ":", 2)[0])
	sh.Page.Set("chat")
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

func taskAge(t app.ImportTask) string {
	if t.CreatedAt.IsZero() {
		return ""
	}
	d := time.Since(t.CreatedAt)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " 分钟前"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " 小时前"
	default:
		return t.CreatedAt.Format("01-02 15:04")
	}
}

func friendly(message, path string) string {
	for _, prefix := range []string{"ark/pipeline: ", "ark/sidecar: ", "ark/store: ", "ark: "} {
		message = strings.ReplaceAll(message, prefix, "")
	}
	message = strings.ReplaceAll(message, "加工照片 "+path+"：", "")
	return strings.TrimSpace(strings.ReplaceAll(message, "本地服务拒绝了请求：", ""))
}
