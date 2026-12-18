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

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"ark/internal/idutil"
	"ark/internal/model"
	"ark/internal/store"
)

type ArtifactService struct {
	artifacts *store.ArtifactStore
}

// NewArtifactService 返回管理生成物版本快照的 ADK artifact.Service。
// 生成物内容按版本落在磁盘，agent_artifacts 表只保存索引与元数据。
func NewArtifactService(st *store.Store) *ArtifactService {
	return &ArtifactService{artifacts: st.Artifacts}
}

// ArtifactData 是从 artifact.Service 读出的生成物字节与 MIME。
type ArtifactData struct {
	Data     []byte
	MimeType string
}

// ArtifactMeta 返回指定版本生成物的轻量元数据，不读取版本快照内容。
func (s *ArtifactService) ArtifactMeta(ctx context.Context, sessionID, name string, version int64) (model.ArtifactMeta, error) {
	if s == nil || s.artifacts == nil {
		return model.ArtifactMeta{}, errors.New("ark/service: 服务未初始化")
	}
	return s.artifacts.ArtifactMeta(ctx, sessionID, name, version)
}

// LoadArtifact 读回生成物版本快照；快照丢失时返回包装 fs.ErrNotExist 的错误。
func (s *ArtifactService) LoadArtifact(ctx context.Context, sessionID, name string, version *int64) (ArtifactData, error) {
	resp, err := s.Load(ctx, &artifact.LoadRequest{
		AppName:   model.AgentAppName,
		UserID:    model.AgentUserID,
		SessionID: sessionID,
		FileName:  name,
		Version:   version,
	})
	if err != nil {
		return ArtifactData{}, err
	}
	if resp == nil || resp.Part == nil {
		return ArtifactData{}, errors.New("ark/service: 生成物内容为空")
	}
	if resp.Part.InlineData != nil {
		return ArtifactData{Data: resp.Part.InlineData.Data, MimeType: resp.Part.InlineData.MIMEType}, nil
	}
	return ArtifactData{Data: []byte(resp.Part.Text), MimeType: "text/plain"}, nil
}

//ADK 的 load_artifacts 工具还会把当前会话的 artifact 文件名列表加入模型指令，帮助模型知道有哪些文件可以加载。

// Save 把每个版本写成独立的不可变快照。用户可见的交付文件由文件工具负责，
// 这里只负责生成物版本存储，不再覆盖会话目录里的真实文件。
//
// 状态说明：当前方案 A 已停用生成物的 artifact 保存链路。文件工具只写真实文件并登记
// agent_session_files 索引；本实现保留作历史数据、旧测试和后续独立 artifact 场景的参考。
//
// 注意：这是底层 artifact.Service 实现，不持有 Agent 事件上下文，看不到也不会
// 修改 ev.Actions.StateDelta / ArtifactDelta，只返回版本号。
// ArtifactDelta 是事件级的「文件名 -> 版本」索引，用于 ADK 客户端、会话回放和
// 聊天 UI 发现生成物版本变化；它不保存内容，也不等同于 StateDelta。
// 工具应通过 ctx.Artifacts().Save 调用，由 ADK 的 trackedArtifacts 包装层把版本写入
// ArtifactDelta；若直接调用本方法，调用方需要自行记录并处理并发合并。
//
// ADK 的 llmagent.Config.OutputArtifact 也会调用本服务：配置值作为 FileName，Agent
// 最终文本回复保存为这个 artifact，随后 llmagent 把事件正文替换成
// `Saved artifact "<name>" (version N).`，因此正文不再随会话历史回放。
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
	if len(data) > model.MaxArtifactSize {
		return nil, fmt.Errorf("ark/service: 生成物超过 %d 字节上限", model.MaxArtifactSize)
	}
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return nil, fmt.Errorf("ark/service: 生成生成物 ID：%w", err)
	}
	path, err := s.artifacts.ArtifactSnapshotPath(req.SessionID, id, true)
	if err != nil {
		return nil, err
	}
	tmpPath := filepath.Join(filepath.Dir(path), ".tmp-"+uuid.NewString())
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("ark/service: 写临时文件：%w", err)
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
	record := model.ArtifactRecord{
		ID:             id,
		SessionID:      req.SessionID,
		AppName:        req.AppName,
		UserID:         req.UserID,
		FileName:       req.FileName,
		StoragePath:    path,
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
	path, err := s.artifacts.ArtifactFilePath(row.StoragePath)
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
	var rows []model.ArtifactRecord
	if req.Version != nil {
		row, err := s.artifacts.ArtifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rows = []model.ArtifactRecord{row}
	} else {
		var err error
		rows, err = s.artifacts.ArtifactRowsForFile(ctx, req.AppName, req.UserID, req.SessionID, req.FileName)
		if err != nil {
			return err
		}
	}
	for _, row := range rows {
		path, err := s.artifacts.ArtifactFilePath(row.StoragePath)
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

func artifactRecordPart(record model.ArtifactRecord, data []byte) (*genai.Part, error) {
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

func artifactRecordVersion(record model.ArtifactRecord) *artifact.ArtifactVersion {
	return &artifact.ArtifactVersion{
		Version:        record.Version,
		CanonicalURI:   canonicalURI(record),
		CustomMetadata: decodeCustomMetadata(record.CustomMetadata),
		CreateTime:     record.CreateTime,
		MimeType:       record.MimeType,
	}
}

func canonicalURI(record model.ArtifactRecord) string {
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
