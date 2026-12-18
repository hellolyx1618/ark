package chat

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
)

// maxArtifactPreviewBytes 限制自动读入内存的文本预览大小；更大的文本保留按需加载。
const maxArtifactPreviewBytes = 1 << 20

// loadPendingArtifactMeta 为当前会话中仍未确定类型的生成物发起一次元信息查询。
// 查询先发生在后台，再读取文本内容；图片交给缩略图缓存。结果都通过 c.Post 回主线程写信号。
func (m *Model) loadPendingArtifactMeta(s *Session) {
	if m == nil || m.artifacts == nil || s == nil || s.ID == draftSessionID {
		return
	}
	if m.artifactMetaAttempted == nil {
		m.artifactMetaAttempted = make(map[string]bool)
	}
	for _, a := range s.Artifacts.Peek() {
		if a == nil || a.Kind == nil || a.Kind.Peek() != ArtifactUnknown {
			continue
		}
		key := s.ID + "\x00" + a.ID
		if m.artifactMetaAttempted[key] {
			continue
		}
		m.artifactMetaAttempted[key] = true
		m.loadArtifactMeta(s.ID, a)
	}
}

func (m *Model) loadArtifactMeta(sessionID string, a *Artifact) {
	version := a.Version
	c := ui.Current()
	go func() {
		meta, err := m.artifacts.ArtifactMeta(context.Background(), sessionID, a.Name, version)
		if err != nil || meta.Missing {
			c.Post(func() { a.Status.Set(ArtifactFailed) })
			return
		}
		c.Post(func() {
			a.MimeType.Set(meta.MimeType)
			a.Kind.Set(artifactKindFromMime(meta.MimeType))
			a.Size.Set(meta.Size)
			if isImageMime(meta.MimeType) && m.thumbs != nil {
				m.thumbs.LoadArtifact(sessionID, a.Name, version)
			}
		})
		if isTextArtifactMime(meta.MimeType) && meta.Size <= maxArtifactPreviewBytes {
			data, err := m.artifacts.LoadArtifact(context.Background(), sessionID, a.Name, &version)
			c.Post(func() {
				if err != nil {
					a.Status.Set(ArtifactFailed)
					return
				}
				a.Content.Set(string(data.Data))
			})
		}
	}()
}

func artifactKindFromMime(mime string) ArtifactKind {
	if isImageMime(mime) {
		return ArtifactImage
	}
	return ArtifactFile
}

func isImageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}

func isTextArtifactMime(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(mime))
	return strings.HasPrefix(mime, "text/") ||
		mime == "application/json" || strings.HasSuffix(mime, "+json") ||
		mime == "application/xml" || strings.HasSuffix(mime, "+xml")
}
