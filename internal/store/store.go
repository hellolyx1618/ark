// Package store 是媒体库的存储层：SQLite（元数据）+ sqlite-vec（向量检索）。
package store

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/idutil"

	_ "modernc.org/sqlite"     // 驱动锁定：纯 Go、无 cgo（见 docs/design.md §4）
	_ "modernc.org/sqlite/vec" // sqlite-vec：空导入自动注册 vec0；代价是不可用 RegisterPageCache
)

//go:embed schema.sql
var schemaFS embed.FS

// EmbeddingDim 是锁定的向量维度（Qwen3-Embedding-0.6B-4bit-DWQ）。
// 嵌入模型一旦建库不可更换：维度或向量空间变化意味着全库重建。
const EmbeddingDim = 1024

// MaxRelevantDistance 是语义检索可接受的最大 L2 距离，按锁定模型的真实向量标定：
// 有效问句约 0.97~1.06，问候和无关问句约 1.16~1.25。
const MaxRelevantDistance = 1.10

// FaceEmbeddingDim 是锁定的 ArcFace 向量维度（insightface buffalo_l）。
// 人脸模型一旦建库不可更换：维度变化意味着全库重新提取人脸向量。
const FaceEmbeddingDim = 512

// FaceEmbeddingModelVersion 是当前人脸向量的模型版本，聚类时禁止混用。
const FaceEmbeddingModelVersion = "insightface-buffalo_l-v1"

// ErrNotImplemented 表示该方法在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/store: 尚未实现（当前为框架骨架）")

// ErrBadVector 表示向量的维度与锁定的 EmbeddingDim 不一致。
// 向量空间一旦建库不可更换：遇到维度不符的向量应报错，而不是写入后检索不到。
var ErrBadVector = fmt.Errorf("ark/store: 向量维度应为 %d", EmbeddingDim)

// Store 封装到 ark.db 的连接、agent 工作区根目录和生成物版本快照根目录。
type Store struct {
	db            *sql.DB
	workspaceRoot string
	artifactRoot  string
}

// Open 打开（必要时创建）数据库并应用 schema。path 为文件路径，":memory:" 表示内存库。
// 文件库默认使用 ~/MyArk 作为 agent 工作区根目录；内存库不自动创建目录。
func Open(path string) (*Store, error) {
	root := ""
	if path != ":memory:" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ark/store: 读取用户目录：%w", err)
		}
		root = filepath.Join(home, "MyArk")
	}
	return openStore(path, root)
}

// OpenWithWorkspaceRoot 用显式 agent 工作区根目录打开数据库，主要给测试使用。
func OpenWithWorkspaceRoot(path, root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("ark/store: 工作区根目录不能为空")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 解析工作区根目录：%w", err)
	}
	return openStore(path, abs)
}

func openStore(path, root string) (*Store, error) {
	artifactRoot := ""
	if path != ":memory:" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("ark/store: 解析数据库路径：%w", err)
		}
		artifactRoot = filepath.Join(filepath.Dir(abs), "artifacts")
	} else if root != "" {
		artifactRoot = filepath.Join(root, ".artifacts")
	}

	// 单连接：读写在应用内串行，不会出现"数据库被锁"；几千条照片的量级下这不是瓶颈。
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	if path == ":memory:" {
		dsn = "file::memory:?_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 打开数据库：%w", err)
	}
	db.SetMaxOpenConns(1)
	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		db.Close()
		return nil, err
	}
	schemaSQL := string(schema)
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("ark/store: 应用 schema：%w", err)
	}
	if err := migrateArtifactTable(db, schemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{db: db, workspaceRoot: root, artifactRoot: artifactRoot}
	if err := st.migrateLegacyArtifactFiles(); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

// WorkspaceDir 返回并创建 sessionID 对应的会话目录。
func (s *Store) WorkspaceDir(sessionID string) (string, error) {
	return s.ensureWorkspaceDir(context.Background(), sessionID)
}

// DeleteSessionWorkspace 删除会话目录映射、生成物索引和整个会话目录。
// 未配置工作区根目录的内存库没有可删除的目录，直接返回 nil。
func (s *Store) DeleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if s == nil || s.workspaceRoot == "" {
		return nil
	}
	return s.deleteSessionWorkspace(ctx, sessionID)
}

// ArtifactService 返回管理生成物版本快照的 artifact.Service。
func (s *Store) ArtifactService() artifact.Service {
	return &diskArtifactService{store: s}
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// AddPhoto 写入一张照片及其向量，返回新照片的 ID。向量维度必须等于 EmbeddingDim。
func (s *Store) AddPhoto(ctx context.Context, photo Photo, vector []float32) (int64, error) {
	return s.AddPhotoWithFaces(ctx, photo, vector, nil)
}

// AddPhotoWithFaces 与 AddPhoto 相同，同时保存这张照片里检测到的人脸向量。
// 人脸也要么和照片一起写成功，要么一起失败，不留下半条记录。
func (s *Store) AddPhotoWithFaces(ctx context.Context, photo Photo, vector []float32, faces []Face) (int64, error) {
	if len(vector) != EmbeddingDim {
		return 0, ErrBadVector
	}
	for _, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return 0, errors.New("ark/store: 向量含有无效数值")
		}
	}
	for _, face := range faces {
		if _, err := faceBlob(face.Embedding); err != nil {
			return 0, err
		}
	}
	tags, err := json.Marshal(photo.Tags)
	if err != nil {
		return 0, err
	}
	var importItemID any
	if photo.ImportItemID > 0 {
		importItemID = photo.ImportItemID
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO source_photos
		(origin_path, ts_start, latitude, longitude, place_name,
		 caption, ocr_text, tags, caption_model,
		 import_task_id, import_item_id, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		nullable(photo.OriginPath), timeArg(photo.TsStart),
		floatArg(photo.Latitude), floatArg(photo.Longitude), nullable(photo.PlaceName),
		nullable(photo.Caption), nullable(photo.OCRText), string(tags), nullable(photo.CaptionModel),
		nullable(photo.ImportTaskID), importItemID)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 写入照片：%w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO source_photo_vec(photo_id, embedding) VALUES (?, ?)", id, vecText(vector)); err != nil {
		return 0, fmt.Errorf("ark/store: 写入向量：%w", err)
	}
	if err := setPhotoPeopleTx(ctx, tx, id, photo.People); err != nil {
		return 0, err
	}
	if err := insertPhotoFacesTx(ctx, tx, id, faces); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SearchPhotos 按查询向量做 KNN 语义检索，并回填对应的照片条目。
// 这是不带相关性阈值的基础查询，供端到端测试核对排序使用；limit 小于 1 时按 1 处理。
func (s *Store) SearchPhotos(ctx context.Context, queryVec []float32, limit int) ([]Photo, error) {
	return s.searchPhotos(ctx, queryVec, limit, math.Inf(1))
}

// SearchPhotosRelevant 与 SearchPhotos 相同，但会丢弃距离超过 MaxRelevantDistance 的结果。
// 面向用户的检索应使用这个方法，避免问候之类无关问句也命中最近的一张照片。
func (s *Store) SearchPhotosRelevant(ctx context.Context, queryVec []float32, limit int) ([]Photo, error) {
	return s.searchPhotos(ctx, queryVec, limit, MaxRelevantDistance)
}

// searchPhotos 是先取最近邻再按 ID 回填条目的两阶段查询。
func (s *Store) searchPhotos(ctx context.Context, queryVec []float32, limit int, maxDistance float64) ([]Photo, error) {
	if len(queryVec) != EmbeddingDim {
		return nil, ErrBadVector
	}
	limit = max(limit, 1)
	// 分两步查：先在向量表里找最近邻，再按 ID 取条目。vec0 的 KNN 查询只支持最简单的形式。
	rows, err := s.db.QueryContext(ctx,
		"SELECT photo_id, distance FROM source_photo_vec WHERE embedding MATCH ? ORDER BY distance LIMIT ?", vecText(queryVec), limit)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 向量检索：%w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var distance float64
		if err := rows.Scan(&id, &distance); err != nil {
			rows.Close()
			return nil, err
		}
		if math.IsNaN(distance) || distance > maxDistance {
			continue
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	// photosByIDs 不保证顺序，这里按检索得到的相似度顺序重排。
	slices.SortFunc(items, func(a, b Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// Photo 是一张照片（对应 source_photos 表）。
type Photo struct {
	ID           int64      `json:"id"`
	OriginPath   string     `json:"originPath,omitempty"`
	TsStart      *time.Time `json:"tsStart,omitempty"`
	Latitude     *float64   `json:"latitude,omitempty"`
	Longitude    *float64   `json:"longitude,omitempty"`
	PlaceName    string     `json:"placeName,omitempty"`
	Caption      string     `json:"caption,omitempty"`
	OCRText      string     `json:"ocrText,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	People       []string   `json:"people,omitempty"`
	CaptionModel string     `json:"captionModel,omitempty"`
	ImportTaskID string     `json:"importTaskId,omitempty"`
	ImportItemID int64      `json:"importItemId,omitempty"`
}

// Person 是人物页展示的一位人物。
type Person struct {
	ID                    int64  `json:"id"`
	Name                  string `json:"name"`
	Count                 int64  `json:"count"`
	RepresentativePhotoID int64  `json:"representativePhotoId"`
	RepresentativePath    string `json:"representativePath"`
	Ignored               bool   `json:"ignored,omitempty"`
}

// Face 是一张照片里检测到的人脸，保存向量、原始检测框与模型版本。
type Face struct {
	Embedding    []float32
	Box          [4]int // x, y, w, h
	ModelVersion string
}

// FaceEmbedding 是聚类时从库里读出的人脸向量及其 ID。
type FaceEmbedding struct {
	ID           int64
	PhotoID      int64
	PersonID     sql.NullInt64
	Embedding    []float32
	ModelVersion string
}

// FaceAssignment 是聚类结果：第 ID 张脸属于第 ClusterID 个簇。
type FaceAssignment struct {
	FaceID    int64
	ClusterID int64
}

// ReclusterResult 汇总一次重聚类的分组数与冲突情况。
type ReclusterResult struct {
	ClusterCount    int
	ConflictCount   int
	ConflictFaceIDs []int64
}

// Place 是一个去重后的地点及其照片数量。
type Place struct {
	PlaceName string  `json:"placeName"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Count     int64   `json:"count"`
}

// QueryPhotoTimeline 返回时间范围内的照片条目，按时间升序。
func (s *Store) QueryPhotoTimeline(ctx context.Context, start, end time.Time) ([]Photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM source_photos
		WHERE ts_start BETWEEN ? AND ?
		ORDER BY ts_start, id`, timeArg(&start), timeArg(&end))
	if err != nil {
		return nil, fmt.Errorf("ark/store: 按时间查询：%w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// QueryPlaces 返回与给定经纬度范围相交的地点聚合。
func (s *Store) QueryPlaces(ctx context.Context, minLat, minLng, maxLat, maxLng float64) ([]Place, error) {
	return nil, ErrNotImplemented
}

// QueryPhotosByPerson 返回与指定人物关联的照片条目，按时间倒序。
func (s *Store) QueryPhotosByPerson(ctx context.Context, person string) ([]Photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mi.id FROM source_photos mi
		JOIN source_people mp ON mp.photo_id = mi.id
		JOIN people p ON p.id = mp.person_id
		WHERE p.name = ? AND p.ignored = 0
		ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC`, person)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 按人物查询：%w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// CountPhotos 返回照片总数。
func (s *Store) CountPhotos(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM source_photos").Scan(&n); err != nil {
		return 0, fmt.Errorf("ark/store: 统计照片：%w", err)
	}
	return n, nil
}

// ListPhotos 按拍摄时间倒序列出全部照片；没有时间的排在后面，同时间的按 ID 倒序。
// 时间轴等浏览视图在这里取原始数据，再按界面需要的维度分组和筛选。
func (s *Store) ListPhotos(ctx context.Context) ([]Photo, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id FROM source_photos ORDER BY ts_start IS NULL, ts_start DESC, id DESC")
	if err != nil {
		return nil, fmt.Errorf("ark/store: 列出照片：%w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// HasPhotoOriginPath 报告某个源文件是否已经入库。导入前用它跳过处理过的文件，
// 同一张照片导入两次时不会产生两条记录。
func (s *Store) HasPhotoOriginPath(ctx context.Context, originPath string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM source_photos WHERE origin_path = ?)", originPath).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("ark/store: 查询源文件 %s：%w", originPath, err)
	}
	return exists, nil
}

// photosByIDs 按 ID 取照片，并带上关联的人物名称。
func (s *Store) photosByIDs(ctx context.Context, ids []int64) ([]Photo, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, origin_path, ts_start, latitude, longitude,
		place_name, caption, ocr_text, tags, caption_model,
		import_task_id, import_item_id
		FROM source_photos WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取照片：%w", err)
	}
	photos := make([]Photo, 0, len(ids))
	byID := map[int64]int{}
	for rows.Next() {
		var photo Photo
		var originPath, placeName, caption, ocrText, tags, captionModel sql.NullString
		var importTaskID sql.NullString
		var importItemID sql.NullInt64
		var tsStart sql.NullTime
		var lat, lng sql.NullFloat64
		dest := []any{&photo.ID, &originPath, &tsStart, &lat, &lng, &placeName,
			&caption, &ocrText, &tags, &captionModel,
			&importTaskID, &importItemID}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, err
		}
		photo.OriginPath, photo.PlaceName = originPath.String, placeName.String
		photo.Caption, photo.OCRText = caption.String, ocrText.String
		photo.CaptionModel = captionModel.String
		photo.ImportTaskID, photo.ImportItemID = importTaskID.String, importItemID.Int64
		photo.TsStart = nullTime(tsStart)
		photo.Latitude, photo.Longitude = floatPtr(lat), floatPtr(lng)
		if err := json.Unmarshal([]byte(tags.String), &photo.Tags); err != nil {
			rows.Close()
			return nil, fmt.Errorf("ark/store: 照片 %d 的 tags 不是 JSON 数组：%w", photo.ID, err)
		}
		byID[photo.ID] = len(photos)
		photos = append(photos, photo)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	people, err := s.peopleFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	for photoID, names := range people {
		if i, ok := byID[photoID]; ok {
			photos[i].People = names
		}
	}
	return photos, nil
}

// peopleFor 返回各照片条目关联的人物名称。
func (s *Store) peopleFor(ctx context.Context, ids []int64) (map[int64][]string, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT mp.photo_id, p.name FROM source_people mp
		JOIN people p ON p.id = mp.person_id
		WHERE mp.photo_id IN (`+ph+`) AND p.ignored = 0 ORDER BY mp.photo_id, p.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取人物：%w", err)
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var itemID int64
		var name sql.NullString
		if err := rows.Scan(&itemID, &name); err != nil {
			return nil, err
		}
		if name.Valid {
			out[itemID] = append(out[itemID], name.String)
		}
	}
	return out, rows.Err()
}

// ListPeople 返回人物页可见的人物，按关联照片数倒序。被忽略的人物不返回。
func (s *Store) ListPeople(ctx context.Context) ([]Person, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.name, COUNT(mp.photo_id),
		COALESCE((SELECT mi.id FROM source_people m2
			JOIN source_photos mi ON mi.id = m2.photo_id
			WHERE m2.person_id = p.id
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), 0),
		COALESCE((SELECT mi.origin_path FROM source_people m2
			JOIN source_photos mi ON mi.id = m2.photo_id
			WHERE m2.person_id = p.id
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), '')
		FROM people p
		LEFT JOIN source_people mp ON mp.person_id = p.id
		WHERE p.ignored = 0
		GROUP BY p.id
		ORDER BY COUNT(mp.photo_id) DESC, p.id`)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 列出人物：%w", err)
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		var repID sql.NullInt64
		var repPath sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &p.Count, &repID, &repPath); err != nil {
			return nil, err
		}
		p.RepresentativePhotoID, p.RepresentativePath = repID.Int64, repPath.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// AddPerson 手动创建一位人物。
func (s *Store) AddPerson(ctx context.Context, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("ark/store: 人物名称不能为空")
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, name)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 新增人物：%w", err)
	}
	return res.LastInsertId()
}

// RenamePerson 修改人物名称。
func (s *Store) RenamePerson(ctx context.Context, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("ark/store: 人物名称不能为空")
	}
	res, err := s.db.ExecContext(ctx, "UPDATE people SET name=?, updated_at=CURRENT_TIMESTAMP WHERE id=? AND ignored=0", name, id)
	if err != nil {
		return fmt.Errorf("ark/store: 改名人物：%w", err)
	}
	return requireRows(res, "人物不存在或已被忽略")
}

// IgnorePerson 忽略或恢复一位人物。忽略后不再出现在人物页与照片的人物字段里。
func (s *Store) IgnorePerson(ctx context.Context, id int64, ignored bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE people SET ignored=?, updated_at=CURRENT_TIMESTAMP WHERE id=?", boolArg(ignored), id)
	if err != nil {
		return fmt.Errorf("ark/store: 忽略人物：%w", err)
	}
	return requireRows(res, "人物不存在")
}

// MergePeople 把若干人物合并到目标人物，去重后删除源人物。
func (s *Store) MergePeople(ctx context.Context, fromIDs []int64, toID int64) error {
	if toID <= 0 {
		return errors.New("ark/store: 合并目标人物无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, from := range fromIDs {
		if from == toID || from <= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO source_people(photo_id, person_id, from_faces)
			SELECT photo_id, ?, from_faces FROM source_people WHERE person_id=?`, toID, from); err != nil {
			return fmt.Errorf("ark/store: 合并人物关联：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE people_faces SET person_id=? WHERE person_id=?", toID, from); err != nil {
			return fmt.Errorf("ark/store: 合并人脸：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM source_people WHERE person_id=?", from); err != nil {
			return fmt.Errorf("ark/store: 删除源人物关联：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM people WHERE id=?", from); err != nil {
			return fmt.Errorf("ark/store: 删除源人物：%w", err)
		}
	}
	if err := rebuildFacePeopleTx(ctx, tx, nil); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE people SET face_count=(SELECT COUNT(*) FROM people_faces WHERE person_id=people.id),
		updated_at=CURRENT_TIMESTAMP`); err != nil {
		return fmt.Errorf("ark/store: 更新人物计数：%w", err)
	}
	return tx.Commit()
}

// SetPhotoPeople 替换一张照片关联的人物；名字不存在时自动创建，空名字忽略。
func (s *Store) SetPhotoPeople(ctx context.Context, itemID int64, names []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setPhotoPeopleTx(ctx, tx, itemID, names); err != nil {
		return err
	}
	return tx.Commit()
}

// setPhotoPeopleTx 在事务内替换照片的人物关联。
func setPhotoPeopleTx(ctx context.Context, tx *sql.Tx, itemID int64, names []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM source_people WHERE photo_id=?", itemID); err != nil {
		return fmt.Errorf("ark/store: 清除人物关联：%w", err)
	}
	seen := map[string]bool{}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		personID, err := ensurePersonTx(ctx, tx, name)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO source_people(photo_id, person_id, from_faces) VALUES (?, ?, 0)", itemID, personID); err != nil {
			return fmt.Errorf("ark/store: 关联人物：%w", err)
		}
	}
	return nil
}

// insertPhotoFacesTx 在事务里保存一张照片的人脸向量与检测框。
func insertPhotoFacesTx(ctx context.Context, tx *sql.Tx, itemID int64, faces []Face) error {
	for _, face := range faces {
		if strings.TrimSpace(face.ModelVersion) == "" {
			return errors.New("ark/store: 人脸向量版本不能为空")
		}
		blob, err := faceBlob(face.Embedding)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO people_faces(photo_id, embedding, embedding_model_version, box_x, box_y, box_w, box_h)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, itemID, blob, face.ModelVersion, face.Box[0], face.Box[1], face.Box[2], face.Box[3]); err != nil {
			return fmt.Errorf("ark/store: 写入人脸：%w", err)
		}
	}
	return nil
}

// ListFaceEmbeddings 返回全库人脸向量，顺序稳定（按 ID 升序），供聚类使用。
func (s *Store) ListFaceEmbeddings(ctx context.Context) ([]FaceEmbedding, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, photo_id, person_id, embedding, embedding_model_version FROM people_faces ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取人脸向量：%w", err)
	}
	defer rows.Close()
	var out []FaceEmbedding
	for rows.Next() {
		var face FaceEmbedding
		var blob []byte
		if err := rows.Scan(&face.ID, &face.PhotoID, &face.PersonID, &blob, &face.ModelVersion); err != nil {
			return nil, err
		}
		vector, err := decodeFaceBlob(blob)
		if err != nil {
			return nil, err
		}
		face.Embedding = vector
		out = append(out, face)
	}
	return out, rows.Err()
}

func sortedClusterKeys(clusters map[int64][]int64) []int64 {
	keys := make([]int64, 0, len(clusters))
	for key := range clusters {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// ApplyFaceClusters 用聚类结果回填人物：簇内旧人物决定继承、新建或冲突跳过。
// cluster_id 只用于本次分组，不再作为人物身份。
func (s *Store) ApplyFaceClusters(ctx context.Context, assignments []FaceAssignment) (ReclusterResult, error) {
	result := ReclusterResult{}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	// 全表读取旧归属，避免按 assignment 拼 IN 时的变量数限制。
	rows, err := tx.QueryContext(ctx, "SELECT id, person_id FROM people_faces")
	if err != nil {
		return result, fmt.Errorf("ark/store: 读取人脸归属：%w", err)
	}
	oldPerson := make(map[int64]sql.NullInt64)
	for rows.Next() {
		var faceID int64
		var personID sql.NullInt64
		if err := rows.Scan(&faceID, &personID); err != nil {
			rows.Close()
			return result, err
		}
		oldPerson[faceID] = personID
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}

	clusterFaces := make(map[int64][]int64)
	for _, assignment := range assignments {
		if _, ok := oldPerson[assignment.FaceID]; !ok {
			return result, errors.New("ark/store: 人脸不存在")
		}
		clusterFaces[assignment.ClusterID] = append(clusterFaces[assignment.ClusterID], assignment.FaceID)
	}
	result.ClusterCount = len(clusterFaces)

	clusterPerson := make(map[int64]int64)
	for _, clusterID := range sortedClusterKeys(clusterFaces) {
		faceIDs := clusterFaces[clusterID]
		counts := make(map[int64]int)
		for _, faceID := range faceIDs {
			if personID := oldPerson[faceID]; personID.Valid {
				counts[personID.Int64]++
			}
		}

		switch len(counts) {
		case 0:
			personID, err := createAutoPersonTx(ctx, tx)
			if err != nil {
				return result, err
			}
			clusterPerson[clusterID] = personID
		case 1:
			for personID := range counts {
				clusterPerson[clusterID] = personID
			}
		default:
			result.ConflictCount++
			result.ConflictFaceIDs = append(result.ConflictFaceIDs, faceIDs...)
		}
	}

	for _, assignment := range assignments {
		personID, ok := clusterPerson[assignment.ClusterID]
		if !ok {
			continue
		}
		res, err := tx.ExecContext(ctx, "UPDATE people_faces SET person_id=? WHERE id=?", personID, assignment.FaceID)
		if err != nil {
			return result, fmt.Errorf("ark/store: 回填人脸人物：%w", err)
		}
		if err := requireRows(res, "人脸不存在"); err != nil {
			return result, err
		}
	}

	if err := rebuildFacePeopleTx(ctx, tx, nil); err != nil {
		return result, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE people SET face_count=(SELECT COUNT(*) FROM people_faces WHERE person_id=people.id),
		updated_at=CURRENT_TIMESTAMP`); err != nil {
		return result, fmt.Errorf("ark/store: 更新人物计数：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// createAutoPersonTx 创建一个默认名字的新人物。
func createAutoPersonTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	name, err := nextAutoPersonNameTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, name)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 创建自动人物：%w", err)
	}
	personID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return personID, nil
}

// nextAutoPersonNameTx 取一个还没有被占用的"人物 X"名字。
func nextAutoPersonNameTx(ctx context.Context, tx *sql.Tx) (string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT name FROM people WHERE name LIKE '人物 %'")
	if err != nil {
		return "", fmt.Errorf("ark/store: 查询人物名字：%w", err)
	}
	used := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return "", err
		}
		used[name] = true
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		name := "人物 " + string(c)
		if !used[name] {
			return name, nil
		}
	}
	for i := 1; ; i++ {
		name := "人物 " + strconv.Itoa(i)
		if !used[name] {
			return name, nil
		}
	}
}

// rebuildFacePeopleTx 从人脸的 person_id 重建自动关联；人工关联不被动。
// itemIDs 为空时重建全库。
func rebuildFacePeopleTx(ctx context.Context, tx *sql.Tx, itemIDs []int64) error {
	query := "SELECT DISTINCT f.photo_id, f.person_id FROM people_faces f WHERE f.person_id IS NOT NULL"
	args := make([]any, 0, len(itemIDs))
	if len(itemIDs) > 0 {
		query += " AND f.photo_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(itemIDs)), ",") + ")"
		for _, id := range itemIDs {
			args = append(args, id)
		}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("ark/store: 查询人脸关联：%w", err)
	}
	type pair struct{ itemID, personID int64 }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.itemID, &p.personID); err != nil {
			rows.Close()
			return err
		}
		pairs = append(pairs, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	del := "DELETE FROM source_people WHERE from_faces=1"
	if len(itemIDs) > 0 {
		del += " AND photo_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(itemIDs)), ",") + ")"
	}
	if _, err := tx.ExecContext(ctx, del, args...); err != nil {
		return fmt.Errorf("ark/store: 清除自动人物关联：%w", err)
	}
	for _, p := range pairs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO source_people(photo_id, person_id, from_faces)
			VALUES (?, ?, 1)`, p.itemID, p.personID); err != nil {
			return fmt.Errorf("ark/store: 关联人脸人物：%w", err)
		}
	}
	return nil
}

// faceBlob 把人脸向量编码成小端 float32 序列。
func faceBlob(vector []float32) ([]byte, error) {
	if len(vector) != FaceEmbeddingDim {
		return nil, fmt.Errorf("ark/store: 人脸向量应为 %d 维，实际 %d 维", FaceEmbeddingDim, len(vector))
	}
	for _, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, errors.New("ark/store: 人脸向量含有无效数值")
		}
	}
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, vector); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodeFaceBlob 读取小端 float32 序列；维度不对的库不被静默接受。
func decodeFaceBlob(blob []byte) ([]float32, error) {
	if len(blob) != FaceEmbeddingDim*4 {
		return nil, fmt.Errorf("ark/store: 人脸向量长度应为 %d 字节，实际 %d", FaceEmbeddingDim*4, len(blob))
	}
	vector := make([]float32, FaceEmbeddingDim)
	if err := binary.Read(bytes.NewReader(blob), binary.LittleEndian, &vector); err != nil {
		return nil, err
	}
	return vector, nil
}

// ensurePersonTx 返回名字对应的人物 ID，必要时创建。
func ensurePersonTx(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM people WHERE name=? LIMIT 1", name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("ark/store: 查找人物：%w", err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, name)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 创建人物：%w", err)
	}
	return res.LastInsertId()
}

func requireRows(res sql.Result, msg string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("ark/store: " + msg)
	}
	return nil
}

func boolArg(v bool) int {
	if v {
		return 1
	}
	return 0
}

// vecText 把向量编码成 sqlite-vec 接受的 JSON 数组文本。
func vecText(v []float32) string {
	var b strings.Builder
	b.Grow(len(v)*12 + 2)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format("2006-01-02 15:04:05.999999999-07:00")
}

func nullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func floatArg(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

func floatPtr(f sql.NullFloat64) *float64 {
	if !f.Valid {
		return nil
	}
	return &f.Float64
}

// Conversation 是一条对话会话。ID 是 ADK session.Service 生成的 UUID 字符串。
type Conversation struct {
	ID        string
	Title     string
	CreatedAt time.Time
}

// Message 是对话里的一条消息。ID 是事件 UUID；ToolCalls 从 content 里的函数部件推导。
type Message struct {
	ID        string
	ConvID    string
	Role      string // user | assistant | tool
	Content   string
	ToolCalls string
	CreatedAt time.Time

	// invocationID 是这条消息所属的一轮对话。同一轮的 assistant 事件会被归并成
	// 一条消息，用它判断两条事件是否属于同一轮。
	invocationID string
}

// SetConversationTitle 写入或更新会话标题。
// 不更新 update_time：标题变化不应影响会话列表的最近活动排序。
func (s *Store) SetConversationTitle(ctx context.Context, id, title string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("ark/store: 会话 ID 不能为空")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新对话"
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE agent_sessions SET title=? WHERE app_name=? AND user_id=? AND id=?`,
		title, AgentAppName, AgentUserID, id)
	return err
}

// ListConversations 按最近活动顺序返回会话。
func (s *Store) ListConversations(ctx context.Context) ([]Conversation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, create_time FROM agent_sessions
		 WHERE app_name=? AND user_id=? ORDER BY update_time DESC, id DESC`,
		AgentAppName, AgentUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		if err := rows.Scan(&c.ID, &c.Title, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnsureConversation 确保给定 ID 的会话已落库，并把空标题替换为首问。
// 新会话由 Runner.CreateSession 显式创建；这里供已有会话 ID 的补齐场景使用。
func (s *Store) EnsureConversation(ctx context.Context, id, title string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("ark/store: 会话 ID 不能为空")
	}
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_sessions(app_name,user_id,id,title,state,create_time,update_time)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   title = CASE
		     WHEN agent_sessions.title = '' OR agent_sessions.title = '新对话' THEN excluded.title
		     ELSE agent_sessions.title END,
		   update_time = excluded.update_time`,
		AgentAppName, AgentUserID, id, title, `{}`, now, now)
	return err
}

// AppendMessage 向会话追加一条消息，返回 ADK 事件 ID。
func (s *Store) AppendMessage(ctx context.Context, convID, role, content, toolCalls string) (string, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return "", errors.New("ark/store: 会话 ID 不能为空")
	}
	var genRole genai.Role = genai.RoleUser
	if role != "user" {
		genRole = genai.RoleModel
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	eventID, err := idutil.NewUUIDv7()
	if err != nil {
		return "", err
	}
	event := &session.Event{
		ID:           eventID,
		Timestamp:    now,
		InvocationID: "store",
		Author:       role,
		LLMResponse: model.LLMResponse{
			Content: genai.NewContentFromText(content, genRole),
		},
	}
	if err := appendToolCalls(event, eventID, toolCalls); err != nil {
		return "", err
	}
	values, err := eventInsertArgs(AgentAppName, AgentUserID, convID, event)
	if err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, eventInsertSQL, values...); err != nil {
		return "", err
	}
	return eventID, nil
}

// appendToolCalls 把旧调用方传入的工具名转换为 FunctionCall 部件，
// 这样删掉 tool_calls 列后仍能从 content 推导工具轨迹。
func appendToolCalls(event *session.Event, eventID, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return fmt.Errorf("ark/store: 工具名不是 JSON 数组：%w", err)
	}
	if event.Content == nil {
		event.Content = &genai.Content{Role: genai.RoleModel}
	}
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		event.Content.Parts = append(event.Content.Parts, &genai.Part{
			FunctionCall: &genai.FunctionCall{
				ID:   eventID + "-" + strconv.Itoa(i),
				Name: name,
				Args: map[string]any{},
			},
		})
	}
	return nil
}

// RecentMessages 返回会话最近 limit 条消息，按时间从早到晚排列。
//
// 一个 invocation 可能留下多条有正文的事件：模型先说一句再调工具时，中间文本与
// 最终答案是两条事件。它们同属一轮回答，这里归并成一条消息。
func (s *Store) RecentMessages(ctx context.Context, convID string, limit int) ([]Message, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || limit <= 0 {
		return nil, nil
	}
	// 归并在 Go 里做：limit 作用在归并后的消息数上，所以先按时间正序取全部事件。
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, invocation_id, author, content, content_text, timestamp FROM agent_events
		 WHERE app_name=? AND user_id=? AND session_id=? AND content_text <> ''
		 ORDER BY timestamp ASC, id ASC`,
		AgentAppName, AgentUserID, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Message, 0, limit)
	for rows.Next() {
		var m Message
		var invocationID, author string
		var content sql.NullString
		if err := rows.Scan(&m.ID, &invocationID, &author, &content, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.ConvID = convID
		m.Role = roleFromAuthor(author)
		m.ToolCalls = toolCallsFromContent(content.String)
		m.invocationID = invocationID
		out = appendMessage(out, m, invocationID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// appendMessage 把一条事件并进消息列表。
//
// 归并键是 invocation_id，但有例外：用户消息与该轮 assistant 的 invocation 相同
// （adk-go: runner/runner.go:1384-1387），并进去会把提问和回答合成一条；Ark 自己
// 写入的消息用 "store" 作 invocation_id，多轮兜底消息也不该被合并。
func appendMessage(out []Message, m Message, invocationID string) []Message {
	if len(out) == 0 || invocationID == "" || invocationID == "store" || m.Role == "user" {
		return append(out, m)
	}
	prev := &out[len(out)-1]
	if prev.Role == "user" || prev.invocationID != invocationID {
		return append(out, m)
	}
	// 正文按时间顺序拼接；ToolCalls 取组内第一个非空；ID 取组内第一个事件。
	prev.Content += m.Content
	if prev.ToolCalls == "" {
		prev.ToolCalls = m.ToolCalls
	}
	// CreatedAt 取组内最后一个事件时间，让会话列表按最近活动排序。
	prev.CreatedAt = m.CreatedAt
	return out
}

func roleFromAuthor(author string) string {
	if author == "user" {
		return "user"
	}
	return "assistant"
}

func toolCallsFromContent(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var content genai.Content
	if err := json.Unmarshal([]byte(raw), &content); err != nil {
		return ""
	}
	names := make([]string, 0)
	for _, part := range content.Parts {
		if part == nil {
			continue
		}
		if part.FunctionCall != nil && strings.TrimSpace(part.FunctionCall.Name) != "" {
			names = append(names, part.FunctionCall.Name)
		}
		if part.FunctionResponse != nil && strings.TrimSpace(part.FunctionResponse.Name) != "" {
			names = append(names, part.FunctionResponse.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	b, err := json.Marshal(names)
	if err != nil {
		return ""
	}
	return string(b)
}

// GetSetting 读取本机设置；没有保存过返回空串，不报错。
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var value sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value.String, err
}

// SetSetting 写入本机设置。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
