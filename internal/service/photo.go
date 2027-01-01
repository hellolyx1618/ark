package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
)

// Embedder 把文本变成查询向量（由 sidecar 的 /embed 在线队列提供）。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// QueryEmbedder 把 sidecar 客户端用作 Embedder：始终按查询优先级向量化，
// 也就是用户的提问会带上查询指令，并且优先于建库写入。
type QueryEmbedder struct {
	Client *sidecar.Client
}

// Embed 以查询优先级把文本变成向量。
func (q QueryEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if q.Client == nil {
		return nil, ErrSidecarUnavailable
	}
	return q.Client.Embed(ctx, texts, sidecar.PriorityQuery)
}

const (
	// DefaultSearchLimit 是未指定 limit 时的照片检索条数。
	DefaultSearchLimit = 10
	// MaxSearchLimit 是单次照片检索允许的最大条数。
	MaxSearchLimit = 50
)

// ErrInvalidSearchArgs 表示照片检索的问句或条数不合法。
var ErrInvalidSearchArgs = errors.New("ark/service: 照片检索参数不合法")

// ErrOriginalsDirMissing 表示照片来自临时来源，但尚未配置持久原件目录。
var ErrOriginalsDirMissing = errors.New("ark/service: 未配置照片原件目录")

// PhotoService 是照片、人物与人脸的用例层：负责检索时的向量化、条数策略与相关性过滤，
// 以及缩略图和人脸聚类等需要本地模型服务的照片能力。数据访问由 store.PhotoStore 承担。
type PhotoService struct {
	photos *store.PhotoStore
	client *sidecar.Client
	emb    Embedder

	originalsDir string
}

// NewPhotoService 创建照片服务。client 为空时缩略图与人脸聚类不可用；emb 为空且提供了
// client 时，检索默认使用按查询优先级向量化的 sidecar 客户端。
func NewPhotoService(photos *store.PhotoStore, client *sidecar.Client, emb Embedder) *PhotoService {
	if emb == nil && client != nil {
		emb = QueryEmbedder{Client: client}
	}
	return &PhotoService{photos: photos, client: client, emb: emb}
}

// SetOriginalsDir 配置临时来源照片的持久副本目录。为空时，稳定来源照常入库，
// 临时来源会报错而不是把随时可能消失的路径写进媒体库。
func (s *PhotoService) SetOriginalsDir(dir string) {
	if s == nil {
		return
	}
	s.originalsDir = strings.TrimSpace(dir)
}

// PrepareOrigin 把临时来源复制到持久原件目录；稳定来源原样返回。
func (s *PhotoService) PrepareOrigin(path string) (string, error) {
	if s == nil || strings.TrimSpace(path) == "" || !isEphemeral(path) {
		return path, nil
	}
	if s.originalsDir == "" {
		return "", fmt.Errorf("%w：%s", ErrOriginalsDirMissing, path)
	}
	if within(path, s.originalsDir) {
		return path, nil
	}
	copied, err := stash(path, s.originalsDir)
	if err != nil {
		return "", fmt.Errorf("ark/service: 复制临时照片原件：%w", err)
	}
	return copied, nil
}

// PhotoThumb 让 sidecar 把本地照片解成 JPEG 缩略图，用于显示 HEIC 等格式。
func (s *PhotoService) PhotoThumb(ctx context.Context, path string, maxSide int) ([]byte, error) {
	if s == nil || s.client == nil {
		return nil, ErrSidecarUnavailable
	}
	return s.client.Thumb(ctx, sidecar.ThumbRequest{Path: path, MaxSide: maxSide})
}

// PhotoCount 返回媒体库里的照片数；读取失败时按 0 处理。
func (s *PhotoService) PhotoCount() int64 {
	n, _ := s.photos.CountPhotos(context.Background())
	return n
}

// ListPhotos 返回全部照片，供媒体页的时间轴等浏览视图使用。
func (s *PhotoService) ListPhotos(ctx context.Context) ([]domain.Photo, error) {
	return s.photos.ListPhotos(ctx)
}

// SetPhotosFavorite 设置或取消这些照片的收藏标记。
func (s *PhotoService) SetPhotosFavorite(ctx context.Context, ids []int64, favorite bool) error {
	return s.photos.SetPhotosFavorite(ctx, ids, favorite)
}

// TrashPhotos 把照片移入最近删除（只写媒体库标记，不删除原文件）。
func (s *PhotoService) TrashPhotos(ctx context.Context, ids []int64) error {
	return s.photos.TrashPhotos(ctx, ids)
}

// RestorePhotos 把最近删除里的照片恢复到媒体库。
func (s *PhotoService) RestorePhotos(ctx context.Context, ids []int64) error {
	return s.photos.RestorePhotos(ctx, ids)
}

// ListTrashedPhotos 返回最近删除里的照片。
func (s *PhotoService) ListTrashedPhotos(ctx context.Context) ([]domain.Photo, error) {
	return s.photos.ListTrashedPhotos(ctx)
}

// ListPeople 返回人物页可见的人物。
func (s *PhotoService) ListPeople(ctx context.Context) ([]domain.Person, error) {
	return s.photos.ListPeople(ctx)
}

// ListIgnoredPeople 返回被忽略的人物，供人物页的“已忽略”列表恢复。
func (s *PhotoService) ListIgnoredPeople(ctx context.Context) ([]domain.Person, error) {
	return s.photos.ListIgnoredPeople(ctx)
}

// AddPerson 手动创建一位人物，返回新人物 ID。
func (s *PhotoService) AddPerson(ctx context.Context, name string) (int64, error) {
	return s.photos.AddPerson(ctx, name)
}

// RenamePerson 修改人物名称；改名后所有关联记忆与筛选器都会跟着更新。
func (s *PhotoService) RenamePerson(ctx context.Context, id int64, name string) error {
	return s.photos.RenamePerson(ctx, id, name)
}

// IgnorePerson 忽略或恢复一位人物。
func (s *PhotoService) IgnorePerson(ctx context.Context, id int64, ignored bool) error {
	return s.photos.IgnorePerson(ctx, id, ignored)
}

// MergePeopleWithUndo 合并人物并返回可撤销的快照。
func (s *PhotoService) MergePeopleWithUndo(ctx context.Context, fromIDs []int64, toID int64) (*domain.PeopleMergeUndo, error) {
	return s.photos.MergePeopleWithUndo(ctx, fromIDs, toID)
}

// UndoPeopleMerge 撤销刚才的合并。
func (s *PhotoService) UndoPeopleMerge(ctx context.Context, undo *domain.PeopleMergeUndo) error {
	return s.photos.UndoPeopleMerge(ctx, undo)
}

// MergePeople 把若干人物合并到目标人物。
func (s *PhotoService) MergePeople(ctx context.Context, fromIDs []int64, toID int64) error {
	return s.photos.MergePeople(ctx, fromIDs, toID)
}

// SetPhotoPeople 替换一张照片关联的人物。
func (s *PhotoService) SetPhotoPeople(ctx context.Context, itemID int64, names []string) error {
	return s.photos.SetPhotoPeople(ctx, itemID, names)
}

// ReclusterFaces 对全库人脸向量重新聚类，并回填人物关联。
// 没有人脸时返回空结果；版本混用直接报错；本地服务不可用时返回包装了 ErrSidecarUnavailable 的错误。
func (s *PhotoService) ReclusterFaces(ctx context.Context) (domain.ReclusterResult, error) {
	var result domain.ReclusterResult
	faces, err := s.photos.ListFaceEmbeddings(ctx)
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
	if s.client == nil {
		return result, ErrSidecarUnavailable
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
	assignments := make([]domain.FaceAssignment, len(faces))
	for i, cluster := range clusters {
		if cluster < 0 {
			return result, fmt.Errorf("人脸聚类返回了无效簇编号 %d", cluster)
		}
		assignments[i] = domain.FaceAssignment{FaceID: faces[i].ID, ClusterID: int64(cluster)}
	}
	result, err = s.photos.ApplyFaceClusters(ctx, assignments)
	if err != nil {
		return domain.ReclusterResult{}, err
	}
	return result, nil
}

// PhotosForPerson 返回某位人物关联的全部照片。
func (s *PhotoService) PhotosForPerson(ctx context.Context, name string) ([]domain.Photo, error) {
	return s.photos.QueryPhotosByPerson(ctx, name)
}

// QueryPhotoTimeline 返回时间范围内的照片，按时间升序。
func (s *PhotoService) QueryPhotoTimeline(ctx context.Context, start, end time.Time) ([]domain.Photo, error) {
	return s.photos.QueryPhotoTimeline(ctx, start, end)
}

// HasPhotoOriginPath 报告某个源文件是否已经入库，供导入流程跳过处理过的文件。
func (s *PhotoService) HasPhotoOriginPath(ctx context.Context, originPath string) (bool, error) {
	return s.photos.HasPhotoOriginPath(ctx, originPath)
}

// Search 用问句检索照片库：校验问句与条数，按查询优先级向量化，再做 sqlite-vec KNN。
// 界面和 Agent 工具走同一条路径；本地服务没有运行时返回包装了 ErrSidecarUnavailable 的错误。
func (s *PhotoService) Search(ctx context.Context, query string, limit int) ([]domain.Photo, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, ErrInvalidSearchArgs
	}
	if limit == 0 {
		limit = DefaultSearchLimit
	}
	if limit < 0 || limit > MaxSearchLimit {
		return nil, fmt.Errorf("%w：limit 应在 1 到 %d 之间，实际 %d", ErrInvalidSearchArgs, MaxSearchLimit, limit)
	}
	if s.client != nil {
		if _, err := s.client.Health(ctx); err != nil {
			return nil, fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
		}
	}
	if s.emb == nil {
		return nil, ErrSidecarUnavailable
	}
	vectors, err := s.emb.Embed(ctx, []string{query})
	if err != nil {
		return nil, fmt.Errorf("问句向量化失败：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != domain.EmbeddingDim {
		return nil, fmt.Errorf("嵌入服务应返回 1 个 %d 维向量，实际得到 %d 个", domain.EmbeddingDim, len(vectors))
	}
	return s.photos.SearchPhotosRelevant(ctx, vectors[0], limit)
}

// PhotoHits 把照片库记录转成给模型看的精简命中。
func PhotoHits(items []domain.Photo) []domain.PhotoHit {
	out := make([]domain.PhotoHit, 0, len(items))
	for _, it := range items {
		hit := domain.PhotoHit{
			ID:         it.ID,
			Caption:    it.Caption,
			PlaceName:  it.PlaceName,
			People:     it.People,
			OriginPath: it.OriginPath,
		}
		if it.TsStart != nil {
			hit.TsStart = it.TsStart.Local().Format("2006-01-02 15:04")
		}
		out = append(out, hit)
	}
	return out
}
