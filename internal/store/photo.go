package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"ark/internal/model"
	"ark/internal/timeutil"
)

// PhotoStore 是照片、人物与人脸的存储层实现：只做按向量/条件读写数据，
// 不做向量化和相关性策略。它和各 Store 共用同一个数据库连接。
type PhotoStore struct {
	db *sql.DB
}

// AddPhoto 写入一张照片及其向量，返回新照片的 ID。向量维度必须等于 EmbeddingDim。
func (s *PhotoStore) AddPhoto(ctx context.Context, photo model.Photo, vector []float32) (int64, error) {
	return s.AddPhotoWithFaces(ctx, photo, vector, nil)
}

// AddPhotoWithFaces 与 AddPhoto 相同，同时保存这张照片里检测到的人脸向量。
// 人脸也要么和照片一起写成功，要么一起失败，不留下半条记录。
func (s *PhotoStore) AddPhotoWithFaces(ctx context.Context, photo model.Photo, vector []float32, faces []model.Face) (int64, error) {
	if len(vector) != model.EmbeddingDim {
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
	nowMs := timeutil.NowMillis()
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO source_photos
		(origin_path, ts_start, latitude, longitude, place_name,
		 caption, ocr_text, tags, caption_model,
		 import_task_id, import_item_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nullable(photo.OriginPath), nullMillisPtr(photo.TsStart),
		floatArg(photo.Latitude), floatArg(photo.Longitude), nullable(photo.PlaceName),
		nullable(photo.Caption), nullable(photo.OCRText), string(tags), nullable(photo.CaptionModel),
		nullable(photo.ImportTaskID), importItemID, nowMs, nowMs)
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
func (s *PhotoStore) SearchPhotos(ctx context.Context, queryVec []float32, limit int) ([]model.Photo, error) {
	return s.searchPhotos(ctx, queryVec, limit, math.Inf(1))
}

// SearchPhotosRelevant 与 SearchPhotos 相同，但会丢弃距离超过 MaxRelevantDistance 的结果。
// 面向用户的检索应使用这个方法，避免问候之类无关问句也命中最近的一张照片。
func (s *PhotoStore) SearchPhotosRelevant(ctx context.Context, queryVec []float32, limit int) ([]model.Photo, error) {
	return s.searchPhotos(ctx, queryVec, limit, model.MaxRelevantDistance)
}

// searchPhotos 是先取最近邻再按 ID 回填条目的两阶段查询。
func (s *PhotoStore) searchPhotos(ctx context.Context, queryVec []float32, limit int, maxDistance float64) ([]model.Photo, error) {
	if len(queryVec) != model.EmbeddingDim {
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
	ids, err = s.withoutDeletedIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	// photosByIDs 不保证顺序，这里按检索得到的相似度顺序重排。
	slices.SortFunc(items, func(a, b model.Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// QueryPhotoTimeline 返回时间范围内的照片条目，按时间升序。
func (s *PhotoStore) QueryPhotoTimeline(ctx context.Context, start, end time.Time) ([]model.Photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM source_photos
		WHERE ts_start BETWEEN ? AND ?
		ORDER BY ts_start, id`, timeutil.ToMillis(start), timeutil.ToMillis(end))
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
	ids, err = s.withoutDeletedIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b model.Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// QueryPlaces 返回与给定经纬度范围相交的地点聚合。
func (s *PhotoStore) QueryPlaces(ctx context.Context, minLat, minLng, maxLat, maxLng float64) ([]model.Place, error) {
	return nil, ErrNotImplemented
}

// QueryPhotosByPerson 返回与指定人物关联的照片条目，按时间倒序。
func (s *PhotoStore) QueryPhotosByPerson(ctx context.Context, person string) ([]model.Photo, error) {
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
	ids, err = s.withoutDeletedIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b model.Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// CountPhotos 返回照片总数。
func (s *PhotoStore) CountPhotos(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM source_photos p
		WHERE NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = p.id AND f.deleted_at IS NOT NULL)`).Scan(&n); err != nil {
		return 0, fmt.Errorf("ark/store: 统计照片：%w", err)
	}
	return n, nil
}

// ListPhotos 按拍摄时间倒序列出全部照片；没有时间的排在后面，同时间的按 ID 倒序。
// 时间轴等浏览视图在这里取原始数据，再按界面需要的维度分组和筛选。
func (s *PhotoStore) ListPhotos(ctx context.Context) ([]model.Photo, error) {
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
	ids, err = s.withoutDeletedIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.photosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b model.Photo) int {
		return slices.Index(ids, a.ID) - slices.Index(ids, b.ID)
	})
	return items, nil
}

// HasPhotoOriginPath 报告某个源文件是否已经入库。导入前用它跳过处理过的文件，
// 同一张照片导入两次时不会产生两条记录。
func (s *PhotoStore) HasPhotoOriginPath(ctx context.Context, originPath string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM source_photos WHERE origin_path = ?)", originPath).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("ark/store: 查询源文件 %s：%w", originPath, err)
	}
	return exists, nil
}

// photosByIDs 按 ID 取照片，并带上关联的人物名称。
func (s *PhotoStore) photosByIDs(ctx context.Context, ids []int64) ([]model.Photo, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.origin_path, p.ts_start, p.latitude, p.longitude,
		p.place_name, p.caption, p.ocr_text, p.tags, p.caption_model,
		p.import_task_id, p.import_item_id,
		COALESCE(f.favorite_at, 0), f.deleted_at
		FROM source_photos p LEFT JOIN photo_flags f ON f.photo_id = p.id
		WHERE p.id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取照片：%w", err)
	}
	photos := make([]model.Photo, 0, len(ids))
	byID := map[int64]int{}
	for rows.Next() {
		var photo model.Photo
		var originPath, placeName, caption, ocrText, tags, captionModel sql.NullString
		var importTaskID sql.NullString
		var importItemID sql.NullInt64
		var tsStart sql.NullInt64
		var favoriteAt, deletedAt sql.NullInt64
		var lat, lng sql.NullFloat64
		dest := []any{&photo.ID, &originPath, &tsStart, &lat, &lng, &placeName,
			&caption, &ocrText, &tags, &captionModel,
			&importTaskID, &importItemID, &favoriteAt, &deletedAt}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, err
		}
		photo.OriginPath, photo.PlaceName = originPath.String, placeName.String
		photo.Caption, photo.OCRText = caption.String, ocrText.String
		photo.CaptionModel = captionModel.String
		photo.ImportTaskID, photo.ImportItemID = importTaskID.String, importItemID.Int64
		photo.TsStart = timePtrFromNullMillis(tsStart)
		photo.Latitude, photo.Longitude = floatPtr(lat), floatPtr(lng)
		photo.Favorite = favoriteAt.Valid && favoriteAt.Int64 > 0
		photo.DeletedAt = timePtrFromNullMillis(deletedAt)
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
func (s *PhotoStore) peopleFor(ctx context.Context, ids []int64) (map[int64][]string, error) {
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
func (s *PhotoStore) ListPeople(ctx context.Context) ([]model.Person, error) {
	return s.listPeople(ctx, false)
}

// ListIgnoredPeople 返回被忽略的人物，供人物页的“已忽略”列表恢复。
func (s *PhotoStore) ListIgnoredPeople(ctx context.Context) ([]model.Person, error) {
	return s.listPeople(ctx, true)
}

func (s *PhotoStore) listPeople(ctx context.Context, ignored bool) ([]model.Person, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.name, COUNT(mp.photo_id),
		COALESCE((SELECT mi.id FROM source_people m2
			JOIN source_photos mi ON mi.id = m2.photo_id
			WHERE m2.person_id = p.id
			  AND NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = mi.id AND f.deleted_at IS NOT NULL)
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), 0),
		COALESCE((SELECT mi.origin_path FROM source_people m2
			JOIN source_photos mi ON mi.id = m2.photo_id
			WHERE m2.person_id = p.id
			  AND NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = mi.id AND f.deleted_at IS NOT NULL)
			ORDER BY mi.ts_start IS NULL, mi.ts_start DESC, mi.id DESC LIMIT 1), ''),
		(SELECT MAX(mi.ts_start) FROM source_people m2
			JOIN source_photos mi ON mi.id = m2.photo_id
			WHERE m2.person_id = p.id
			  AND NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = mi.id AND f.deleted_at IS NOT NULL))
		FROM people p
		LEFT JOIN source_people mp ON mp.person_id = p.id
		  AND NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = mp.photo_id AND f.deleted_at IS NOT NULL)
		WHERE p.ignored = ?
		GROUP BY p.id
		ORDER BY COUNT(mp.photo_id) DESC, p.id`, boolArg(ignored))
	if err != nil {
		return nil, fmt.Errorf("ark/store: 列出人物：%w", err)
	}
	defer rows.Close()
	var out []model.Person
	for rows.Next() {
		var p model.Person
		var repID sql.NullInt64
		var repPath sql.NullString
		var last sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &p.Count, &repID, &repPath, &last); err != nil {
			return nil, err
		}
		p.RepresentativePhotoID, p.RepresentativePath = repID.Int64, repPath.String
		p.LastPhotoAt = timePtrFromNullMillis(last)
		p.Ignored = ignored
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillRepresentativeFaceBoxes(ctx, out); err != nil {
		return nil, err
	}
	if err := s.fillTogether(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// fillTogether 给人物补上“最常同框的人”。忽略的人与已移入最近删除的照片不参与。
func (s *PhotoStore) fillTogether(ctx context.Context, people []model.Person) error {
	if len(people) == 0 {
		return nil
	}
	known := map[int64]bool{}
	for _, p := range people {
		known[p.ID] = true
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.person_id, b.person_id, bp.name, COUNT(DISTINCT a.photo_id)
		FROM source_people a
		JOIN source_people b ON b.photo_id = a.photo_id AND b.person_id <> a.person_id
		JOIN people bp ON bp.id = b.person_id AND bp.ignored = 0
		WHERE a.photo_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM photo_flags f WHERE f.photo_id = a.photo_id AND f.deleted_at IS NOT NULL)
		GROUP BY a.person_id, b.person_id
		ORDER BY a.person_id, COUNT(DISTINCT a.photo_id) DESC, b.person_id`)
	if err != nil {
		return fmt.Errorf("ark/store: 读取人物同框：%w", err)
	}
	defer rows.Close()
	filled := map[int64]bool{}
	for rows.Next() {
		var personID, otherID, n int64
		var otherName string
		if err := rows.Scan(&personID, &otherID, &otherName, &n); err != nil {
			return err
		}
		if !known[personID] || filled[personID] {
			continue
		}
		filled[personID] = true
		for i := range people {
			if people[i].ID == personID {
				people[i].TogetherName, people[i].TogetherCount = otherName, n
				break
			}
		}
	}
	return rows.Err()
}

// fillRepresentativeFaceBoxes 给已查出的每个人物补上代表照片中最大的人脸检测框。
// 框以原图像素记；页面用它把方形头像的取景对到脸上。
func (s *PhotoStore) fillRepresentativeFaceBoxes(ctx context.Context, people []model.Person) error {
	if len(people) == 0 {
		return nil
	}
	photoIDs := make([]any, 0, len(people))
	seen := map[int64]bool{}
	for _, p := range people {
		if p.RepresentativePhotoID > 0 && !seen[p.RepresentativePhotoID] {
			seen[p.RepresentativePhotoID] = true
			photoIDs = append(photoIDs, p.RepresentativePhotoID)
		}
	}
	if len(photoIDs) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(photoIDs)), ",")
	rows, err := s.db.QueryContext(ctx, `SELECT person_id, photo_id, box_x, box_y, box_w, box_h
		FROM people_faces WHERE photo_id IN (`+ph+`) AND person_id IS NOT NULL`, photoIDs...)
	if err != nil {
		return fmt.Errorf("ark/store: 读取人物头像人脸框：%w", err)
	}
	defer rows.Close()
	type key struct{ person, photo int64 }
	boxes := map[key][4]int{}
	for rows.Next() {
		var personID, photoID int64
		var box [4]int
		if err := rows.Scan(&personID, &photoID, &box[0], &box[1], &box[2], &box[3]); err != nil {
			return err
		}
		if box[2] <= 0 || box[3] <= 0 {
			continue
		}
		k := key{personID, photoID}
		if old, ok := boxes[k]; !ok || box[2]*box[3] > old[2]*old[3] {
			boxes[k] = box
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range people {
		if box, ok := boxes[key{people[i].ID, people[i].RepresentativePhotoID}]; ok {
			people[i].RepresentativeFaceBox = box
		}
	}
	return nil
}

// AddPerson 手动创建一位人物。
func (s *PhotoStore) AddPerson(ctx context.Context, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("ark/store: 人物名称不能为空")
	}
	now := timeutil.NowMillis()
	res, err := s.db.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, ?, ?)`, name, now, now)
	if err != nil {
		return 0, fmt.Errorf("ark/store: 新增人物：%w", err)
	}
	return res.LastInsertId()
}

// RenamePerson 修改人物名称。
func (s *PhotoStore) RenamePerson(ctx context.Context, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("ark/store: 人物名称不能为空")
	}
	res, err := s.db.ExecContext(ctx, "UPDATE people SET name=?, updated_at=? WHERE id=? AND ignored=0", name, timeutil.NowMillis(), id)
	if err != nil {
		return fmt.Errorf("ark/store: 改名人物：%w", err)
	}
	return requireRows(res, "人物不存在或已被忽略")
}

// IgnorePerson 忽略或恢复一位人物。忽略后不再出现在人物页与照片的人物字段里。
func (s *PhotoStore) IgnorePerson(ctx context.Context, id int64, ignored bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE people SET ignored=?, updated_at=? WHERE id=?", boolArg(ignored), timeutil.NowMillis(), id)
	if err != nil {
		return fmt.Errorf("ark/store: 忽略人物：%w", err)
	}
	return requireRows(res, "人物不存在")
}

// MergePeople 把若干人物合并到目标人物，去重后删除源人物。
func (s *PhotoStore) MergePeople(ctx context.Context, fromIDs []int64, toID int64) error {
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
		updated_at=?`, timeutil.NowMillis()); err != nil {
		return fmt.Errorf("ark/store: 更新人物计数：%w", err)
	}
	return tx.Commit()
}

// SetPhotoPeople 替换一张照片关联的人物；名字不存在时自动创建，空名字忽略。
func (s *PhotoStore) SetPhotoPeople(ctx context.Context, itemID int64, names []string) error {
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
func insertPhotoFacesTx(ctx context.Context, tx *sql.Tx, itemID int64, faces []model.Face) error {
	for _, face := range faces {
		if strings.TrimSpace(face.ModelVersion) == "" {
			return errors.New("ark/store: 人脸向量版本不能为空")
		}
		blob, err := faceBlob(face.Embedding)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO people_faces(photo_id, embedding, embedding_model_version, box_x, box_y, box_w, box_h, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, itemID, blob, face.ModelVersion, face.Box[0], face.Box[1], face.Box[2], face.Box[3], timeutil.NowMillis()); err != nil {
			return fmt.Errorf("ark/store: 写入人脸：%w", err)
		}
	}
	return nil
}

// ListFaceEmbeddings 返回全库人脸向量，顺序稳定（按 ID 升序），供聚类使用。
func (s *PhotoStore) ListFaceEmbeddings(ctx context.Context) ([]model.FaceEmbedding, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, photo_id, person_id, embedding, embedding_model_version FROM people_faces ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取人脸向量：%w", err)
	}
	defer rows.Close()
	var out []model.FaceEmbedding
	for rows.Next() {
		var face model.FaceEmbedding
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
func (s *PhotoStore) ApplyFaceClusters(ctx context.Context, assignments []model.FaceAssignment) (model.ReclusterResult, error) {
	result := model.ReclusterResult{}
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
		updated_at=?`, timeutil.NowMillis()); err != nil {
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
	now := timeutil.NowMillis()
	res, err := tx.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, ?, ?)`, name, now, now)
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
	if len(vector) != model.FaceEmbeddingDim {
		return nil, fmt.Errorf("ark/store: 人脸向量应为 %d 维，实际 %d 维", model.FaceEmbeddingDim, len(vector))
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
	if len(blob) != model.FaceEmbeddingDim*4 {
		return nil, fmt.Errorf("ark/store: 人脸向量长度应为 %d 字节，实际 %d", model.FaceEmbeddingDim*4, len(blob))
	}
	vector := make([]float32, model.FaceEmbeddingDim)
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
	now := timeutil.NowMillis()
	res, err := tx.ExecContext(ctx, `INSERT INTO people(name, face_count, ignored, created_at, updated_at)
		VALUES (?, 0, 0, ?, ?)`, name, now, now)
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
