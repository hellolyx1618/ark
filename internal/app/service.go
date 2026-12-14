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
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/session"

	"ark/internal/localmodels"
	"ark/internal/pipeline"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark: 尚未实现（当前为框架骨架）")

// ErrSidecarUnavailable 表示本地模型服务没有运行（或中途退出），导入无法进行。
// 服务可由设置页通过 LocalServiceManager 显式启动；导入等能力在进程未就绪时仍返回此错误。
var ErrSidecarUnavailable = errors.New("ark: 本地模型服务没有运行")

// ErrImportRunning 表示已有一批文件正在导入。本地服务一次只加工一个文件，
// 同时提交两批只会排队，所以后提交的一批直接拒绝。
var ErrImportRunning = errors.New("ark: 已有一批文件正在导入")

const (
	// SettingHFEndpoint 保存模型下载使用的 Hugging Face 端点。空串表示直连官方站。
	SettingHFEndpoint = "local.hfEndpoint"
	// HFEndpointMirror 是国内镜像预设值，界面上也用它识别“国内镜像”选项。
	HFEndpointMirror = "https://hf-mirror.com"

	// DownloadInterrupted 表示本地服务停止后，原先的下载任务已不可能继续。
	DownloadInterrupted = "download_interrupted"
	// DownloadCancelled 表示用户主动取消下载；已完整下载的文件保留，可再次下载续传。
	DownloadCancelled = "download_cancelled"
)

// hfEndpointSetter 由 sidecar.Manager 实现。用可选接口避免测试替身必须实现进程管理之外的能力。
type hfEndpointSetter interface {
	SetHFEndpoint(endpoint string)
}

// LocalServiceManager 是本地模型服务的进程守护能力，由 sidecar.Manager 实现。
// 测试用替身实现同一接口，GUI 不直接依赖进程管理细节。
type LocalServiceManager interface {
	Start(ctx context.Context) error
	Stop(grace time.Duration) error
	State() sidecar.State
	LastError() error
	Status() (sidecar.State, error)
}

// LocalModelView 是设置页展示的一行本地模型状态。
type LocalModelView struct {
	ID              string
	Kind            string
	Group           string
	GroupLabel      string
	GroupFirst      bool
	Label           string
	Description     string
	Repo            string
	DetailURL       string
	DetailLabel     string
	DetailPrefix    string
	Reason          string
	Default         bool
	Selectable      bool
	Pinned          bool
	RequiresReindex bool
	Enabled         bool
	Downloadable    bool
	Loadable        bool
	Downloaded      bool
	Loaded          bool
	DownloadStatus  string
	RuntimeStatus   string
	Memory          string
	MemoryMinGB     float64
	MemoryMaxGB     float64
}

// LocalDownloadJob 是一次模型下载的可轮询状态。
type LocalDownloadJob struct {
	JobID           string
	ModelID         string
	Status          string
	Error           string
	Progress        int
	DownloadedBytes int64
	TotalBytes      int64
}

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
	importing atomic.Bool // 标记批量导入是否正在进行
	tasks     *importTaskManager

	manager LocalServiceManager // 本地模型服务守护器；测试可注入替身
	localMu sync.Mutex
	// 服务停止时无法向 Python 查询，缓存最后一次可见状态，避免把已下载模型显示成未下载。
	localModels []LocalModelView
	localJobs   map[string]LocalDownloadJob
}

// NewService 创建服务实例。st 是记忆库，client 指向运行中的本地模型服务。
func NewService(st *store.Store, client *sidecar.Client) *Service {
	return NewServiceWithManager(st, client, nil)
}

// NewServiceWithManager 创建带本地服务守护器的服务实例。
func NewServiceWithManager(st *store.Store, client *sidecar.Client, manager LocalServiceManager) *Service {
	svc := &Service{
		store:     st,
		client:    client,
		manager:   manager,
		localJobs: make(map[string]LocalDownloadJob),
	}
	svc.tasks = newImportTaskManager(st, client, svc.ReclusterFaces)
	if endpoint, err := st.GetSetting(context.Background(), SettingHFEndpoint); err == nil {
		if value, err := normalizeHFEndpoint(endpoint); err == nil {
			setManagerHFEndpoint(manager, value)
		}
	}
	return svc
}

func setManagerHFEndpoint(manager LocalServiceManager, endpoint string) {
	setter, ok := manager.(hfEndpointSetter)
	if !ok {
		return
	}
	setter.SetHFEndpoint(endpoint)
}

// GetSetting 读取本机设置。
func (s *Service) GetSetting(ctx context.Context, key string) (string, error) {
	return s.store.GetSetting(ctx, key)
}

// SetSetting 写入本机设置。
func (s *Service) SetSetting(ctx context.Context, key, value string) error {
	return s.store.SetSetting(ctx, key, value)
}

// HFEndpoint 返回当前保存的模型下载端点；空串表示直连 Hugging Face。
func (s *Service) HFEndpoint(ctx context.Context) (string, error) {
	value, err := s.store.GetSetting(ctx, SettingHFEndpoint)
	if err != nil {
		return "", err
	}
	return normalizeHFEndpoint(value)
}

// SetHFEndpoint 校验并保存模型下载端点。非空值会覆盖 sidecar 继承的 HF_ENDPOINT，
// 但只对下次启动的 sidecar 生效。
func (s *Service) SetHFEndpoint(ctx context.Context, endpoint string) error {
	value, err := normalizeHFEndpoint(endpoint)
	if err != nil {
		return err
	}
	if err := s.store.SetSetting(ctx, SettingHFEndpoint, value); err != nil {
		return err
	}
	setManagerHFEndpoint(s.manager, value)
	return nil
}

func normalizeHFEndpoint(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("镜像地址必须是 http 或 https URL")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("镜像地址不能包含用户名或密码")
	}
	return strings.TrimRight(value, "/"), nil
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
			Path:     meta.Path,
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

// UserFileData 是读取工具返回给 agent 的文本内容。
type UserFileData struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
}

// ReadUserFile 读取当前会话目录内的文本文件。
func (s *Service) ReadUserFile(ctx context.Context, sessionID, rawSource string) (UserFileData, error) {
	dir, err := s.store.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileData{}, err
	}
	source, err := resolveUserPath(dir, rawSource)
	if err != nil {
		return UserFileData{}, err
	}
	return readUserFileFromPath(source, rawSource)
}

// ReadUserFileAnywhere 按用户明确给出的路径读取文本文件。
// 相对路径按进程工作目录解析；以 ~ 开头的路径按当前用户主目录展开。
func (s *Service) ReadUserFileAnywhere(_ context.Context, rawSource string) (UserFileData, error) {
	source, err := resolveAnyUserPath(rawSource)
	if err != nil {
		return UserFileData{}, err
	}
	return readUserFileFromPath(source, rawSource)
}

func readUserFileFromPath(source, rawSource string) (UserFileData, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/app: 读取文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileData{}, fmt.Errorf("ark/app: 只能读取普通文件：%s", rawSource)
	}
	if info.Size() > int64(store.MaxArtifactSize) {
		return UserFileData{}, fmt.Errorf("ark/app: 文件超过 %d 字节上限", store.MaxArtifactSize)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/app: 读取文件失败：%w", err)
	}
	return UserFileData{Path: source, Content: string(data), Size: int64(len(data))}, nil
}

// WriteUserFile 是当前会话目录内唯一的用户文件写入门面。
// rawTarget 可以是相对路径，也可以是落在当前会话目录内的绝对路径。
func (s *Service) WriteUserFile(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	dir, err := s.store.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
}

// WriteUserFileInHome 按用户明确给出的绝对路径或 ~/ 路径写文件，
// 目标必须落在当前用户主目录内；相对路径按进程工作目录解析，同样受主目录约束。
func (s *Service) WriteUserFileInHome(_ context.Context, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	target, err := resolveAnyUserPath(rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if err := ensureWriteInHome(target); err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
}

// EnsureUserPathInHome 校验用户给出的绝对路径或 ~/ 路径位于当前用户主目录内，
// 与 WriteUserFileInHome 同一套解析与边界规则（含符号链接展开）。
// 供先读后写的操作在读之前就拒绝越界路径，避免读到主目录外内容后写入才失败。
func EnsureUserPathInHome(raw string) error {
	target, err := resolveAnyUserPath(raw)
	if err != nil {
		return err
	}
	return ensureWriteInHome(target)
}

// ensureWriteInHome 校验写目标位于当前用户主目录内，拒绝主目录之外的路径。
// resolveAnyUserPath 已把父目录解析为真实路径（展开符号链接），这里对主目录
// 做同样的展开后再比较，防止 ~/link -> /etc 这类符号链接逃逸出主目录。
func ensureWriteInHome(target string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("ark/app: 获取用户主目录失败：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	home = filepath.Clean(home)
	dir := filepath.Dir(target)
	if dir == home || strings.HasPrefix(dir, home+string(filepath.Separator)) {
		return nil
	}
	return fmt.Errorf("ark/app: 只能写入用户主目录内的文件：%s", target)
}

func resolveAnyUserPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00") {
		return "", errors.New("ark/app: 文件路径不能为空或包含 NUL")
	}
	expanded, err := expandUserHome(raw)
	if err != nil {
		return "", err
	}
	target := filepath.Clean(expanded)
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	parent, err := resolveExistingDir(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	target = filepath.Join(parent, filepath.Base(abs))
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("ark/app: 目标是符号链接：%s", raw)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return target, nil
}

func expandUserHome(raw string) (string, error) {
	if raw != "~" && !strings.HasPrefix(raw, "~/") {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ark/app: 展开 ~ 失败：%w", err)
	}
	if raw == "~" {
		return home, nil
	}
	return filepath.Join(home, strings.TrimPrefix(raw, "~/")), nil
}

func writeUserFileToTarget(target, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	if src == nil {
		return UserFileResult{}, errors.New("ark/app: 写入内容不能为空")
	}
	if info, err := os.Lstat(target); err == nil {
		if info.IsDir() {
			return UserFileResult{}, fmt.Errorf("ark/app: 目标路径是目录：%s", rawTarget)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return UserFileResult{}, fmt.Errorf("ark/app: 目标是符号链接：%s", rawTarget)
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
	VLMModel       string      `json:"vlmModel"`       // 固定 4B；字段保留给旧状态读取，不提供切换设置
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

// MemoryCount 返回记忆库里的照片数；读取失败时按 0 处理。
func (s *Service) MemoryCount() int64 {
	n, _ := s.store.CountPhotos(context.Background())
	return n
}

// ListMemories 返回全部记忆，供记忆页的时间轴等浏览视图使用。
func (s *Service) ListMemories(ctx context.Context) ([]store.Photo, error) {
	return s.store.ListPhotos(ctx)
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

// SetPhotoPeople 替换一条记忆关联的人物。
func (s *Service) SetPhotoPeople(ctx context.Context, itemID int64, names []string) error {
	return s.store.SetPhotoPeople(ctx, itemID, names)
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

// MemoriesForPerson 返回某位人物关联的全部照片。
func (s *Service) MemoriesForPerson(ctx context.Context, name string) ([]store.Photo, error) {
	return s.store.QueryPhotosByPerson(ctx, name)
}

// Search 用问句检索照片库：按查询优先级向量化，再做 sqlite-vec KNN。
// 与 agent.SearchPhotos 走的是同一条路径（查询带任务说明，文档不带），
// 这里不复用 agent 包是因为 agent 依赖 app，反向引用会形成循环。
//
// 本地服务没有运行时返回包装了 ErrSidecarUnavailable 的错误。
func (s *Service) Search(ctx context.Context, query string, limit int) ([]store.Photo, error) {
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

// SidecarMemory 返回 sidecar 进程的实时内存快照。
func (s *Service) SidecarMemory(ctx context.Context) (sidecar.MemoryStats, error) {
	if s == nil || s.client == nil {
		return sidecar.MemoryStats{}, ErrSidecarUnavailable
	}
	return s.client.MemoryStats(ctx)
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
		seen, err := s.store.HasPhotoOriginPath(ctx, path)
		switch {
		case err != nil:
			progress.Error = err.Error()
		case seen:
			// 已经导入过的文件不再处理，避免同一条记忆出现两次。
			progress.State = ImportSkipped
		default:
			var item store.Photo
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

// RebuildVectorIndex 显式重建全库向量索引（嵌入模型锁定，这是唯一允许的更换入口）。
func (s *Service) RebuildVectorIndex() error { return ErrNotImplemented }

// ListLocalModels 返回内置模型的展示状态。服务不可用时保留最后一次已知状态，
// 只把运行时状态改成 unloaded，避免把已下载模型误显示为未下载。
func (s *Service) ListLocalModels(ctx context.Context) ([]LocalModelView, error) {
	var infos []sidecar.ModelInfo
	var err error
	if s.client != nil {
		infos, err = s.client.ListModels(ctx)
	} else {
		err = ErrSidecarUnavailable
	}
	ready := s.localServiceReady()
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if err != nil {
		return s.cachedLocalModelsLocked(ready), nil
	}
	byID := make(map[string]sidecar.ModelInfo, len(infos))
	for _, info := range infos {
		byID[info.ID] = info
	}
	catalog := localmodels.All()
	views := make([]LocalModelView, 0, len(catalog))
	for i, descriptor := range catalog {
		info, found := byID[descriptor.ID]
		view := newLocalModelView(descriptor, info, found)
		view.GroupFirst = i == 0 || catalog[i-1].GroupLabel != descriptor.GroupLabel
		view = effectiveLocalModelView(view, ready)
		views = append(views, view)
	}
	s.localModels = append([]LocalModelView(nil), views...)
	return append([]LocalModelView(nil), views...), nil
}

// DownloadLocalModel 创建下载任务并返回 job_id。
func (s *Service) DownloadLocalModel(ctx context.Context, modelID string) (string, error) {
	descriptor, ok := localmodels.Get(modelID)
	if !ok {
		return "", fmt.Errorf("未知的本地模型：%s", modelID)
	}
	if !descriptor.Downloadable() {
		return "", fmt.Errorf("模型 %s 不可下载：%s", modelID, descriptor.Reason)
	}
	jobID, err := s.client.DownloadModel(ctx, modelID)
	if err != nil {
		return "", err
	}
	s.localMu.Lock()
	s.localJobs[jobID] = LocalDownloadJob{JobID: jobID, ModelID: modelID, Status: "downloading"}
	s.localMu.Unlock()
	return jobID, nil
}

// LocalDownloadJob 返回一次下载任务的状态；服务短暂不可用时回落到缓存。
func (s *Service) LocalDownloadJob(ctx context.Context, jobID string) (LocalDownloadJob, error) {
	job, err := s.client.DownloadJob(ctx, jobID)
	ready := s.localServiceReady()
	if err == nil {
		cached := LocalDownloadJob{
			JobID: job.JobID, ModelID: job.ModelID, Status: job.Status, Error: job.Error,
			Progress: job.Progress, DownloadedBytes: job.DownloadedBytes, TotalBytes: job.TotalBytes,
		}
		cached = effectiveLocalDownloadJob(cached, ready)
		s.localMu.Lock()
		s.localJobs[jobID] = cached
		s.localMu.Unlock()
		return cached, nil
	}
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if cached, ok := s.localJobs[jobID]; ok {
		return effectiveLocalDownloadJob(cached, ready), nil
	}
	return LocalDownloadJob{}, err
}

// CancelLocalDownload 取消一次下载；已完整下载的文件保留，可再次下载续传。
func (s *Service) CancelLocalDownload(ctx context.Context, jobID string) error {
	job, err := s.client.CancelDownload(ctx, jobID)
	if err != nil {
		return err
	}
	s.localMu.Lock()
	s.localJobs[jobID] = LocalDownloadJob{
		JobID: job.JobID, ModelID: job.ModelID, Status: job.Status, Error: job.Error,
		Progress: job.Progress, DownloadedBytes: job.DownloadedBytes, TotalBytes: job.TotalBytes,
	}
	s.localMu.Unlock()
	return nil
}

// RefreshLocalDownloadJobs 轮询所有已跟踪任务的真实状态，供界面定时调用。
func (s *Service) RefreshLocalDownloadJobs(ctx context.Context) {
	s.localMu.Lock()
	ids := make([]string, 0, len(s.localJobs))
	for id := range s.localJobs {
		ids = append(ids, id)
	}
	s.localMu.Unlock()
	for _, id := range ids {
		_, _ = s.LocalDownloadJob(ctx, id)
	}
}

// LocalDownloadJobs 返回当前已跟踪的下载任务。
func (s *Service) LocalDownloadJobs() map[string]LocalDownloadJob {
	ready := s.localServiceReady()
	s.localMu.Lock()
	defer s.localMu.Unlock()
	jobs := make(map[string]LocalDownloadJob, len(s.localJobs))
	for id, job := range s.localJobs {
		jobs[id] = effectiveLocalDownloadJob(job, ready)
	}
	return jobs
}

func (s *Service) localServiceReady() bool {
	// NewService 的 client 约定指向运行中的本地服务；没有守护器时按就绪处理。
	if s.manager == nil {
		return true
	}
	return s.manager.State() == sidecar.StateReady
}

func effectiveLocalDownloadJob(job LocalDownloadJob, ready bool) LocalDownloadJob {
	job.Status = effectiveDownloadStatus(job.Status, ready)
	if job.Status == DownloadInterrupted && job.Error == "" {
		job.Error = "本地服务已停止，下载已中断"
	}
	return job
}

func effectiveDownloadStatus(status string, ready bool) string {
	if ready || status != "downloading" {
		return status
	}
	return DownloadInterrupted
}

func effectiveLocalModelView(view LocalModelView, ready bool) LocalModelView {
	view.DownloadStatus = effectiveDownloadStatus(view.DownloadStatus, ready)
	if ready {
		return view
	}
	// 本地服务停止后 sidecar 可能还在优雅退出窗口内返回旧清单；运行时状态不能
	// 再沿用，否则会出现左侧“已停止”、右侧“运行中”的不一致。
	view.Loaded = false
	if view.RuntimeStatus != "unsupported" {
		view.RuntimeStatus = "unloaded"
	}
	return view
}

// StartLocalService 启动本地模型服务，并阻塞到健康检查通过。
func (s *Service) StartLocalService(ctx context.Context) error {
	if s.manager == nil {
		return errors.New("本地服务守护器未配置")
	}
	return s.manager.Start(ctx)
}

// StopLocalService 优雅停止本地模型服务。
func (s *Service) StopLocalService() error {
	if s.manager == nil {
		return errors.New("本地服务守护器未配置")
	}
	return s.manager.Stop(5 * time.Second)
}

// RestartLocalService 先停止再启动本地模型服务。
func (s *Service) RestartLocalService(ctx context.Context) error {
	if err := s.StopLocalService(); err != nil {
		return err
	}
	return s.StartLocalService(ctx)
}

// LocalServiceStatus 原子返回本地模型服务的状态与错误。
func (s *Service) LocalServiceStatus() (sidecar.State, error) {
	if s.manager == nil {
		return sidecar.StateStopped, nil
	}
	return s.manager.Status()
}

// LocalServiceState 返回本地模型服务的进程状态。
func (s *Service) LocalServiceState() sidecar.State {
	state, _ := s.LocalServiceStatus()
	return state
}

// LocalServiceError 返回最近一次启动失败或进程退出错误。
func (s *Service) LocalServiceError() error {
	_, err := s.LocalServiceStatus()
	return err
}

// LoadLocalModel 按需加载一个模型。
func (s *Service) LoadLocalModel(ctx context.Context, modelID string) error {
	descriptor, ok := localmodels.Get(modelID)
	if !ok {
		return fmt.Errorf("未知的本地模型：%s", modelID)
	}
	if !descriptor.Loadable() {
		return fmt.Errorf("模型 %s 不可运行：%s", modelID, descriptor.Reason)
	}
	return s.client.LoadModel(ctx, modelID)
}

// UnloadLocalModel 卸载一个按需模型。
func (s *Service) UnloadLocalModel(ctx context.Context, modelID string) error {
	if _, ok := localmodels.Get(modelID); !ok {
		return fmt.Errorf("未知的本地模型：%s", modelID)
	}
	return s.client.UnloadModel(ctx, modelID)
}

func newLocalModelView(descriptor localmodels.Descriptor, info sidecar.ModelInfo, found bool) LocalModelView {
	view := LocalModelView{
		ID:              descriptor.ID,
		Kind:            descriptor.Kind,
		Group:           descriptor.Group,
		GroupLabel:      descriptor.GroupLabel,
		Label:           descriptor.Label,
		Description:     descriptor.Description,
		Repo:            descriptor.Repo,
		DetailURL:       descriptor.DetailURL(),
		DetailLabel:     descriptor.DetailLabel(),
		DetailPrefix:    descriptor.DetailPrefix(),
		Reason:          descriptor.Reason,
		Memory:          descriptor.Memory,
		MemoryMinGB:     descriptor.MemoryMinGB,
		MemoryMaxGB:     descriptor.MemoryMaxGB,
		Default:         descriptor.Default,
		Selectable:      descriptor.Selectable,
		Pinned:          descriptor.Pinned,
		RequiresReindex: descriptor.RequiresReindex,
		Enabled:         descriptor.Enabled,
		Downloadable:    descriptor.Downloadable(),
		Loadable:        descriptor.Loadable(),
		DownloadStatus:  "unknown",
		RuntimeStatus:   "unloaded",
	}
	if descriptor.Kind == "asr" {
		view.RuntimeStatus = "unsupported"
	}
	if !found {
		return view
	}
	view.Downloaded = info.Downloaded
	view.Loaded = info.Loaded
	if info.DownloadStatus != "" {
		view.DownloadStatus = info.DownloadStatus
	} else if info.Downloaded {
		view.DownloadStatus = "downloaded"
	}
	if info.RuntimeStatus != "" {
		view.RuntimeStatus = info.RuntimeStatus
	} else if info.Loaded {
		view.RuntimeStatus = "loaded"
	}
	return view
}

func (s *Service) cachedLocalModelsLocked(ready bool) []LocalModelView {
	catalog := localmodels.All()
	cached := make(map[string]LocalModelView, len(s.localModels))
	for _, view := range s.localModels {
		cached[view.ID] = view
	}
	modelsDir, _ := sidecar.ModelsDir()
	views := make([]LocalModelView, 0, len(catalog))
	for i, descriptor := range catalog {
		view := newLocalModelView(descriptor, sidecar.ModelInfo{}, false)
		view.GroupFirst = i == 0 || catalog[i-1].GroupLabel != descriptor.GroupLabel
		old, hasOld := cached[descriptor.ID]
		if hasOld && old.DownloadStatus != "" && old.DownloadStatus != "unknown" {
			// sidecar 曾经报告过状态时，保留最后一次已知结果。
			view.Downloaded = old.Downloaded
			view.DownloadStatus = old.DownloadStatus
		} else if descriptor.DownloadedAt(modelsDir) {
			// 冷启动时没有缓存，直接按本地权重目录判定磁盘事实。
			view.Downloaded = true
			view.DownloadStatus = "downloaded"
		}
		view = effectiveLocalModelView(view, ready)
		views = append(views, view)
	}
	return views
}
