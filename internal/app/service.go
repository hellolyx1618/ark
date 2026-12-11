// Package app 是应用的服务层与跨进程事件的定义。
package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/session"

	"ark/internal/pipeline"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark: 尚未实现（当前为框架骨架）")

// ErrSidecarUnavailable 表示本地模型服务没有运行（或中途退出），导入无法进行。
// 服务由用户在终端启动；应用内自动拉起与守护尚未实现。
var ErrSidecarUnavailable = errors.New("ark: 本地模型服务没有运行")

// ErrImportRunning 表示已有一批文件正在导入。本地服务一次只加工一个文件，
// 同时提交两批只会排队，所以后提交的一批直接拒绝。
var ErrImportRunning = errors.New("ark: 已有一批文件正在导入")

// 单个文件的导入结果，即 ImportProgressPayload.State 的取值。
const (
	ImportDone    = "done"    // 已加工成记忆并入库
	ImportFailed  = "failed"  // 加工失败，Error 里是原因
	ImportSkipped = "skipped" // 之前导入过，这次跳过
)

// Service 是界面调用的 Go 服务：界面只经它访问业务能力。
type Service struct {
	store     *store.Store
	client    *sidecar.Client
	importing atomic.Bool // 兼容旧的 ImportPaths 调用
	tasks     *importTaskManager
}

// NewService 创建服务实例。st 是记忆库，client 指向运行中的本地模型服务。
func NewService(st *store.Store, client *sidecar.Client) *Service {
	svc := &Service{store: st, client: client}
	svc.tasks = newImportTaskManager(st, client, svc.ReclusterFaces)
	return svc
}

// GetSetting 读取本机设置。
func (s *Service) GetSetting(ctx context.Context, key string) (string, error) {
	return s.store.GetSetting(ctx, key)
}

// SetSetting 写入本机设置。
func (s *Service) SetSetting(ctx context.Context, key, value string) error {
	return s.store.SetSetting(ctx, key, value)
}

// ListConversations 返回本机保存的对话列表。
func (s *Service) ListConversations(ctx context.Context) ([]store.Conversation, error) {
	return s.store.ListConversations(ctx)
}

// RecentMessages 返回某个会话最近的消息。
func (s *Service) RecentMessages(ctx context.Context, convID string, limit int) ([]store.Message, error) {
	return s.store.RecentMessages(ctx, convID, limit)
}

// DeleteConversation 删除会话及其事件，并清理该会话的工作目录；草稿会话没有落库，无需删除。
func (s *Service) DeleteConversation(ctx context.Context, convID string) error {
	if convID == "" {
		return nil
	}
	if err := s.store.SessionService().Delete(ctx, &session.DeleteRequest{
		AppName:   store.AgentAppName,
		UserID:    store.AgentUserID,
		SessionID: convID,
	}); err != nil {
		return err
	}
	return s.store.DeleteSessionWorkspace(ctx, convID)
}

// SessionEvents 返回会话里的全部 ADK 事件，按时间升序。
func (s *Service) SessionEvents(ctx context.Context, convID string) ([]*session.Event, error) {
	if strings.TrimSpace(convID) == "" {
		return nil, nil
	}
	snap, err := s.store.SessionService().Get(ctx, &session.GetRequest{
		AppName:   store.AgentAppName,
		UserID:    store.AgentUserID,
		SessionID: convID,
	})
	if err != nil {
		return nil, err
	}
	return slices.Collect(snap.Session.Events().All()), nil
}

// ArtifactData 是从 artifact.Service 读出的生成物字节与 MIME。
type ArtifactData struct {
	Data     []byte
	MimeType string
}

// LoadArtifact 读回生成物真实文件；文件丢失时返回包装 fs.ErrNotExist 的错误。
func (s *Service) LoadArtifact(ctx context.Context, convID, name string, version *int64) (ArtifactData, error) {
	resp, err := s.store.ArtifactService().Load(ctx, &artifact.LoadRequest{
		AppName:   store.AgentAppName,
		UserID:    store.AgentUserID,
		SessionID: convID,
		FileName:  name,
		Version:   version,
	})
	if err != nil {
		return ArtifactData{}, err
	}
	if resp == nil || resp.Part == nil {
		return ArtifactData{}, errors.New("ark/app: 生成物内容为空")
	}
	if resp.Part.InlineData != nil {
		return ArtifactData{Data: resp.Part.InlineData.Data, MimeType: resp.Part.InlineData.MIMEType}, nil
	}
	return ArtifactData{Data: []byte(resp.Part.Text), MimeType: "text/plain"}, nil
}

// ArtifactMetaLookup 生成 FromADKEvent 使用的元数据补充函数。
func (s *Service) ArtifactMetaLookup(ctx context.Context, convID string) ArtifactMetaLookup {
	return func(name string, version int64) (AgentArtifact, error) {
		meta, err := s.store.ArtifactMeta(ctx, convID, name, version)
		if err != nil {
			return AgentArtifact{FileName: name, Version: version, Missing: true}, err
		}
		return AgentArtifact{
			FileName: name,
			Version:  meta.Version,
			MimeType: meta.MimeType,
			Size:     meta.Size,
			Missing:  meta.Missing,
		}, nil
	}
}

// UserFileResult 是写盘工具返回给 agent 的结果摘要。
type UserFileResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// WriteUserFile 是当前会话目录内唯一的用户文件写入门面。
// rawTarget 可以是相对路径，也可以是落在当前会话目录内的绝对路径。
func (s *Service) WriteUserFile(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	if src == nil {
		return UserFileResult{}, errors.New("ark/app: 写入内容不能为空")
	}
	dir, err := s.store.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if info, err := os.Lstat(target); err == nil {
		if info.IsDir() {
			return UserFileResult{}, fmt.Errorf("ark/app: 目标路径是目录：%s", rawTarget)
		}
		if !overwrite {
			return UserFileResult{}, fmt.Errorf("ark/app: 文件已存在，未覆盖：%s", rawTarget)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return UserFileResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return UserFileResult{}, fmt.Errorf("ark/app: 创建目标目录：%w", err)
	}

	tmpPath := filepath.Join(filepath.Dir(target), ".tmp-"+uuid.NewString())
	file, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/app: 创建临时文件：%w", err)
	}
	hasher := sha256.New()
	limit := int64(store.MaxArtifactSize)
	size, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(src, limit+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return UserFileResult{}, fmt.Errorf("ark/app: 写入文件：%w", copyErr)
		}
		return UserFileResult{}, fmt.Errorf("ark/app: 关闭文件：%w", closeErr)
	}
	if size > limit {
		_ = os.Remove(tmpPath)
		return UserFileResult{}, fmt.Errorf("ark/app: 文件超过 %d 字节上限", limit)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return UserFileResult{}, fmt.Errorf("ark/app: 保存文件：%w", err)
	}
	return UserFileResult{
		Path:   target,
		Size:   size,
		SHA256: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

// CopyUserFile 在当前会话目录内复制真实文件，不读取 artifact 版本。
func (s *Service) CopyUserFile(ctx context.Context, sessionID, rawSource, rawTarget string, overwrite bool) (UserFileResult, error) {
	dir, err := s.store.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	source, err := resolveUserPath(dir, rawSource)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if source == target {
		return UserFileResult{}, errors.New("ark/app: 源路径与目标路径不能相同")
	}
	info, err := os.Stat(source)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/app: 源文件不可用：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileResult{}, errors.New("ark/app: 源文件必须是普通文件")
	}
	file, err := os.Open(source)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/app: 打开源文件：%w", err)
	}
	defer file.Close()
	return s.WriteUserFile(ctx, sessionID, rawTarget, file, overwrite)
}

func resolveUserPath(base, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00") {
		return "", errors.New("ark/app: 文件路径不能为空或包含 NUL")
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	target := filepath.Clean(raw)
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseAbs, target)
	}
	if target == baseAbs || !withinUserBase(baseAbs, target) {
		return "", fmt.Errorf("ark/app: 路径不在当前会话目录内：%s", raw)
	}
	resolvedBase, err := resolveExistingDir(baseAbs)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(target)
	resolvedParent, err := resolveExistingDir(parent)
	if err != nil {
		return "", err
	}
	if !withinUserBase(resolvedBase, resolvedParent) {
		return "", fmt.Errorf("ark/app: 路径经符号链接越界：%s", raw)
	}
	target = filepath.Join(resolvedParent, filepath.Base(target))
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("ark/app: 目标是符号链接：%s", raw)
	}
	return target, nil
}

func withinUserBase(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveExistingDir 解析路径中已存在的最深祖先的符号链接，再拼回不存在的子路径。
func resolveExistingDir(path string) (string, error) {
	current := path
	missing := make([]string, 0, 4)
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// RenameConversation 更新会话标题；草稿会话只改内存，不落库。
func (s *Service) RenameConversation(ctx context.Context, convID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("ark: 会话标题不能为空")
	}
	if convID == "" {
		return nil
	}
	return s.store.SetConversationTitle(ctx, convID, title)
}

// PhotoThumb 让 sidecar 把本地照片解成 JPEG 缩略图，用于显示 HEIC 等格式。
func (s *Service) PhotoThumb(ctx context.Context, path string, maxSide int) ([]byte, error) {
	if s == nil || s.client == nil {
		return nil, ErrSidecarUnavailable
	}
	return s.client.Thumb(ctx, sidecar.ThumbRequest{Path: path, MaxSide: maxSide})
}

// SidecarState 是本地 Python 服务的状态。
type SidecarState string

const (
	SidecarStopped    SidecarState = "stopped"
	SidecarStarting   SidecarState = "starting"
	SidecarReady      SidecarState = "ready"
	SidecarRestarting SidecarState = "restarting" // 崩溃重启，或空闲回收后的重启窗口
)

// SidecarInfo 描述本地 Python 服务（单进程，127.0.0.1:8970）。
type SidecarInfo struct {
	State   SidecarState `json:"state"`
	Address string       `json:"address"`
	Role    string       `json:"role"` // P0 固定为 "all"
}

// Status 是应用整体状态，供界面首屏与侧栏状态使用。
type Status struct {
	Sidecar        SidecarInfo `json:"sidecar"`
	MemoryCount    int64       `json:"memoryCount"`
	LLMConfigured  bool        `json:"llmConfigured"`  // 是否已配置对话模型供应商与 Key
	VLMModel       string      `json:"vlmModel"`       // 当前 VLM 档位，如 Qwen3-VL-4B-Instruct-4bit
	BuildingMemory bool        `json:"buildingMemory"` // 是否正在批量建库
}

// Status 返回应用整体状态。记忆条数取自记忆库；本地服务的状态需要联网探测，
// 不在这里查询，界面用 SidecarReady 单独获取。
func (s *Service) Status() Status {
	return Status{
		Sidecar:     SidecarInfo{State: SidecarStopped, Address: "127.0.0.1:" + strconv.Itoa(sidecar.DefaultPort), Role: "all"},
		MemoryCount: s.MemoryCount(),
		VLMModel:    "Qwen3-VL-4B-Instruct-4bit",
	}
}

// MemoryCount 返回记忆库里的条目数；读取失败时按 0 处理。
func (s *Service) MemoryCount() int64 {
	n, _ := s.store.Count(context.Background())
	return n
}

// ListMemories 返回全部记忆，供记忆页的时间轴等浏览视图使用。
func (s *Service) ListMemories(ctx context.Context) ([]store.Item, error) {
	return s.store.ListItems(ctx)
}

// ListPeople 返回人物页可见的人物。
func (s *Service) ListPeople(ctx context.Context) ([]store.Person, error) {
	return s.store.ListPeople(ctx)
}

// AddPerson 手动创建一位人物，返回新人物 ID。
func (s *Service) AddPerson(ctx context.Context, name string) (int64, error) {
	return s.store.AddPerson(ctx, name)
}

// RenamePerson 修改人物名称；改名后所有关联记忆与筛选器都会跟着更新。
func (s *Service) RenamePerson(ctx context.Context, id int64, name string) error {
	return s.store.RenamePerson(ctx, id, name)
}

// IgnorePerson 忽略或恢复一位人物。
func (s *Service) IgnorePerson(ctx context.Context, id int64, ignored bool) error {
	return s.store.IgnorePerson(ctx, id, ignored)
}

// MergePeople 把若干人物合并到目标人物。
func (s *Service) MergePeople(ctx context.Context, fromIDs []int64, toID int64) error {
	return s.store.MergePeople(ctx, fromIDs, toID)
}

// SetItemPeople 替换一条记忆关联的人物。
func (s *Service) SetItemPeople(ctx context.Context, itemID int64, names []string) error {
	return s.store.SetItemPeople(ctx, itemID, names)
}

// ReclusterFaces 对全库人脸向量重新聚类，并回填人物与记忆关联。
// 没有人脸时返回空结果；版本混用直接报错；本地服务不可用时返回包装了 ErrSidecarUnavailable 的错误。
func (s *Service) ReclusterFaces(ctx context.Context) (store.ReclusterResult, error) {
	var result store.ReclusterResult
	faces, err := s.store.ListFaceEmbeddings(ctx)
	if err != nil {
		return result, err
	}
	if len(faces) == 0 {
		return result, nil
	}
	version := faces[0].ModelVersion
	for _, face := range faces[1:] {
		if face.ModelVersion != version {
			return result, errors.New("人脸向量版本混用，暂不支持跨版本聚类")
		}
	}
	vectors := make([][]float32, len(faces))
	for i, face := range faces {
		vectors[i] = face.Embedding
	}
	clusters, err := s.client.ClusterFaces(ctx, vectors)
	if err != nil {
		if errors.Is(err, sidecar.ErrUnavailable) {
			return result, fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
		}
		return result, fmt.Errorf("人脸聚类失败：%w", err)
	}
	assignments := make([]store.FaceAssignment, len(faces))
	for i, cluster := range clusters {
		if cluster < 0 {
			return result, fmt.Errorf("人脸聚类返回了无效簇编号 %d", cluster)
		}
		assignments[i] = store.FaceAssignment{FaceID: faces[i].ID, ClusterID: int64(cluster)}
	}
	result, err = s.store.ApplyFaceClusters(ctx, assignments)
	if err != nil {
		return store.ReclusterResult{}, err
	}
	return result, nil
}

// MemoriesForPerson 返回某位人物关联的全部记忆。
func (s *Service) MemoriesForPerson(ctx context.Context, name string) ([]store.Item, error) {
	return s.store.QueryPeople(ctx, name)
}

// Search 用问句检索记忆：按查询优先级向量化，再做 sqlite-vec KNN。
// 与 agent.SearchMemory 走的是同一条路径（查询带任务说明，文档不带），
// 这里不复用 agent 包是因为 agent 依赖 app，反向引用会形成循环。
//
// 本地服务没有运行时返回包装了 ErrSidecarUnavailable 的错误。
func (s *Service) Search(ctx context.Context, query string, limit int) ([]store.Item, error) {
	if _, err := s.client.Health(ctx); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
	}
	vectors, err := s.client.Embed(ctx, []string{query}, sidecar.PriorityQuery)
	if err != nil {
		return nil, fmt.Errorf("问句向量化失败：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != store.EmbeddingDim {
		return nil, fmt.Errorf("嵌入服务应返回 1 个 %d 维向量，实际得到 %d 个", store.EmbeddingDim, len(vectors))
	}
	return s.store.SearchMemoryRelevant(ctx, vectors[0], limit)
}

// SidecarReady 探测本地模型服务是否在运行。
func (s *Service) SidecarReady() bool {
	_, err := s.client.Health(context.Background())
	return err == nil
}

// ImportPaths 把一批照片逐个加工成记忆并写入记忆库，返回时全部处理完毕。
//
// 每个文件处理完后调用 onProgress 报告结果（done、skipped 或 failed 及原因），
// 调用发生在执行导入的协程上，界面需要把结果转交主线程后再更新显示。
// 已经导入过的文件跳过，不会产生重复的记忆。
//
// 本地服务没有运行时返回包装了 ErrSidecarUnavailable 的错误；如果它在处理中途退出，
// 剩余的文件不再处理，同样返回这个错误，此时 onProgress 没有报告过这些文件。
// ctx 取消时立即停止，剩余的文件同样不会被报告。
func (s *Service) ImportPaths(ctx context.Context, paths []string, onProgress func(ImportProgressPayload)) error {
	if !s.importing.CompareAndSwap(false, true) {
		return ErrImportRunning
	}
	defer s.importing.Store(false)
	if _, err := s.client.Health(ctx); err != nil {
		return fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		progress := ImportProgressPayload{Path: path, State: ImportFailed}
		seen, err := s.store.HasOriginPath(ctx, path)
		switch {
		case err != nil:
			progress.Error = err.Error()
		case seen:
			// 已经导入过的文件不再处理，避免同一条记忆出现两次。
			progress.State = ImportSkipped
		default:
			var item store.Item
			item, err = pipeline.ProcessPhoto(ctx, s.store, s.client, pipeline.Photo{Path: path})
			switch {
			case err == nil:
				progress.State, progress.ItemID, progress.Caption = ImportDone, item.ID, item.Caption
			case errors.Is(err, sidecar.ErrUnavailable):
				// 本地服务中途退出了：这一批剩下的文件都没法处理。
				return fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
			default:
				progress.Error = err.Error()
			}
		}
		if onProgress != nil {
			onProgress(progress)
		}
	}
	// 一批照片只做一次全库聚类：每张都聚类会让导入慢得多，也容易产生中间状态。
	if _, err := s.ReclusterFaces(ctx); err != nil {
		return err
	}
	return nil
}

// SendMessage 在指定会话中发送一条消息；回复经 "agent:token" 事件流式推送。
// 新会话必须先由 Runner.CreateSession 创建，convID 不能为空。
func (s *Service) SendMessage(convID, text string) (string, error) {
	return "", ErrNotImplemented
}

// Conversation 是一次对话的概要。
type Conversation struct {
	ID        string `json:"id"` // ADK session.Service 生成的 UUID
	Title     string `json:"title"`
	CreatedAt string `json:"createdAt"`
}

// LLMProvider 是一个对话模型供应商的配置项（Key 仅存本机）。
type LLMProvider struct {
	ID      string `json:"id"`      // glm | deepseek | claude | openai | ollama
	Model   string `json:"model"`   // 供应商下的模型名
	APIKey  string `json:"apiKey"`  // 仅写入本机 SQLite，不回传给界面
	BaseURL string `json:"baseUrl"` // 可选；留空用供应商默认地址
}

// GetLLMProviders 返回已配置的供应商（不含 API Key）。
func (s *Service) GetLLMProviders() ([]LLMProvider, error) { return nil, ErrNotImplemented }

// SetLLMProvider 保存一个供应商配置。
func (s *Service) SetLLMProvider(p LLMProvider) error { return ErrNotImplemented }

// TestLLMProvider 用给定配置发起一次最小调用，验证 Key 与端点可用。
func (s *Service) TestLLMProvider(p LLMProvider) error { return ErrNotImplemented }

// SelectVLMModel 切换 VLM 档位（仅 4B / 8B 互切；嵌入模型不参与换挡）。
func (s *Service) SelectVLMModel(modelID string) error { return ErrNotImplemented }

// RebuildVectorIndex 显式重建全库向量索引（嵌入模型锁定，这是唯一允许的更换入口）。
func (s *Service) RebuildVectorIndex() error { return ErrNotImplemented }
