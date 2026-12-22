package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/idutil"
	"github.com/hellolyx1618/ark/internal/store"
)

const maxArtifactSize = 200 << 20

type ArtifactService struct {
	artifacts *store.ArtifactStore
}

var _ artifact.Service = (*ArtifactService)(nil)

// NewArtifactService 返回管理生成物版本快照的 ADK artifact.Service。
// 生成物内容按版本落在磁盘，agents_artifacts 表只保存索引与元数据。
func NewArtifactService(st *store.Store) *ArtifactService {
	return &ArtifactService{artifacts: st.Artifacts}
}

// Save 把每个版本写成独立的不可变快照；生成物索引写入 agents_artifacts。
func (s *ArtifactService) Save(ctx context.Context, req *artifact.SaveRequest) (*artifact.SaveResponse, error) {
	if req == nil {
		return nil, errors.New("ark/service: SaveRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if err := validateArtifactFileName(req.FileName); err != nil {
		return nil, err
	}
	data, kind, mimeType, err := partPayload(req.Part)
	if err != nil {
		return nil, err
	}
	if len(data) > maxArtifactSize {
		return nil, fmt.Errorf("ark/service: 生成物超过 %d 字节上限", maxArtifactSize)
	}
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return nil, fmt.Errorf("ark/service: 生成生成物 ID：%w", err)
	}
	path, err := s.artifacts.ArtifactSnapshotPath(req.SessionID, id, true)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return nil, fmt.Errorf("ark/service: 创建生成物临时文件：%w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ark/service: 写入生成物：%w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ark/service: 关闭生成物临时文件：%w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ark/service: 写入生成物：%w", err)
	}

	sum := sha256.Sum256(data)
	custom, err := encodeCustomMetadata(req.CustomMetadata)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	record := store.ArtifactRecord{
		ID:             id,
		SessionID:      req.SessionID,
		AppName:        req.AppName,
		UserID:         req.UserID,
		FileName:       req.FileName,
		Path:           path,
		Kind:           kind,
		MimeType:       mimeType,
		Size:           int64(len(data)),
		SHA256:         hex.EncodeToString(sum[:]),
		CustomMetadata: custom,
	}
	version, err := s.artifacts.SaveArtifactRecord(ctx, record)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return &artifact.SaveResponse{Version: version}, nil
}

// Load 从版本快照读回生成物；快照丢失时返回 fs.ErrNotExist。
func (s *ArtifactService) Load(ctx context.Context, req *artifact.LoadRequest) (*artifact.LoadResponse, error) {
	if req == nil {
		return nil, errors.New("ark/service: LoadRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	row, err := s.artifacts.ArtifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
	if err != nil {
		return nil, err
	}
	path, err := s.artifacts.ArtifactFilePath(row.Path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ark/service: 生成物文件已丢失：%w", err)
	}
	part, err := artifactRecordPart(row, data)
	if err != nil {
		return nil, err
	}
	return &artifact.LoadResponse{Part: part}, nil
}

// Delete 删除指定版本；Version 为 nil 时删除该文件的全部版本。
func (s *ArtifactService) Delete(ctx context.Context, req *artifact.DeleteRequest) error {
	if req == nil {
		return errors.New("ark/service: DeleteRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return err
	}
	var rows []store.ArtifactRecord
	if req.Version != nil {
		row, err := s.artifacts.ArtifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rows = []store.ArtifactRecord{row}
	} else {
		var err error
		rows, err = s.artifacts.ArtifactRowsForFile(ctx, req.AppName, req.UserID, req.SessionID, req.FileName)
		if err != nil {
			return err
		}
	}
	for _, row := range rows {
		path, err := s.artifacts.ArtifactFilePath(row.Path)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ark/service: 删除生成物文件：%w", err)
		}
		if err := s.artifacts.DeleteArtifactRecord(ctx, row.ID); err != nil {
			return err
		}
	}
	return nil
}

// List 返回会话内全部生成物文件名。
func (s *ArtifactService) List(ctx context.Context, req *artifact.ListRequest) (*artifact.ListResponse, error) {
	if req == nil {
		return nil, errors.New("ark/service: ListRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	names, err := s.artifacts.ArtifactFileNames(ctx, req.AppName, req.UserID, req.SessionID)
	if err != nil {
		return nil, err
	}
	return &artifact.ListResponse{FileNames: names}, nil
}

// Versions 返回某个生成物保留的全部版本。
func (s *ArtifactService) Versions(ctx context.Context, req *artifact.VersionsRequest) (*artifact.VersionsResponse, error) {
	if req == nil {
		return nil, errors.New("ark/service: VersionsRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	versions, err := s.artifacts.ArtifactVersions(ctx, req.AppName, req.UserID, req.SessionID, req.FileName)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("ark/service: 生成物不存在：%s: %w", req.FileName, fs.ErrNotExist)
	}
	return &artifact.VersionsResponse{Versions: versions}, nil
}

// GetArtifactVersion 返回生成物元数据，不读真实文件字节。
func (s *ArtifactService) GetArtifactVersion(ctx context.Context, req *artifact.GetArtifactVersionRequest) (*artifact.GetArtifactVersionResponse, error) {
	if req == nil {
		return nil, errors.New("ark/service: GetArtifactVersionRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	row, err := s.artifacts.ArtifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
	if err != nil {
		return nil, err
	}
	return &artifact.GetArtifactVersionResponse{ArtifactVersion: artifactRecordVersion(row)}, nil
}

func validateArtifactFileName(name string) error {
	if strings.HasPrefix(name, "user:") {
		trimmed := strings.TrimPrefix(name, "user:")
		if trimmed == "" {
			return errors.New("ark/service: user: 生成物缺少文件名")
		}
		return validateDiskName(trimmed)
	}
	return validateDiskName(name)
}

func validateDiskName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return fmt.Errorf("ark/service: 非法生成物文件名：%q", name)
	}
	if len(name) > 255 || strings.ContainsAny(name, "\x00/\\") {
		return fmt.Errorf("ark/service: 非法生成物文件名：%q", name)
	}
	for _, r := range name {
		if r < 0x20 {
			return fmt.Errorf("ark/service: 非法生成物文件名：%q", name)
		}
	}
	return nil
}

func partPayload(part *genai.Part) ([]byte, string, string, error) {
	if part == nil {
		return nil, "", "", errors.New("ark/service: Part 不能为空")
	}
	if part.InlineData != nil {
		mime := part.InlineData.MIMEType
		if mime == "" {
			mime = "application/octet-stream"
		}
		return part.InlineData.Data, "blob", mime, nil
	}
	if part.Text != "" {
		return []byte(part.Text), "text", "text/plain", nil
	}
	return nil, "", "", errors.New("ark/service: Part 必须是文本或 InlineData")
}

func artifactRecordPart(record store.ArtifactRecord, data []byte) (*genai.Part, error) {
	if record.Kind == "blob" {
		mime := record.MimeType
		if mime == "" {
			mime = "application/octet-stream"
		}
		return genai.NewPartFromBytes(data, mime), nil
	}
	if record.Kind == "text" {
		return &genai.Part{Text: string(data)}, nil
	}
	return nil, fmt.Errorf("ark/service: 未知生成物类型：%s", record.Kind)
}

func artifactRecordVersion(record store.ArtifactRecord) *artifact.ArtifactVersion {
	return &artifact.ArtifactVersion{
		Version:        record.Version,
		CanonicalURI:   canonicalURI(record),
		CustomMetadata: decodeCustomMetadata(record.CustomMetadata),
		CreateTime:     record.CreateTime,
		MimeType:       record.MimeType,
	}
}

func canonicalURI(record store.ArtifactRecord) string {
	escape := url.PathEscape
	return fmt.Sprintf("ark://apps/%s/users/%s/sessions/%s/artifacts/%s/versions/%d",
		escape(record.AppName), escape(record.UserID), escape(record.SessionID), escape(record.FileName), record.Version)
}

func encodeCustomMetadata(metadata map[string]any) (string, error) {
	out := make(map[string]string, len(metadata))
	for key, value := range metadata {
		out[key] = fmt.Sprint(value)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("ark/service: 编码生成物元数据：%w", err)
	}
	return string(raw), nil
}

func decodeCustomMetadata(raw string) map[string]any {
	out := make(map[string]any)
	if raw == "" {
		return out
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return out
	}
	for key, value := range values {
		out[key] = fmt.Sprint(value)
	}
	return out
}
