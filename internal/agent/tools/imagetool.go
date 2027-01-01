package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/imagegen"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/utils"

	"github.com/hellolyx1618/ark/internal/domain"
)

type GenerateImageArgs struct {
	DisplayArgs
	Prompt    string `json:"prompt"`
	Path      string `json:"path,omitempty"`
	Size      string `json:"size,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

// GenerateImageResult 是 generate_image 的返回结构。path 是用户可见的真实文件路径；
// fileId 是 agent_session_files 索引中的当前文件 ID。
type GenerateImageResult struct {
	Path     string `json:"path"`
	FileID   string `json:"fileId,omitempty"`
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType,omitempty"`
}

type imageTools struct {
	files    FileAccess
	settings SettingsReader
	paths    config.Paths
	guard    *approval.Guard
}

// GenerateImage 是 generate_image 工具的执行逻辑。
func (t *imageTools) GenerateImage(ctx agent.Context, args GenerateImageArgs) (GenerateImageResult, error) {
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return GenerateImageResult{}, ErrInvalidArgs
	}
	if t == nil || t.files == nil {
		return GenerateImageResult{}, service.ErrNotImplemented
	}
	workspaceFiles, settings := t.files, t.settings
	sessionID := strings.TrimSpace(ctx.SessionID())
	if sessionID == "" {
		return GenerateImageResult{}, ErrInvalidArgs
	}

	var target string
	if rawPath := strings.TrimSpace(args.Path); rawPath != "" {
		if !filepath.IsAbs(rawPath) {
			return GenerateImageResult{}, fmt.Errorf("%w：path 必须是绝对路径：%s", ErrInvalidArgs, rawPath)
		}
		if err := rejectProtectedTarget(t.guard, rawPath); err != nil {
			return GenerateImageResult{}, err
		}
		resolved, err := workspaceFiles.ResolveUserFilePath(sessionID, rawPath)
		if err != nil {
			return GenerateImageResult{}, err
		}
		if err := rejectProtectedTarget(t.guard, resolved.Path); err != nil {
			return GenerateImageResult{}, err
		}
		if !resolved.InSession {
			trusted := t.guard.IsTrustedPath(resolved.Path)
			sensitive := trusted && isSensitiveReadPath(resolved.Path, t.paths.RootDir)
			if !trusted || sensitive {
				hint := fmt.Sprintf("在会话目录外生成图片：%s", resolved.Path)
				if args.Overwrite {
					hint = fmt.Sprintf("覆盖会话目录外的图片：%s", resolved.Path)
				}
				if trusted {
					hint = fmt.Sprintf("在可信目录中生成敏感路径：%s", resolved.Path)
				}
				approved, pending, err := checkApproval(ctx, t.guard, domain.ToolGenerateImage,
					map[string]any{
						"prompt":    prompt,
						"path":      resolved.Path,
						"size":      strings.TrimSpace(args.Size),
						"overwrite": args.Overwrite,
					},
					hint,
					map[string]any{"path": resolved.Path, "overwrite": args.Overwrite},
					&approval.Constraints{ArgExact: map[string]any{"path": resolved.Path, "overwrite": args.Overwrite}},
				)
				if err != nil {
					return GenerateImageResult{}, err
				}
				if pending {
					return GenerateImageResult{Path: resolved.Path}, nil
				}
				if !approved {
					return GenerateImageResult{}, fmt.Errorf("ark/tools: 用户拒绝了生成图片：%s", resolved.Path)
				}
			}
		}
		if !args.Overwrite {
			if _, err := os.Lstat(resolved.Path); err == nil {
				return GenerateImageResult{}, fmt.Errorf("%w：文件已存在，未覆盖：%s", ErrInvalidArgs, resolved.Path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return GenerateImageResult{}, err
			}
		}
		target = resolved.Path
	}

	cfg := imagegen.DefaultConfig()
	if settings != nil {
		for key, dst := range map[string]*string{
			imagegen.SettingProvider: &cfg.Provider,
			imagegen.SettingAPIKey:   &cfg.APIKey,
			imagegen.SettingBaseURL:  &cfg.BaseURL,
			imagegen.SettingModel:    &cfg.Model,
		} {
			if value, err := settings.GetSetting(context.Background(), key); err == nil && strings.TrimSpace(value) != "" {
				*dst = value
			}
		}
	}
	result, err := imagegen.Generate(ctx, cfg, prompt, strings.TrimSpace(args.Size))
	if err != nil {
		return GenerateImageResult{}, err
	}

	if target == "" {
		dir, err := workspaceFiles.SessionDir(sessionID)
		if err != nil {
			return GenerateImageResult{}, err
		}
		id, err := utils.NewUUIDv7()
		if err != nil {
			return GenerateImageResult{}, fmt.Errorf("生成图片文件名：%w", err)
		}
		target = filepath.Join(dir, "image-"+id+imageExtension(result.MimeType))
	}

	userFile, err := workspaceFiles.WriteUserFilePath(ctx, sessionID, target, bytes.NewReader(result.Data), args.Overwrite)
	if err != nil {
		return GenerateImageResult{}, err
	}
	return GenerateImageResult{
		Path:     userFile.Path,
		FileID:   userFile.FileID,
		Size:     userFile.Size,
		MimeType: result.MimeType,
	}, nil
}

func ImageTools(deps ImageDeps) Group {
	if deps.Files == nil || !imagegen.Enabled {
		return NewGroup()
	}
	t := &imageTools{files: deps.Files, settings: deps.Settings, paths: deps.Paths, guard: deps.Approval}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name:        domain.ToolGenerateImage,
		Description: "根据文本提示生成图片。prompt 必填；path 可选且必须是绝对路径，省略时在当前会话目录生成唯一图片文件。默认不覆盖；目标在会话目录与可信根外时会先请求用户批准，批准前不会生成或写入。图片保存为真实文件并登记生成物索引。",
	}, t.GenerateImage, writeMeta())
	return b.group()
}

func imageExtension(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch mime {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/bmp":
		return ".bmp"
	default:
		return ".png"
	}
}
