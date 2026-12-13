// Package store 是记忆库的存储层：SQLite（元数据）+ sqlite-vec（向量检索）。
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

// Store 封装到 ark.db 的连接与 agent 工作区根目录。
type Store struct {
	db            *sql.DB
	workspaceRoot string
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
	// 单连接：读写在应用内串行，不会出现"数据库被锁"；几千条记忆的量级下这不是瓶颈。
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
	if _, err := db.Exec(string(schema)); err != nil {
		db.Close()
		return nil, fmt.Errorf("ark/store: 应用 schema：%w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("ark/store: 迁移数据库：%w", err)
	}
	return &Store{db: db, workspaceRoot: root}, nil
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

// ArtifactService 返回把真实文件写入会话目录的 artifact.Service。
func (s *Store) ArtifactService() artifact.Service {
	return &diskArtifactService{store: s}
}

// migrate 给旧版本建库补上后来新增的列。CREATE TABLE IF NOT EXISTS 只建新表，
// 不会修改已经存在的 person_profiles 表，所以人物页的 ignored 等字段必须单独迁移。
func migrate(db *sql.DB) error {
	// 旧的对话表已被 agent_* 表取代；先删外键子表，再删父表。
	for _, stmt := range []string{
		"DROP TABLE IF EXISTS messages",
		"DROP TABLE IF EXISTS conversations",
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("删除旧表失败：%w", err)
		}
	}
	for _, col := range []struct{ name, alter string }{
		{"ignored", "ALTER TABLE person_profiles ADD COLUMN ignored INTEGER DEFAULT 0"},
		{"created_at", "ALTER TABLE person_profiles ADD COLUMN created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP"},
		{"updated_at", "ALTER TABLE person_profiles ADD COLUMN updated_at TIMESTAMP"},
	} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('person_profiles') WHERE name=?", col.name).Scan(&count); err != nil {
			return fmt.Errorf("检查列 %s：%w", col.name, err)
		}
		if count > 0 {
			continue
		}
		if _, err := db.Exec(col.alter); err != nil {
			return fmt.Errorf("新增列 %s：%w", col.name, err)
		}
	}
	var fromFaces int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('memory_item_people') WHERE name='from_faces'").Scan(&fromFaces); err != nil {
		return fmt.Errorf("检查列 from_faces：%w", err)
	}
	if fromFaces == 0 {
		if _, err := db.Exec("ALTER TABLE memory_item_people ADD COLUMN from_faces INTEGER NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("新增列 from_faces：%w", err)
		}
	}
	// 旧库没有任务来源字段；补空列即可，已有记忆保持无来源。
	for _, col := range []struct{ name, alter string }{
		{"import_task_id", "ALTER TABLE memory_items ADD COLUMN import_task_id TEXT"},
		{"import_item_id", "ALTER TABLE memory_items ADD COLUMN import_item_id INTEGER"},
	} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('memory_items') WHERE name=?", col.name).Scan(&count); err != nil {
			return fmt.Errorf("检查列 %s：%w", col.name, err)
		}
		if count > 0 {
			continue
		}
		if _, err := db.Exec(col.alter); err != nil {
			return fmt.Errorf("新增列 %s：%w", col.name, err)
		}
	}
	return nil
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// AddItem 写入一条记忆及其向量，返回新条目的 ID。向量维度必须等于 EmbeddingDim。
func (s *Store) AddItem(ctx context.Context, item Item, vector []float32) (int64, error) {
	return s.AddItemWithFaces(ctx, item, vector, nil)
}

// AddItemWithFaces 与 AddItem 相同，同时保存这张照片里检测到的人脸向量。
// 人脸也要么和记忆一起写成功，要么一起失败，不留下半条记录。
func (s *Store) AddItemWithFaces(ctx context.Context, item Item, vector []float32, faces []Face) (int64, error) {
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
	tags, err := json.Marshal(item.Tags)
	if err != nil {
		return 0, err
	}
	var importItemID any
	if item.ImportItemID > 0 {
		importItemID = item.ImportItemID
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO memory_items
		(source_type, origin_path, ts_start, ts_end, latitude, longitude, place_name,
		 caption, transcript, text_content, ocr_text, tags, caption_model,
		 import_task_id, import_item_id, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		item.SourceType, nullable(item.OriginPath), timeArg(item.TsStart), timeArg(item.TsEnd),
		floatArg(item.Latitude), floatArg(item.Longitude), nullable(item.PlaceName),
		nullable(item.Caption), nullable(item.Transcript), nullable(item.TextContent),
		nullable(item.OCRText), string(tags), nullable(item.CaptionModel),
		nullable(item.ImportTaskID), importItemID)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 写入记忆：%w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO memory_vec(item_id, embedding) VALUES (?, ?)", id, vecText(vector)); err != nil {
		return 0, fmt.Errorf("ark/store: 写入向量：%w", err)
	}
	if err := setItemPeopleTx(ctx, tx, id, item.People); err != nil {
		return 0, err
	}
	if err := insertFacesTx(ctx, tx, id, faces); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SearchMemory 按查询向量做 KNN 语义检索，并回填对应的记忆条目。
// 这是不带相关性阈值的基础查询，供端到端测试核对排序使用；limit 小于 1 时按 1 处理。
func (s *Store) SearchMemory(ctx context.Context, queryVec []float32, limit int) ([]Item, error) {
	return s.searchMemory(ctx, queryVec, limit, math.Inf(1))
}

// SearchMemoryRelevant 与 SearchMemory 相同，但会丢弃距离超过 MaxRelevantDistance 的结果。
// 面向用户的检索应使用这个方法，避免问候之类无关问句也命中最近的一条记忆。
func (s *Store) SearchMemoryRelevant(ctx context.Context, queryVec []float32, limit int) ([]Item, error) {
	return s.searchMemory(ctx, queryVec, limit, MaxRelevantDistance)
}

// searchMemory 是先取最近邻再按 ID 回填条目的两阶段查询。
func (s *Store) searchMemory(ctx context.Context, queryVec []float32, limit int, maxDistance float64) ([]Item, error) {
	if len(queryVec) != EmbeddingDim {
		return nil, ErrBadVector
	}
	limit = max(limit, 1)
	// 分两步查：先在向量表里找最近邻，再按 ID 取条目。vec0 的 KNN 查询只支持最简单的形式。
	rows, err := s.db.QueryContext(ctx,
		"SELECT item_id, distance FROM memory_vec WHERE embedding MATCH ? ORDER BY distance LIMIT ?", vecText(queryVec), limit)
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
	items, err := s.itemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	// itemsByIDs 不保证顺序，这里按检索得到的相似度顺序重排。
	slices.SortFunc(items, func(a, b Item) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// Item 是一条记忆条目（对应 memory_items 表）。
type Item struct {
	ID           int64      `json:"id"`
	SourceType   string     `json:"sourceType"`
	OriginPath   string     `json:"originPath,omitempty"`
	TsStart      *time.Time `json:"tsStart,omitempty"`
	TsEnd        *time.Time `json:"tsEnd,omitempty"`
	Latitude     *float64   `json:"latitude,omitempty"`
	Longitude    *float64   `json:"longitude,omitempty"`
	PlaceName    string     `json:"placeName,omitempty"`
	Caption      string     `json:"caption,omitempty"`
	Transcript   string     `json:"transcript,omitempty"`
	TextContent  string     `json:"textContent,omitempty"`
	OCRText      string     `json:"ocrText,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	People       []string   `json:"people,omitempty"`
	CaptionModel string     `json:"captionModel,omitempty"`
	ImportTaskID string     `json:"importTaskId,omitempty"`
	ImportItemID int64      `json:"importItemId,omitempty"`
}

// Person 是人物页展示的一位人物。
type Person struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	Count                int64  `json:"count"`
	RepresentativeItemID int64  `json:"representativeItemId"`
	RepresentativePath   string `json:"representativePath"`
	Ignored              bool   `json:"ignored,omitempty"`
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
	ItemID       int64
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

// Place 是一个去重后的地点及其记忆数量。
type Place struct {
	PlaceName string  `json:"placeName"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Count     int64   `json:"count"`
}

// QueryTimeline 返回时间范围内的记忆条目，按时间升序。
func (s *Store) QueryTimeline(ctx context.Context, start, end time.Time) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM memory_items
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
	items, err := s.itemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Item) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// QueryPlaces 返回与给定经纬度范围相交的地点聚合。
func (s *Store) QueryPlaces(ctx context.Context, minLat, minLng, maxLat, maxLng float64) ([]Place, error) {
	return nil, ErrNotImplemented
}

// QueryPeople 返回与指定人物关联的记忆条目，按时间倒序。
func (s *Store) QueryPeople(ctx context.Context, person string) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mi.id FROM memory_items mi
		JOIN memory_item_people mp ON mp.item_id = mi.id
		JOIN person_profiles p ON p.id = mp.person_id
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
	items, err := s.itemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Item) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// Count 返回记忆条目总数。
func (s *Store) Count(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memory_items").Scan(&n); err != nil {
		return 0, fmt.Errorf("ark/store: 统计记忆：%w", err)
	}
	return n, nil
}

// ListItems 按拍摄时间倒序列出全部记忆；没有时间的排在后面，同时间的按 ID 倒序。
// 时间轴等浏览视图在这里取原始数据，再按界面需要的维度分组和筛选。
func (s *Store) ListItems(ctx context.Context) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id FROM memory_items ORDER BY ts_start IS NULL, ts_start DESC, id DESC")
	if err != nil {
		return nil, fmt.Errorf("ark/store: 列出记忆：%w", err)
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
	items, err := s.itemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b Item) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// HasOriginPath 报告某个源文件是否已经入库。导入前用它跳过处理过的文件，
// 同一张照片导入两次时不会产生两条记忆。
func (s *Store) HasOriginPath(ctx context.Context, originPath string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM memory_items WHERE origin_path = ?)", originPath).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("ark/store: 查询源文件 %s：%w", originPath, err)
	}
	return exists, nil
}

// itemsByIDs 按 ID 取记忆条目，并带上关联的人物名称。
func (s *Store) itemsByIDs(ctx context.Context, ids []int64) ([]Item, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_type, origin_path, ts_start, ts_end, latitude, longitude,
		place_name, caption, transcript, text_content, ocr_text, tags, caption_model,
		import_task_id, import_item_id
		FROM memory_items WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取记忆：%w", err)
	}
	items := make([]Item, 0, len(ids))
	byID := map[int64]int{}
	for rows.Next() {
		var it Item
		var sourceType string
		var originPath, placeName, caption, transcript, textContent, ocrText, tags, captionModel sql.NullString
		var importTaskID sql.NullString
		var importItemID sql.NullInt64
		var tsStart, tsEnd sql.NullTime
		var lat, lng sql.NullFloat64
		dest := []any{&it.ID, &sourceType, &originPath, &tsStart, &tsEnd, &lat, &lng, &placeName,
			&caption, &transcript, &textContent, &ocrText, &tags, &captionModel,
			&importTaskID, &importItemID}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, err
		}
		it.SourceType, it.OriginPath, it.PlaceName = sourceType, originPath.String, placeName.String
		it.Caption, it.Transcript, it.TextContent, it.OCRText = caption.String, transcript.String, textContent.String, ocrText.String
		it.CaptionModel = captionModel.String
		it.ImportTaskID, it.ImportItemID = importTaskID.String, importItemID.Int64
		it.TsStart, it.TsEnd = nullTime(tsStart), nullTime(tsEnd)
		it.Latitude, it.Longitude = floatPtr(lat), floatPtr(lng)
		if err := json.Unmarshal([]byte(tags.String), &it.Tags); err != nil {
			rows.Close()
			return nil, fmt.Errorf("ark/store: 条目 %d 的 tags 不是 JSON 数组：%w", it.ID, err)
		}
		byID[it.ID] = len(items)
		items = append(items, it)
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
	for itemID, names := range people {
		if i, ok := byID[itemID]; ok {
			items[i].People = names
		}
	}
	return items, nil
}

// peopleFor 返回各记忆条目关联的人物名称。
func (s *Store) peopleFor(ctx context.Context, ids []int64) (map[int64][]string, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT mp.item_id, p.name FROM memory_item_people mp
		JOIN person_profiles p ON p.id = mp.person_id
		WHERE mp.item_id IN (`+ph+`) AND p.ignored = 0 ORDER BY mp.item_id, p.id`, args...)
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

// ListPeople 返回人物页可见的人物，按关联记忆数倒序。被忽略的人物不返回。
func (s *Store) ListPeople(ctx context.Context) ([]Person, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.name, COUNT(mp.item_id),
		COALESCE((SELECT mi.id FROM memory_item_people m2
			JOIN memory_items mi ON mi.id = m2.item_id
			WHERE m2.person_id = p.id
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), 0),
		COALESCE((SELECT mi.origin_path FROM memory_item_people m2
			JOIN memory_items mi ON mi.id = m2.item_id
			WHERE m2.person_id = p.id
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), '')
		FROM person_profiles p
		LEFT JOIN memory_item_people mp ON mp.person_id = p.id
		WHERE p.ignored = 0
		GROUP BY p.id
		ORDER BY COUNT(mp.item_id) DESC, p.id`)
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
		p.RepresentativeItemID, p.RepresentativePath = repID.Int64, repPath.String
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
	res, err := s.db.ExecContext(ctx, `INSERT INTO person_profiles(name, face_count, ignored, created_at, updated_at)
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
	res, err := s.db.ExecContext(ctx, "UPDATE person_profiles SET name=?, updated_at=CURRENT_TIMESTAMP WHERE id=? AND ignored=0", name, id)
	if err != nil {
		return fmt.Errorf("ark/store: 改名人物：%w", err)
	}
	return requireRows(res, "人物不存在或已被忽略")
}

// IgnorePerson 忽略或恢复一位人物。忽略后不再出现在人物页与记忆的人物字段里。
func (s *Store) IgnorePerson(ctx context.Context, id int64, ignored bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE person_profiles SET ignored=?, updated_at=CURRENT_TIMESTAMP WHERE id=?", boolArg(ignored), id)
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
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_item_people(item_id, person_id, from_faces)
			SELECT item_id, ?, from_faces FROM memory_item_people WHERE person_id=?`, toID, from); err != nil {
			return fmt.Errorf("ark/store: 合并人物关联：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE person_faces SET person_id=? WHERE person_id=?", toID, from); err != nil {
			return fmt.Errorf("ark/store: 合并人脸：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM memory_item_people WHERE person_id=?", from); err != nil {
			return fmt.Errorf("ark/store: 删除源人物关联：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM person_profiles WHERE id=?", from); err != nil {
			return fmt.Errorf("ark/store: 删除源人物：%w", err)
		}
	}
	if err := rebuildFacePeopleTx(ctx, tx, nil); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE person_profiles SET face_count=(SELECT COUNT(*) FROM person_faces WHERE person_id=person_profiles.id),
		updated_at=CURRENT_TIMESTAMP`); err != nil {
		return fmt.Errorf("ark/store: 更新人物计数：%w", err)
	}
	return tx.Commit()
}

// SetItemPeople 替换一条记忆关联的人物；名字不存在时自动创建，空名字忽略。
func (s *Store) SetItemPeople(ctx context.Context, itemID int64, names []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setItemPeopleTx(ctx, tx, itemID, names); err != nil {
		return err
	}
	return tx.Commit()
}

// setItemPeopleTx 在事务内替换记忆的人物关联。
func setItemPeopleTx(ctx context.Context, tx *sql.Tx, itemID int64, names []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM memory_item_people WHERE item_id=?", itemID); err != nil {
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
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO memory_item_people(item_id, person_id, from_faces) VALUES (?, ?, 0)", itemID, personID); err != nil {
			return fmt.Errorf("ark/store: 关联人物：%w", err)
		}
	}
	return nil
}

// insertFacesTx 在事务里保存一张照片的人脸向量与检测框。
func insertFacesTx(ctx context.Context, tx *sql.Tx, itemID int64, faces []Face) error {
	for _, face := range faces {
		if strings.TrimSpace(face.ModelVersion) == "" {
			return errors.New("ark/store: 人脸向量版本不能为空")
		}
		blob, err := faceBlob(face.Embedding)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO person_faces(item_id, embedding, embedding_model_version, box_x, box_y, box_w, box_h)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, itemID, blob, face.ModelVersion, face.Box[0], face.Box[1], face.Box[2], face.Box[3]); err != nil {
			return fmt.Errorf("ark/store: 写入人脸：%w", err)
		}
	}
	return nil
}

// ListFaceEmbeddings 返回全库人脸向量，顺序稳定（按 ID 升序），供聚类使用。
func (s *Store) ListFaceEmbeddings(ctx context.Context) ([]FaceEmbedding, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, item_id, person_id, embedding, embedding_model_version FROM person_faces ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取人脸向量：%w", err)
	}
	defer rows.Close()
	var out []FaceEmbedding
	for rows.Next() {
		var face FaceEmbedding
		var blob []byte
		if err := rows.Scan(&face.ID, &face.ItemID, &face.PersonID, &blob, &face.ModelVersion); err != nil {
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
	rows, err := tx.QueryContext(ctx, "SELECT id, person_id FROM person_faces")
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
		res, err := tx.ExecContext(ctx, "UPDATE person_faces SET person_id=? WHERE id=?", personID, assignment.FaceID)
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
	if _, err := tx.ExecContext(ctx, `UPDATE person_profiles SET face_count=(SELECT COUNT(*) FROM person_faces WHERE person_id=person_profiles.id),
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
	res, err := tx.ExecContext(ctx, `INSERT INTO person_profiles(name, face_count, ignored, created_at, updated_at)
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
	rows, err := tx.QueryContext(ctx, "SELECT name FROM person_profiles WHERE name LIKE '人物 %'")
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
	query := "SELECT DISTINCT f.item_id, f.person_id FROM person_faces f WHERE f.person_id IS NOT NULL"
	args := make([]any, 0, len(itemIDs))
	if len(itemIDs) > 0 {
		query += " AND f.item_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(itemIDs)), ",") + ")"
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
	del := "DELETE FROM memory_item_people WHERE from_faces=1"
	if len(itemIDs) > 0 {
		del += " AND item_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(itemIDs)), ",") + ")"
	}
	if _, err := tx.ExecContext(ctx, del, args...); err != nil {
		return fmt.Errorf("ark/store: 清除自动人物关联：%w", err)
	}
	for _, p := range pairs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_item_people(item_id, person_id, from_faces)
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
	err := tx.QueryRowContext(ctx, "SELECT id FROM person_profiles WHERE name=? LIMIT 1", name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("ark/store: 查找人物：%w", err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO person_profiles(name, face_count, ignored, created_at, updated_at)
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
// 新会话由 Runner.CreateSession 显式创建；这里只作为兼容旧调用方的兜底。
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

// RecentMessages 返回会话最近 limit 条有正文的消息，按时间从早到晚排列。
func (s *Store) RecentMessages(ctx context.Context, convID string, limit int) ([]Message, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, author, content, content_text, timestamp FROM agent_events
		 WHERE app_name=? AND user_id=? AND session_id=? AND content_text <> ''
		 ORDER BY timestamp DESC, id DESC LIMIT ?`,
		AgentAppName, AgentUserID, convID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Message, 0, limit)
	for rows.Next() {
		var m Message
		var author string
		var content sql.NullString
		if err := rows.Scan(&m.ID, &author, &content, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.ConvID = convID
		m.Role = roleFromAuthor(author)
		m.ToolCalls = toolCallsFromContent(content.String)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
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
