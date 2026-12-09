package gui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/app"
)

// ---------- 导入页 ----------

// pickPhotos 弹出系统的文件选择框，让用户挑出要导入的照片；取消时返回空切片。
func pickPhotos() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "添加照片",
		Message:     "选择要加入记忆库的照片",
		ButtonLabel: "添加",
		Multiple:    true,
		// 交给系统判断哪些算图片：这样 iPhone 的 HEIC 等格式也能被选中。
		Filters: []mygo.FileFilter{{Name: "图片", MIMETypes: []string{"image/*"}}},
	})
}

var addBtn = s.Of(s.Padding(s.Pad(5, 12)), s.Radius(8))

func importPage(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Gap(8)).Children(func() {
			ui.Text("导入").Style(s.FontSize(14), s.FontWeight(s.Semibold))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("添加照片…").Key("add-photos").Style(addBtn).
				// 没有接入服务，或已有一批在处理时，按钮变灰。
				Disabled(func() bool { return sh.Svc == nil || sh.Importing.Get() }).OnClick(sh.addPhotos)
		})
		ui.ScrollView().Style(s.Padding(s.Pad(20, 24))).Children(func() {
			importBody(sh)
		})
	})
}

// importBody 是导入页的内容。会随状态变化的部分都放在 ui.Show 的分支或函数里，
// 这样相关信号变化时它们才会重新生成或重新计算。
func importBody(sh *Shell) {
	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Margin(s.Pad(0, s.AutoMargin)), s.Gap(10)).Children(func() {
		// 顶部提示：导入出了问题时优先说明问题；否则在本地服务没有运行时提醒用户。
		ui.Show(func() bool { return sh.ImportError.Get() != "" }, func() {
			notice(func() string { return "没有完成：" + sh.ImportError.Get() }, s.Palette.Danger)
		}, func() {
			ui.Show(func() bool { return !sh.Sidecar.Get() }, func() {
				notice("本地模型服务没有运行，现在不能导入照片。请先在终端启动它，启动方法见 README。", s.Palette.Warning)
			})
		})
		ui.Text(func() string { return "记忆库共 " + strconv.FormatInt(sh.Memories.Get(), 10) + " 条记忆" }).
			Style(s.TextColor(s.Palette.TextMuted))

		ui.Show(func() bool { return len(sh.Imports.Get()) == 0 }, func() {
			ui.Text("还没有导入照片").Style(s.FontSize(16), s.FontWeight(s.Medium), s.Margin(s.Pad(12, 0, 0)))
			ui.Text("点击右上角的“添加照片…”，选中的照片会逐张生成画面描述，并加入记忆库。之后就可以在对话里按内容找到它们。").
				Style(s.TextColor(s.Palette.TextMuted), s.LineHeight(1.6))
		})

		ui.Show(sh.Importing, func() {
			ui.Text(sh.progressText).Style(s.TextColor(s.Palette.TextMuted))
			ui.ProgressBar(func() float64 {
				done, total := sh.progress()
				return float64(done) / float64(total)
			}).Label("导入进度")
		}, func() {
			// 一批处理完后给出小结；列表为空时没有可小结的内容。
			ui.Show(func() bool { return sh.summary() != "" }, func() {
				ui.Text(sh.summary).Style(s.TextColor(s.Palette.TextMuted))
			})
		})

		ui.For(sh.Imports, func(it ImportItem) int { return it.ID }, func(it ImportItem) { importRow(sh, it) })

		// 没有处理完的照片（失败的，或因故没轮到的）可以整批重试。
		ui.Show(func() bool { return sh.retryable() }, func() {
			ui.Button("重试没有完成的").Key("retry-import").Style(addBtn).
				OnClick(func() { sh.startImport(sh.unfinished()) })
		})
	})
}

// notice 是页面顶部的一条提示。
func notice[V ui.StringValue](text V, color s.Color) {
	ui.Text(text).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(8), s.Background(s.Palette.Surface),
		s.TextColor(color), s.LineHeight(1.5))
}

// progressText 是导入进行时的进度文字，如"正在处理 1 / 3：IMG_2042.jpg"。
func (sh *Shell) progressText() string {
	done, total := sh.progress()
	text := "正在处理 " + itoa(done) + " / " + itoa(total)
	if it, ok := sh.current(); ok {
		text += "：" + filepath.Base(it.Path)
	}
	return text
}

func importRow(sh *Shell, it ImportItem) {
	// For 的每一行本身不是响应式的：信号要在文本、颜色的函数里读取，变化时才会重新计算。
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12)), s.Radius(8), s.Background(s.Palette.Surface), s.Gap(3)).Children(func() {
		ui.Text(filepath.Base(it.Path)).Style(s.FontWeight(s.Medium), s.SingleLine(true))
		ui.Text(func() string { detail, _ := sh.itemDetail(it); return detail }).
			Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(func() s.Color { _, c := sh.itemDetail(it); return c }))
	})
}

// itemDetail 是一行照片下方的说明文字及其颜色：正在处理、等待、入库的描述，或失败的原因。
func (sh *Shell) itemDetail(it ImportItem) (string, s.Color) {
	cur, running := sh.current()
	detail, color := "", s.Palette.TextMuted
	switch {
	case running && cur.ID == it.ID:
		detail = "正在处理……"
	case it.State == importQueued:
		detail = "等待处理"
	case it.State == app.ImportDone:
		detail, color = it.Detail, s.Palette.Text
	case it.State == app.ImportSkipped:
		detail = "之前已经导入过，这次跳过"
	default:
		detail, color = "导入失败："+it.Detail, s.Palette.Danger
	}
	return detail, color
}

// ---------- 导入的过程 ----------

// statusText 是侧栏底部状态点旁的文字。
func (sh *Shell) statusText() string {
	switch {
	case sh.Importing.Get():
		done, total := sh.progress()
		return "处理中 " + itoa(done) + " / " + itoa(total)
	case sh.Sidecar.Get():
		return "已就绪"
	}
	return "本地服务未启动"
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
		// 信号属于主线程：协程里只能通过 Post 把改动送回去。
		c.Post(func() {
			sh.checking = false
			sh.Sidecar.Set(ready)
		})
	}()
}

// addPhotos 弹出文件选择框，把选中的照片交给 startImport。
func (sh *Shell) addPhotos() {
	if sh.Svc == nil || sh.Importing.Peek() || sh.picking {
		return
	}
	sh.picking = true
	c := ui.Current()
	go func() {
		paths, err := sh.PickPhotos()
		c.Post(func() {
			sh.picking = false
			switch {
			case err != nil:
				sh.ImportError.Set("没能打开文件选择框（" + err.Error() + "）")
			case len(paths) > 0:
				sh.startImport(paths)
			}
		})
	}()
}

// startImport 开始处理一批照片。列表里已有的照片（例如重试失败项）恢复为等待处理，
// 新的照片追加到列表末尾；同一批里重复的路径只处理一次。
//
// 必须在主线程调用。
func (sh *Shell) startImport(paths []string) {
	if sh.Importing.Peek() {
		return
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(paths))
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			unique = append(unique, p)
		}
	}
	items := slices.Clone(sh.Imports.Peek())
	for i := range items {
		if seen[items[i].Path] {
			items[i].State, items[i].Detail = importQueued, ""
			delete(seen, items[i].Path)
		}
	}
	sh.batch = map[int]bool{}
	for _, p := range unique {
		if !seen[p] {
			continue
		}
		items = append(items, ImportItem{ID: sh.nextImport, Path: p, State: importQueued})
		sh.nextImport++
		delete(seen, p)
	}
	for _, it := range items {
		if it.State == importQueued {
			sh.batch[it.ID] = true
		}
	}
	if len(sh.batch) == 0 {
		return
	}
	sh.Imports.Set(items)
	sh.ImportError.Set("")
	sh.Importing.Set(true)

	c := ui.Current()
	go func() {
		// 报告来自协程；每个文件的结果各投递一次，界面在下一帧之前统一更新。
		err := sh.Svc.ImportPaths(context.Background(), unique, func(p app.ImportProgressPayload) {
			c.Post(func() { sh.applyImport(p) })
		})
		c.Post(func() {
			switch {
			case err == nil:
				sh.ImportError.Set("")
			case errors.Is(err, app.ErrSidecarUnavailable):
				sh.ImportError.Set("本地模型服务中途停止了，这一批剩下的照片没有处理。启动它之后可以重试。")
			default:
				sh.ImportError.Set(err.Error())
			}
			sh.Importing.Set(false)
			sh.Memories.Set(sh.Svc.MemoryCount())
			sh.refreshMemories()
			sh.checkSidecar()
		})
	}()
}

// applyImport 记录一个文件的处理结果。
func (sh *Shell) applyImport(p app.ImportProgressPayload) {
	sh.Imports.Update(func(items []ImportItem) []ImportItem {
		out := slices.Clone(items)
		for i := range out {
			if out[i].Path != p.Path {
				continue
			}
			out[i].State = p.State
			switch p.State {
			case app.ImportDone:
				out[i].Detail = p.Caption
			case app.ImportFailed:
				out[i].Detail = friendly(p.Error, p.Path)
			default:
				out[i].Detail = ""
			}
		}
		return out
	})
}

// current 返回这一批里正在处理的照片：处理是逐个进行的，就是第一个还在等待的那张。
func (sh *Shell) current() (ImportItem, bool) {
	if !sh.Importing.Get() {
		return ImportItem{}, false
	}
	for _, it := range sh.Imports.Get() {
		if sh.batch[it.ID] && it.State == importQueued {
			return it, true
		}
	}
	return ImportItem{}, false
}

// progress 数出这一批里已经处理完的张数与总张数。
func (sh *Shell) progress() (done, total int) {
	for _, it := range sh.Imports.Get() {
		if !sh.batch[it.ID] {
			continue
		}
		total++
		if it.State != importQueued {
			done++
		}
	}
	return done, total
}

// unfinished 返回这一批里没有处理完的照片。
func (sh *Shell) unfinished() []string {
	var paths []string
	for _, it := range sh.Imports.Get() {
		if sh.batch[it.ID] && (it.State == importQueued || it.State == app.ImportFailed) {
			paths = append(paths, it.Path)
		}
	}
	return paths
}

// retryable 报告是否有可以重试的照片；导入进行中不显示重试按钮。
func (sh *Shell) retryable() bool {
	return !sh.Importing.Get() && len(sh.unfinished()) > 0
}

// summary 是一批照片处理完后的结果小结。
func (sh *Shell) summary() string {
	done, skipped, failed := 0, 0, 0
	for _, it := range sh.Imports.Get() {
		if !sh.batch[it.ID] {
			continue
		}
		switch it.State {
		case app.ImportDone:
			done++
		case app.ImportSkipped:
			skipped++
		default:
			failed++
		}
	}
	if done+skipped+failed == 0 {
		return ""
	}
	parts := []string{"已导入 " + itoa(done) + " 张"}
	if skipped > 0 {
		parts = append(parts, "跳过 "+itoa(skipped)+" 张")
	}
	if failed > 0 {
		parts = append(parts, "没有完成 "+itoa(failed)+" 张")
	}
	return strings.Join(parts, "，")
}

// friendly 把失败原因变成适合直接显示的文字：去掉包名前缀，以及与文件名重复的路径。
func friendly(message, path string) string {
	for _, prefix := range []string{"ark/pipeline: ", "ark/sidecar: ", "ark: "} {
		message = strings.ReplaceAll(message, prefix, "")
	}
	message = strings.ReplaceAll(message, "加工照片 "+path+"：", "")
	return strings.TrimSpace(strings.ReplaceAll(message, "本地服务拒绝了请求：", ""))
}
