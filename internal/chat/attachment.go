package chat

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/thumbs"
	"github.com/hellolyx1618/ark/internal/utils"
)

const attachmentMaxSide = 2048

// ImageAttachment 是输入框与用户气泡里的一张图片。
type ImageAttachment struct {
	ID       string
	Name     string
	MIMEType string
	Size     int64
	Data     []byte
}

// AttachmentRef 是写进会话快照的附件元数据，不含图片字节。
type AttachmentRef struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mimeType"`
	Size     int64  `json:"size"`
}

func attachmentsEqual(a, b []ImageAttachment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

func (a ImageAttachment) inputPart() agent.InputPart {
	return agent.InputPart{Image: &agent.ImageInput{
		Data:     a.Data,
		MIMEType: a.MIMEType,
		Name:     a.Name,
	}}
}

func (a ImageAttachment) ref() AttachmentRef {
	return AttachmentRef{
		ID:       a.ID,
		Name:     a.Name,
		MIMEType: a.MIMEType,
		Size:     a.Size,
	}
}

// addAttachments 把用户选中的文件在后台规范化后加入草稿附件。
// 必须在主线程调用；读取、解码与缩放都在 goroutine 里完成。
func (m *Model) addAttachments(files []string) {
	if m == nil || len(files) == 0 {
		return
	}
	c := ui.Current()
	existing := m.Attachments.Peek()
	remaining := agent.MaxImagesPerTurn - len(existing)
	if remaining <= 0 {
		c.Toast(fmt.Sprintf("一轮最多附加 %d 张图片", agent.MaxImagesPerTurn))
		return
	}
	for i, path := range files {
		if i >= remaining {
			c.Toast(fmt.Sprintf("一轮最多附加 %d 张图片", agent.MaxImagesPerTurn))
			break
		}
		path := path
		go func() {
			att, err := normalizeAttachment(path)
			if err != nil {
				c.Post(func() { c.Toast(attachmentErrorText(path, err)) })
				return
			}
			c.Post(func() {
				current := m.Attachments.Peek()
				if len(current) >= agent.MaxImagesPerTurn {
					c.Toast(fmt.Sprintf("一轮最多附加 %d 张图片", agent.MaxImagesPerTurn))
					return
				}
				for _, item := range current {
					if item.Name == att.Name && item.Size == att.Size {
						return
					}
				}
				next := append(append([]ImageAttachment{}, current...), att)
				m.Attachments.Set(next)
			})
		}()
	}
}

func normalizeAttachment(path string) (ImageAttachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ImageAttachment{}, fmt.Errorf("读取图片失败：%w", err)
	}
	if info.Size() > agent.MaxImageBytes {
		return ImageAttachment{}, fmt.Errorf("单张图片不能超过 %d MB", agent.MaxImageBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ImageAttachment{}, fmt.Errorf("读取图片失败：%w", err)
	}
	if _, err := agent.SupportedImageMIME(data); err != nil {
		return ImageAttachment{}, err
	}
	normalized, mimeType, err := thumbs.NormalizeImage(data, attachmentMaxSide)
	if err != nil {
		return ImageAttachment{}, err
	}
	if _, err := agent.SupportedImageMIME(normalized); err != nil {
		return ImageAttachment{}, fmt.Errorf("图片处理后仍超过 %d MB，请换一张更小的图片", agent.MaxImageBytes>>20)
	}
	id, err := utils.NewUUIDv7()
	if err != nil {
		id = fmt.Sprintf("att-%s-%d", filepath.Base(path), len(normalized))
	}
	return ImageAttachment{
		ID:       id,
		Name:     filepath.Base(path),
		MIMEType: mimeType,
		Size:     int64(len(normalized)),
		Data:     normalized,
	}, nil
}

func attachmentErrorText(path string, err error) string {
	return fmt.Sprintf("添加图片「%s」失败：%v", filepath.Base(path), err)
}
