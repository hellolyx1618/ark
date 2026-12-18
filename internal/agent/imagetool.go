package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/adk/v2/agent"

	"ark/internal/idutil"
	"ark/internal/imagegen"
	"ark/internal/service"
)

type generateImageArgs struct {
	Prompt    string `json:"prompt"`
	Path      string `json:"path,omitempty"`
	Size      string `json:"size,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

// GenerateImageResult 是 generate_image 的返回结构。path 是用户可见的真实文件路径；
// fileId 是 agent_session_files 索引中的当前文件 ID，不再另存 artifact 版本快照。
type GenerateImageResult struct {
	Path     string `json:"path"`
	FileID   string `json:"fileId,omitempty"`
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType,omitempty"`
	// ConfirmationRequired 为 true 表示目标在当前会话目录之外、本次未生成也未写入，
	// 需要用户确认后由模型带 confirmed=true 重试。
	ConfirmationRequired bool   `json:"confirmationRequired,omitempty"`
	Message              string `json:"message,omitempty"`
}

func (r *Runner) generateImage(ctx agent.Context, args generateImageArgs) (GenerateImageResult, error) {
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return GenerateImageResult{}, ErrInvalidArgs
	}
	if r == nil || r.tools == nil || r.tools.files == nil {
		return GenerateImageResult{}, service.ErrNotImplemented
	}
	sessionID := strings.TrimSpace(ctx.SessionID())
	if sessionID == "" {
		return GenerateImageResult{}, ErrInvalidArgs
	}

	var target string
	if rawPath := strings.TrimSpace(args.Path); rawPath != "" {
		if !filepath.IsAbs(rawPath) {
			return GenerateImageResult{}, fmt.Errorf("%w：path 必须是绝对路径：%s", ErrInvalidArgs, rawPath)
		}
		resolved, err := r.tools.files.ResolveUserFilePath(sessionID, rawPath)
		if err != nil {
			return GenerateImageResult{}, err
		}
		if !resolved.InSession && !args.Confirmed {
			return GenerateImageResult{
				Path:                 resolved.Path,
				ConfirmationRequired: true,
				Message:              fmt.Sprintf("生成图片目标在当前会话目录之外，需要用户确认。请把完整路径（%s）告诉用户，用户明确同意后使用相同参数和 confirmed=true 重试。", resolved.Path),
			}, nil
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
	if r.settings != nil {
		for key, dst := range map[string]*string{
			imagegen.SettingProvider: &cfg.Provider,
			imagegen.SettingAPIKey:   &cfg.APIKey,
			imagegen.SettingBaseURL:  &cfg.BaseURL,
			imagegen.SettingModel:    &cfg.Model,
		} {
			if value, err := r.settings.GetSetting(context.Background(), key); err == nil && strings.TrimSpace(value) != "" {
				*dst = value
			}
		}
	}
	result, err := imagegen.Generate(ctx, cfg, prompt, strings.TrimSpace(args.Size))
	if err != nil {
		return GenerateImageResult{}, err
	}

	if target == "" {
		dir, err := r.tools.files.SessionDir(sessionID)
		if err != nil {
			return GenerateImageResult{}, err
		}
		id, err := idutil.NewUUIDv7()
		if err != nil {
			return GenerateImageResult{}, fmt.Errorf("生成图片文件名：%w", err)
		}
		target = filepath.Join(dir, "image-"+id+imageExtension(result.MimeType))
	}

	userFile, err := r.tools.files.WriteUserFilePath(ctx, sessionID, target, bytes.NewReader(result.Data), args.Overwrite)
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
