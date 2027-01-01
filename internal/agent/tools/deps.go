package tools

import (
	"context"
	"io"
	"time"

	"google.golang.org/adk/v2/artifact"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

// 这里的接口由工具层（消费方）按实际用到的能力定义：生产服务按方法集自动满足，
// 测试可以只注入替身，不必构造完整的服务实例。

// PhotoQueries 是照片类工具需要的查询能力。
type PhotoQueries interface {
	Search(ctx context.Context, query string, limit int) ([]domain.Photo, error)
	QueryPhotoTimeline(ctx context.Context, start, end time.Time) ([]domain.Photo, error)
	PhotosForPerson(ctx context.Context, name string) ([]domain.Photo, error)
	ListPhotos(ctx context.Context) ([]domain.Photo, error)
	ListPeople(ctx context.Context) ([]domain.Person, error)
}

// OwnerLookup 解析 USER.md 绑定的本人。
type OwnerLookup interface {
	OwnerPersonID() (int64, bool)
}

// FileAccess 是会话目录与用户文件路径的解析和读写能力。
type FileAccess interface {
	SessionDir(sessionID string) (string, error)
	ResolveUserFilePath(sessionID, raw string) (service.UserFilePath, error)
	ReadUserFilePath(resolved service.UserFilePath, startLine, limit int) (service.UserFileData, error)
	ReadUserFileAnywhere(ctx context.Context, rawSource string) (service.UserFileData, error)
	WriteUserFilePath(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (service.UserFileResult, error)
}

// PersonalFiles 是 IDENTITY.md / SOUL.md / USER.md / MEMORY.md 的读写能力。
type PersonalFiles interface {
	Path(file contextfiles.File) string
	Read(file contextfiles.File) (string, error)
	Write(file contextfiles.File, content string) error
}

// SettingsReader 读取本机设置项。
type SettingsReader interface {
	GetSetting(ctx context.Context, key string) (string, error)
}

// ImportTasks 是导入任务的创建、查询、取消与重试能力。
type ImportTasks interface {
	CreateImportTask(ctx context.Context, paths []string, source service.ImportSource, opts service.ImportOptions) (service.ImportTask, error)
	GetImportTask(ctx context.Context, id string) (service.ImportTask, []service.ImportTaskItem, error)
	ListImportTasks(ctx context.Context, limit int) ([]service.ImportTask, error)
	CancelImportTask(ctx context.Context, id string) error
	RetryImportTask(ctx context.Context, id string, itemIDs []int64) error
}

// ArtifactQueries 是生成物列表与版本查询能力。
type ArtifactQueries interface {
	List(ctx context.Context, req *artifact.ListRequest) (*artifact.ListResponse, error)
	Versions(ctx context.Context, req *artifact.VersionsRequest) (*artifact.VersionsResponse, error)
	GetArtifactVersion(ctx context.Context, req *artifact.GetArtifactVersionRequest) (*artifact.GetArtifactVersionResponse, error)
}

// PhotoDeps 是照片工具的依赖。
type PhotoDeps struct {
	Photos   PhotoQueries
	Owners   OwnerLookup
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// FileDeps 是文件工具与目录检索工具的依赖。
type FileDeps struct {
	Files    FileAccess
	Personal PersonalFiles
	Paths    config.Paths
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// CommandDeps 是命令工具的依赖。
type CommandDeps struct {
	Files    FileAccess
	Paths    config.Paths
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// MemoryDeps 是长期记忆工具的依赖。
type MemoryDeps struct {
	Personal PersonalFiles
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// ImageDeps 是图片生成工具的依赖。
type ImageDeps struct {
	Files    FileAccess
	Settings SettingsReader
	Paths    config.Paths
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// ImportTaskDeps 是导入任务工具的依赖。
type ImportTaskDeps struct {
	Imports  ImportTasks
	Approval *approval.Guard
	Policy   arktool.PolicyProvider
}

// ArtifactDeps 是生成物工具的依赖。
type ArtifactDeps struct {
	Artifacts ArtifactQueries
	Approval  *approval.Guard
	Policy    arktool.PolicyProvider
}
