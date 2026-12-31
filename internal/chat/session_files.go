package chat

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
)

// loadSessionFiles 从 agent_session_files 索引读取当前会话的生成物。索引不根据磁盘补入
// 用户自己创建的文件；磁盘只用于判断已登记文件当前是否存在。
func (m *Model) loadSessionFiles(s *Session) {
	if m == nil || m.conversations == nil || s == nil || s.ID == draftSessionID {
		return
	}
	seq := m.fileLoadSeq[s.ID] + 1
	m.fileLoadSeq[s.ID] = seq
	c := ui.Current()
	go func() {
		files, err := m.conversations.SessionFiles(context.Background(), s.ID)
		if err != nil {
			return
		}
		c.Post(func() {
			if m.sessionsByID[s.ID] != s || m.fileLoadSeq[s.ID] != seq {
				return
			}
			m.applySessionFiles(s, files)
		})
	}()
}

// applySessionFiles 把索引结果合并到会话模型，保留同一文件对象的信号和已加载内容。
func (m *Model) applySessionFiles(s *Session, files []domain.SessionFile) {
	if s == nil {
		return
	}
	existing := make(map[string]*GeneratedFile, len(s.Files.Peek()))
	for _, file := range s.Files.Peek() {
		if file != nil {
			existing[file.ID] = file
		}
	}
	next := make([]*GeneratedFile, 0, len(files))
	for _, row := range files {
		file := existing[row.ID]
		if file == nil {
			file = NewGeneratedFile(row.ID, row.Path, row.Name, row.MimeType, row.Size, row.Missing)
		} else {
			// 真实文件可能已被用户编辑；每次载入索引都重新读取文本预览，
			// 不把旧缓存当作当前文件内容。
			file.Content.Set("")
			file.revision++
			file.MimeType.Set(row.MimeType)
			file.Kind.Set(fileKindFromMime(row.MimeType))
			file.Size.Set(row.Size)
			if row.Missing {
				file.Status.Set(FileFailed)
			} else {
				file.Status.Set(FileComplete)
			}
		}
		next = append(next, file)
	}
	// 从正文文件链接按需打开的临时文件没有 agent_session_files 行；重新
	// 载入生成物索引时保留它们，避免点击后立刻被一次异步载入冲掉。
	indexedPaths := make(map[string]bool, len(next))
	for _, file := range next {
		if file != nil {
			indexedPaths[file.Path] = true
		}
	}
	for _, file := range s.Files.Peek() {
		if file == nil || !strings.HasPrefix(file.ID, linkedFileIDPrefix) || indexedPaths[file.Path] {
			continue
		}
		next = append(next, file)
		indexedPaths[file.Path] = true
	}
	s.Files.Set(next)
	m.loadPendingFileContent(s)
}

// loadPendingFileContent 为当前会话的文本生成物读取真实文件预览。图片交给
// thumbs.Cache；不通过文件系统扫描新增或补入生成物。
func (m *Model) loadPendingFileContent(s *Session) {
	if m == nil || s == nil {
		return
	}
	c := ui.Current()
	for _, file := range s.Files.Peek() {
		if file == nil || file.Status.Peek() != FileComplete ||
			!isTextFileMime(file.MimeType.Peek()) || file.Size.Peek() > maxFilePreviewBytes ||
			file.Content.Peek() != "" {
			continue
		}
		key := fmt.Sprintf("%s\x00%s\x00%d", s.ID, file.ID, file.revision)
		if m.fileContentAttempted[key] {
			continue
		}
		m.fileContentAttempted[key] = true
		file := file
		go func() {
			data, err := os.ReadFile(file.Path)
			c.Post(func() {
				if err != nil {
					file.Status.Set(FileFailed)
					return
				}
				file.Content.Set(string(data))
			})
		}()
	}
}
