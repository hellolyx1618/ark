// Package store 是记忆库的存储层：SQLite（元数据）+ sqlite-vec（向量检索）。
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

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

// ErrNotImplemented 表示该方法在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/store: 尚未实现（当前为框架骨架）")

// ErrBadVector 表示向量的维度与锁定的 EmbeddingDim 不一致。
// 向量空间一旦建库不可更换：遇到维度不符的向量应报错，而不是写入后检索不到。
var ErrBadVector = fmt.Errorf("ark/store: 向量维度应为 %d", EmbeddingDim)

// Store 封装到 ark.db 的连接。
type Store struct {
	db *sql.DB
}

// Open 打开（必要时创建）数据库并应用 schema。path 为文件路径，":memory:" 表示内存库。
func Open(path string) (*Store, error) {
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
	return &Store{db: db}, nil
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// AddItem 写入一条记忆及其向量，返回新条目的 ID。向量维度必须等于 EmbeddingDim。
func (s *Store) AddItem(ctx context.Context, item Item, vector []float32) (int64, error) {
	if len(vector) != EmbeddingDim {
		return 0, ErrBadVector
	}
	for _, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return 0, errors.New("ark/store: 向量含有无效数值")
		}
	}
	tags, err := json.Marshal(item.Tags)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO memory_items
		(source_type, origin_path, ts_start, ts_end, latitude, longitude, place_name,
		 caption, transcript, text_content, ocr_text, tags, caption_model, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		item.SourceType, nullable(item.OriginPath), timeArg(item.TsStart), timeArg(item.TsEnd),
		floatArg(item.Latitude), floatArg(item.Longitude), nullable(item.PlaceName),
		nullable(item.Caption), nullable(item.Transcript), nullable(item.TextContent),
		nullable(item.OCRText), string(tags), nullable(item.CaptionModel))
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
	return nil, ErrNotImplemented
}

// QueryPlaces 返回与给定经纬度范围相交的地点聚合。
func (s *Store) QueryPlaces(ctx context.Context, minLat, minLng, maxLat, maxLng float64) ([]Place, error) {
	return nil, ErrNotImplemented
}

// QueryPeople 返回与指定人物关联的记忆条目。
func (s *Store) QueryPeople(ctx context.Context, person string) ([]Item, error) {
	return nil, ErrNotImplemented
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
		place_name, caption, transcript, text_content, ocr_text, tags, caption_model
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
		var tsStart, tsEnd sql.NullTime
		var lat, lng sql.NullFloat64
		dest := []any{&it.ID, &sourceType, &originPath, &tsStart, &tsEnd, &lat, &lng, &placeName,
			&caption, &transcript, &textContent, &ocrText, &tags, &captionModel}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, err
		}
		it.SourceType, it.OriginPath, it.PlaceName = sourceType, originPath.String, placeName.String
		it.Caption, it.Transcript, it.TextContent, it.OCRText = caption.String, transcript.String, textContent.String, ocrText.String
		it.CaptionModel = captionModel.String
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
		JOIN persons p ON p.id = mp.person_id
		WHERE mp.item_id IN (`+ph+`) ORDER BY mp.item_id, p.id`, args...)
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
