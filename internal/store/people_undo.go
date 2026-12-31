package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
)

// MergePeopleWithUndo 与 MergePeople 相同，另外返回合并前的快照。
// 快照只在内存里用来撤销刚刚完成的合并。
func (s *PhotoStore) MergePeopleWithUndo(ctx context.Context, fromIDs []int64, toID int64) (*domain.PeopleMergeUndo, error) {
	undo, err := s.snapshotPeopleMerge(ctx, fromIDs, toID)
	if err != nil {
		return nil, err
	}
	if err := s.MergePeople(ctx, fromIDs, toID); err != nil {
		return nil, err
	}
	return undo, nil
}

func (s *PhotoStore) snapshotPeopleMerge(ctx context.Context, fromIDs []int64, toID int64) (*domain.PeopleMergeUndo, error) {
	from := make([]int64, 0, len(fromIDs))
	for _, id := range fromIDs {
		if id > 0 && id != toID && !containsInt64(from, id) {
			from = append(from, id)
		}
	}
	undo := &domain.PeopleMergeUndo{ToID: toID}
	if len(from) == 0 {
		return undo, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(from)), ",")
	args := make([]any, len(from))
	for i, id := range from {
		args[i] = id
	}

	rows, err := s.db.QueryContext(ctx, "SELECT id, name, COALESCE(face_count, 0), ignored, created_at, updated_at FROM people WHERE id IN ("+ph+") ORDER BY id", args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取合并快照人物：%w", err)
	}
	for rows.Next() {
		var p domain.PeopleMergePerson
		var created, updated sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &p.FaceCount, &p.Ignored, &created, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		p.CreatedAt, p.UpdatedAt = timePtrFromNullMillis(created), timePtrFromNullMillis(updated)
		undo.People = append(undo.People, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT person_id, photo_id, video_id, from_faces FROM source_people WHERE person_id IN ("+ph+")", args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取合并快照关联：%w", err)
	}
	for rows.Next() {
		var photo, video sql.NullInt64
		var link domain.PeopleMergeLink
		if err := rows.Scan(&link.PersonID, &photo, &video, &link.FromFaces); err != nil {
			rows.Close()
			return nil, err
		}
		link.PhotoID, link.VideoID = photo.Int64, video.Int64
		undo.Links = append(undo.Links, link)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT id, person_id FROM people_faces WHERE person_id IN ("+ph+")", args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取合并快照人脸：%w", err)
	}
	for rows.Next() {
		var face domain.PeopleMergeFace
		if err := rows.Scan(&face.ID, &face.PersonID); err != nil {
			rows.Close()
			return nil, err
		}
		undo.Faces = append(undo.Faces, face)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = s.db.QueryContext(ctx, "SELECT photo_id FROM source_people WHERE person_id=? AND photo_id IS NOT NULL", toID)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取合并目标原有照片：%w", err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		undo.ToPhotoIDs = append(undo.ToPhotoIDs, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return undo, nil
}

// UndoPeopleMerge 把刚完成的一次合并还原：恢复源人物、原来的照片关联和人脸归属。
func (s *PhotoStore) UndoPeopleMerge(ctx context.Context, undo *domain.PeopleMergeUndo) error {
	if undo == nil || undo.ToID <= 0 {
		return errors.New("ark/store: 无可撤销的人物合并")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	had := map[int64]bool{}
	for _, id := range undo.ToPhotoIDs {
		had[id] = true
	}
	// 合并时插入到目标人物名下的照片关联要删掉；合并前目标已有的关联不能动。
	for _, link := range undo.Links {
		if link.PhotoID <= 0 || had[link.PhotoID] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM source_people WHERE person_id=? AND photo_id=?", undo.ToID, link.PhotoID); err != nil {
			return fmt.Errorf("ark/store: 撤销合并的照片关联：%w", err)
		}
	}

	for _, p := range undo.People {
		if _, err := tx.ExecContext(ctx, `INSERT INTO people(id, name, face_count, ignored, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)`, p.ID, p.Name, p.FaceCount, boolArg(p.Ignored),
			nullMillisPtr(p.CreatedAt), nullMillisPtr(p.UpdatedAt)); err != nil {
			return fmt.Errorf("ark/store: 撤销合并的人物 %d：%w", p.ID, err)
		}
	}
	for _, face := range undo.Faces {
		if _, err := tx.ExecContext(ctx, "UPDATE people_faces SET person_id=? WHERE id=?", face.PersonID, face.ID); err != nil {
			return fmt.Errorf("ark/store: 撤销合并的人脸归属：%w", err)
		}
	}
	for _, link := range undo.Links {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO source_people(photo_id, video_id, person_id, from_faces)
			VALUES (?, ?, ?, ?)`, nullInt64(link.PhotoID), nullInt64(link.VideoID), link.PersonID, boolArg(link.FromFaces)); err != nil {
			return fmt.Errorf("ark/store: 撤销合并的关联：%w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE people SET face_count=(SELECT COUNT(*) FROM people_faces WHERE person_id=people.id), updated_at=? WHERE id=?",
		utils.NowMillis(), undo.ToID); err != nil {
		return fmt.Errorf("ark/store: 撤销合并后修正计数：%w", err)
	}
	for _, p := range undo.People {
		if _, err := tx.ExecContext(ctx, "UPDATE people SET face_count=(SELECT COUNT(*) FROM people_faces WHERE person_id=people.id) WHERE id=?", p.ID); err != nil {
			return fmt.Errorf("ark/store: 撤销合并后修正源人物计数：%w", err)
		}
	}
	return tx.Commit()
}

func nullInt64(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}

func containsInt64(ids []int64, want int64) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
