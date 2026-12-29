package chat

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/uikit"
)

const generatedFileLinkPrefix = "ark-file:"

// linkedFileIDPrefix 标出从正文文件路径按需打开的 GeneratedFile：它是
// 工作区里已有的真实文件，但没有 agent_session_files 索引行。
const linkedFileIDPrefix = "linked-file:"

type generatedFileLink struct {
	text string
	id   string
}

type sourceEdit struct {
	start, end  int
	replacement string
}

// linkGeneratedFilePaths 把正文里的文件路径换成 Markdown 链接。两类路径会
// 被处理：当前会话的生成物（链接到文件 ID，文件还会在生成物索引里），以及
// 当前 Agent 工作区内已经存在的普通文件（例如 run_command 创建的文件）。
// 链接文字只显示文件名；悬浮时由 linkPreview 显示完整路径。
//
// 只处理普通正文与行内代码：围栏代码块和已有的链接保持原样。
func linkGeneratedFilePaths(text string, files []*GeneratedFile, workspaceDir string) string {
	refs := generatedFileLinks(files)
	if text == "" || (len(refs) == 0 && strings.TrimSpace(workspaceDir) == "") {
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
				code := strings.TrimSpace(inl.Text)
				if ref, ok := generatedFileLinkForCode(code, refs); ok {
					edits = append(edits, sourceEdit{
						start:       inl.Start,
						end:         inl.End,
						replacement: markdownCodeFileLink(displayFileName(ref.text), generatedFileLinkPrefix+ref.id),
					})
					return
				}
				if path, ok := existingWorkspaceFile(code, workspaceDir); ok {
					edits = append(edits, sourceEdit{
						start:       inl.Start,
						end:         inl.End,
						replacement: markdownCodeFileLink(displayFileName(path), filePathHref(path)),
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
							replacement: markdownFileLink(displayFileName(ref.text), generatedFileLinkPrefix+ref.id),
						})
					}
					from += at + len(ref.text)
				}
			}
			for _, candidate := range workspacePathCandidates(segment, workspaceDir) {
				edits = append(edits, sourceEdit{
					start:       inl.Start + candidate.start,
					end:         inl.Start + candidate.end,
					replacement: markdownFileLink(candidate.name, filePathHref(candidate.path)),
				})
			}
		})
	}
	if len(edits) == 0 {
		return text
	}
	sort.SliceStable(edits, func(i, j int) bool {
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

// displayFileName 是正文链接的显示文字：只显示文件名，不把整段工作目录
// 铺在回答里。完整路径仍可从悬浮提示和复制到路径的结果中拿到。
func displayFileName(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	name := filepath.Base(clean)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return path
	}
	return name
}

// markdownCodeFileLink 保留原文行内代码的样式，把代码里的整段路径缩成
// 文件名；文件名本身含反引号等会破坏代码跨度的字符时退回普通链接。
func markdownCodeFileLink(name, dest string) string {
	if strings.ContainsAny(name, "`|\r\n") {
		return markdownFileLink(name, dest)
	}
	return "[`" + name + "`](" + dest + ")"
}

// filePathHref 把本地路径转成 Markdown 可安全承载的地址，空格、中文、
// 括号和百分号都会被转义；followLink 再用 linkFilePath 解回来。
func filePathHref(path string) string {
	return (&url.URL{Path: filepath.ToSlash(path)}).String()
}

type workspacePathCandidate struct {
	start, end int
	path       string
	name       string
}

// workspacePathCandidates 在普通正文的一段里寻找绝对路径或 ~/ 路径。
// 不把纯文件名当路径（它可能是普通文字）；候选路径必须以 / 或 ~/ 开头，
// 并且经 existingWorkspaceFile 确认是工作区内的真实普通文件才会留下。
func workspacePathCandidates(segment, workspaceDir string) []workspacePathCandidate {
	if strings.TrimSpace(workspaceDir) == "" {
		return nil
	}
	var out []workspacePathCandidate
	for i := 0; i < len(segment); {
		start := i
		home := segment[i] == '~' && i+1 < len(segment) && segment[i+1] == '/'
		if segment[i] != '/' && !home {
			i++
			continue
		}
		if i > 0 && isPathByte(segment[i-1]) {
			i++
			continue
		}
		// https:// 这类 URL 的前缀不在正文里变成文件链接；它也不应是
		// 本机路径。后续斜杠会被上一字节的路径边界检查跳过。
		if segment[i] == '/' && i > 0 && segment[i-1] == ':' && i+1 < len(segment) && segment[i+1] == '/' {
			i++
			continue
		}
		end := i + 1
		if home {
			end = i + 2
		}
		for end < len(segment) {
			r, size := utf8.DecodeRuneInString(segment[end:])
			if unicode.IsSpace(r) || unicode.IsControl(r) || pathCandidateStop(r) {
				break
			}
			end += size
		}
		candidate := segment[start:end]
		matched := false
		for candidate != "" {
			if path, ok := existingWorkspaceFile(candidate, workspaceDir); ok {
				out = append(out, workspacePathCandidate{
					start: start,
					end:   start + len(candidate),
					path:  path,
					name:  displayFileName(path),
				})
				matched = true
				break
			}
			r, size := utf8.DecodeLastRuneInString(candidate)
			if !strings.ContainsRune(".,;:!?)]}…。，；：！？、）】》”’", r) {
				break
			}
			candidate = candidate[:len(candidate)-size]
		}
		if matched {
			i = end
		} else {
			i++
		}
	}
	return out
}

func pathCandidateStop(r rune) bool {
	switch r {
	case '`', '"', '\'', '<', '>', '|':
		return true
	}
	return false
}

// existingWorkspaceFile 确认 raw 是当前 Agent 工作区内已经存在的普通文件。
// 解析软链接后在真实路径上做边界检查，避免工作区里的软链接把点击引到外部。
func existingWorkspaceFile(raw, workspaceDir string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || (!strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "~/")) {
		return "", false
	}
	root := strings.TrimSpace(workspaceDir)
	if root == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", false
	}
	path := generatedFilePath(raw)
	if path == "" {
		return "", false
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(realPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return path, true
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

func markdownFileLink(label, dest string) string {
	return "[" + escapeMarkdownLinkText(label) + "](" + dest + ")"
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
// 邮件链接保持原来的外部打开行为。按迁移约定每条路径都返回 true，
// 未识别的链接仍由这里忽略，不交回 Markdown 视图默认处理。
func (m *Model) followLink(dest string) bool {
	if id, ok := strings.CutPrefix(dest, generatedFileLinkPrefix); ok {
		m.openGeneratedFile(id)
		return true
	}
	if path, ok := linkFilePath(dest); ok {
		if !m.openGeneratedFileByPath(path) {
			m.openLinkedFilePath(path)
		}
		return true
	}
	if strings.HasPrefix(dest, "www.") {
		ui.Current().OpenURL("https://" + dest)
		return true
	}
	if ui.SafeToOpen(dest) {
		ui.Current().OpenURL(dest)
	}
	return true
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
		} else if resolved, ok := existingWorkspaceFile(p, m.paths.WorkspaceDir); ok {
			path = resolved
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
		ui.Text("在右侧打开交付文件").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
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

// openLinkedFilePath 打开正文里指向工作区已有文件的链接。与生成物索引里的
// 文件不同，这里的文件可能由 run_command 等命令创建、没有 agent_session_files
// 行；点击时按需构造一个临时 GeneratedFile 放进当前会话的页签，不扫描目录、
// 也不把用户文件写进索引。
func (m *Model) openLinkedFilePath(path string) bool {
	if m == nil {
		return false
	}
	resolved, ok := existingWorkspaceFile(path, m.paths.WorkspaceDir)
	if !ok {
		return false
	}
	if f := m.generatedFileByPath(resolved); f != nil {
		m.selectGeneratedFile(f)
		return true
	}
	s := m.Current()
	if s == nil {
		return false
	}
	f := newLinkedFile(resolved)
	if f == nil {
		return false
	}
	s.Files.Set(append(append([]*GeneratedFile{}, s.Files.Peek()...), f))
	m.selectGeneratedFile(f)
	return true
}

// newLinkedFile 按磁盘上的真实文件构造侧栏页签数据。文本文件在 1MB 预览
// 上限内直接读入内容；更大的文件或图片仍按文件类型走原有的预览路径。
func newLinkedFile(path string) *GeneratedFile {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	mimeType := service.FileMimeType(path)
	f := NewGeneratedFile(linkedFileIDPrefix+path, path, filepath.Base(path), mimeType, info.Size(), false)
	if isTextFileMime(mimeType) && info.Size() <= maxFilePreviewBytes {
		data, err := os.ReadFile(path)
		if err != nil {
			f.Status.Set(FileFailed)
			return f
		}
		f.Content.Set(string(data))
	}
	return f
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
	// 侧栏展开会压缩中间栏宽度，让 HoldPlace 保持当前滚动位置，
	// 避免对话列表跟着 FollowEnd 滚到底部、把刚点的链接拽走。
	m.feed.holdPlace()
	m.openSidebar(sidebarTabFiles)
	// 文件链接不是可聚焦元素，点击后 MyGo 会清掉焦点，输入框容易重新接住
	// 键盘焦点。把焦点绑回最近聚焦的回答正文，侧栏重建后也会留在原地。
	m.restoreBodyFocus()
}

// restoreBodyFocus 将键盘焦点留在回答正文，避免打开文件后跳到输入框。
// 侧栏展开会重建主面板，可能让旧正文元素失效，因此既用待恢复轮次让新挂载的
// 正文自动接住焦点，也在下一帧尝试聚焦已经挂好的正文。
func (m *Model) restoreBodyFocus() {
	turn := m.focusedTurn
	if turn == nil {
		if s := m.Current(); s != nil {
			turns := s.Turns.Peek()
			for i := len(turns) - 1; i >= 0; i-- {
				if t := turns[i]; t != nil && strings.TrimSpace(t.Final.Peek()) != "" {
					turn = t
					break
				}
			}
		}
	}
	if turn == nil {
		return
	}
	m.pendingRestoreFocus = turn
	c := ui.Current()
	c.Post(func() {
		if m.pendingRestoreFocus != turn {
			return // 新挂载的正文已经接住焦点
		}
		if el, ok := m.turnBodies[turn]; ok && el.Valid() {
			m.pendingRestoreFocus = nil
			el.Focus(ui.FocusOptions{NoRing: true, PreventScroll: true})
		}
	})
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
