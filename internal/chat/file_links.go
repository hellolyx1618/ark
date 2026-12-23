package chat

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/hellolyx1618/ark/internal/uikit"
)

const generatedFileLinkPrefix = "ark-file:"

type generatedFileLink struct {
	text string
	id   string
}

type sourceEdit struct {
	start, end  int
	replacement string
}

// linkGeneratedFilePaths 把正文里出现的当前会话生成物路径换成 Markdown 链接。
// 只处理普通正文：代码块、行内代码和已有的链接保持原样；链接目标用文件 ID，
// 这样点击时不需要把路径拼进 URL。
func linkGeneratedFilePaths(text string, files []*GeneratedFile) string {
	refs := generatedFileLinks(files)
	if len(refs) == 0 || text == "" {
		return text
	}
	present := false
	for _, ref := range refs {
		if strings.Contains(text, ref.text) {
			present = true
			break
		}
	}
	if !present {
		return text
	}

	doc := parser.Parse(text)
	source := doc.Source()
	var edits []sourceEdit
	for i := 0; i < doc.Len(); i++ {
		switch doc.Block(i).Kind {
		case parser.Paragraph, parser.Heading, parser.TableCell:
		default:
			continue
		}
		inlines := doc.Inlines(i)
		walkLinkableText(inlines, 0, len(inlines), func(inl parser.Inline) {
			if inl.Kind == parser.Code {
				if ref, ok := generatedFileLinkForCode(strings.TrimSpace(inl.Text), refs); ok {
					edits = append(edits, sourceEdit{
						start:       inl.Start,
						end:         inl.End,
						replacement: "[" + source[inl.Start:inl.End] + "](" + generatedFileLinkPrefix + ref.id + ")",
					})
				}
				return
			}
			segment := source[inl.Start:inl.End]
			for _, ref := range refs {
				for from := 0; ; {
					at := strings.Index(segment[from:], ref.text)
					if at < 0 {
						break
					}
					start := inl.Start + from + at
					end := start + len(ref.text)
					if pathEndsHere(source, start, end) {
						edits = append(edits, sourceEdit{
							start:       start,
							end:         end,
							replacement: markdownFileLink(ref.text, ref.id),
						})
					}
					from += at + len(ref.text)
				}
			}
		})
	}
	if len(edits) == 0 {
		return text
	}
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].start != edits[j].start {
			return edits[i].start < edits[j].start
		}
		return edits[i].end > edits[j].end
	})

	var out strings.Builder
	out.Grow(len(text) + len(edits)*24)
	last := 0
	for _, edit := range edits {
		if edit.start < last {
			continue
		}
		out.WriteString(text[last:edit.start])
		out.WriteString(edit.replacement)
		last = edit.end
	}
	out.WriteString(text[last:])
	return out.String()
}

// walkLinkableText 只访问段落里未被链接、图片、HTML、数学等包住的文本和
// 行内代码；围栏代码块不会进入这里。
func walkLinkableText(inlines []parser.Inline, start, end int, visit func(parser.Inline)) {
	for i := start; i < end; {
		inl := inlines[i]
		switch inl.Kind {
		case parser.Text, parser.Code:
			visit(inl)
		case parser.Emphasis, parser.Strong, parser.Strikethrough:
			walkLinkableText(inlines, i+1, inl.Next, visit)
		}
		i = inl.Next
	}
}

func generatedFileLinks(files []*GeneratedFile) []generatedFileLink {
	seen := make(map[string]bool)
	var refs []generatedFileLink
	add := func(text, id string) {
		if text == "" || id == "" || seen[text] {
			return
		}
		seen[text] = true
		refs = append(refs, generatedFileLink{text: text, id: id})
	}
	for _, f := range files {
		if f == nil || f.ID == "" || strings.TrimSpace(f.Path) == "" {
			continue
		}
		add(f.Path, f.ID)
		if clean := filepath.Clean(f.Path); clean != f.Path {
			add(clean, f.ID)
		}
		if short := uikit.ShortPath(f.Path); short != f.Path && short != "" {
			add(short, f.ID)
		}
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if len(refs[i].text) != len(refs[j].text) {
			return len(refs[i].text) > len(refs[j].text)
		}
		return refs[i].text < refs[j].text
	})
	return refs
}

func generatedFileLinkForCode(code string, refs []generatedFileLink) (generatedFileLink, bool) {
	for _, ref := range refs {
		if ref.text == code {
			return ref, true
		}
	}
	return generatedFileLink{}, false
}

func markdownFileLink(label, id string) string {
	return "[" + escapeMarkdownLinkText(label) + "](" + generatedFileLinkPrefix + id + ")"
}

func escapeMarkdownLinkText(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '`', '*', '[', ']', '<', '>', '|', '$':
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

// pathEndsHere 避免把更长的路径或文件名的一部分当成完整生成物路径。
func pathEndsHere(source string, start, end int) bool {
	if start > 0 && isPathByte(source[start-1]) {
		return false
	}
	if end >= len(source) {
		return true
	}
	// 路径后面可以直接跟英文句号；".bak" 这类更长的文件名不能误判。
	if source[end] == '.' {
		return end+1 >= len(source) || !isPathByte(source[end+1])
	}
	return !isPathByte(source[end])
}

func isPathByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	case b == '_', b == '-', b == '.', b == '/', b == '\\', b == '~', b == '%':
		return true
	}
	return false
}

// followLink 处理所有 Markdown 链接。生成物链接在右侧栏打开；普通网页和
// 邮件链接保持原来的外部打开行为。
func (m *Model) followLink(dest string) {
	if id, ok := strings.CutPrefix(dest, generatedFileLinkPrefix); ok {
		m.openGeneratedFile(id)
		return
	}
	if path, ok := linkFilePath(dest); ok {
		m.openGeneratedFileByPath(path)
		return
	}
	if strings.HasPrefix(dest, "www.") {
		ui.Current().OpenURL("https://" + dest)
		return
	}
	if ui.SafeToOpen(dest) {
		ui.Current().OpenURL(dest)
	}
}

// linkPreview 给生成物链接提供更具体的悬浮提示，避免显示内部 ark-file 地址。
// 普通链接返回 nil，保留 Markdown 默认的标题/地址提示。
func (m *Model) linkPreview(dest string) func(tip ui.Element) {
	var path string
	if id, ok := strings.CutPrefix(dest, generatedFileLinkPrefix); ok {
		if f := m.generatedFileByID(id); f != nil {
			path = f.Path
		}
	} else if p, ok := linkFilePath(dest); ok {
		if f := m.generatedFileByPath(p); f != nil {
			path = f.Path
		} else {
			return nil
		}
	} else {
		return nil
	}
	return func(tip ui.Element) {
		tip.Style(s.Padding(8))
		if path != "" {
			ui.Text(path).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
		ui.Text("在右侧生成物栏打开").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	}
}

func linkFilePath(dest string) (string, bool) {
	if strings.HasPrefix(dest, "file://") {
		u, err := url.Parse(dest)
		if err != nil || u.Path == "" {
			return "", false
		}
		// URL.Parse 已经把路径解码到 Path 里，不能再解一次。
		return u.Path, true
	}
	if !strings.HasPrefix(dest, "/") && !strings.HasPrefix(dest, "~/") &&
		!strings.HasPrefix(dest, "./") && !strings.HasPrefix(dest, "../") {
		return "", false
	}
	path, err := url.PathUnescape(dest)
	if err != nil {
		// 未转义的 % 也可能是文件名的字面字符。
		return dest, true
	}
	return path, true
}

func (m *Model) openGeneratedFile(id string) bool {
	if f := m.generatedFileByID(id); f != nil {
		m.selectGeneratedFile(f)
		return true
	}
	return false
}

func (m *Model) openGeneratedFileByPath(path string) bool {
	if f := m.generatedFileByPath(path); f != nil {
		m.selectGeneratedFile(f)
		return true
	}
	return false
}

// openFileFromActivity 在右侧栏打开工具行里的文件。侧栏页签来自当前会话的
// 生成物索引；人设、记忆等不在索引里的文件点击时不作操作，也不提示。
func (m *Model) openFileFromActivity(path string) {
	if path == "" {
		return
	}
	m.openGeneratedFileByPath(path)
}

func (m *Model) generatedFileByID(id string) *GeneratedFile {
	if m == nil || m.activeFiles == nil || id == "" {
		return nil
	}
	for _, f := range m.activeFiles.Peek() {
		if f != nil && f.ID == id {
			return f
		}
	}
	return nil
}

func (m *Model) generatedFileByPath(path string) *GeneratedFile {
	if m == nil || m.activeFiles == nil {
		return nil
	}
	target := generatedFilePath(path)
	if target == "" {
		return nil
	}
	for _, f := range m.activeFiles.Peek() {
		if f == nil || f.Path == "" {
			continue
		}
		if generatedFilePath(f.Path) == target {
			return f
		}
	}
	return nil
}

func (m *Model) selectGeneratedFile(f *GeneratedFile) {
	if f == nil {
		return
	}
	m.reopenFileSidebarTab(f.ID)
	m.fileSelectedID.Set(f.ID)
	m.openSidebar(sidebarTabFiles)
}

func generatedFilePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, path[2:])
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return filepath.Clean(path)
}
