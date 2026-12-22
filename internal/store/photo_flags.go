package store

import (
	"context"
	"fmt"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/timeutil"
)

// SetPhotosFavorite 设置或取消这些照片的收藏标记。反复设置同一状态是幂等的。
func (s *PhotoStore) SetPhotosFavorite(ctx context.Context, ids []int64, favorite bool) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if favorite {
			_, err = tx.ExecContext(ctx, `INSERT INTO photo_flags(photo_id, favorite_at) VALUES (?, ?)
				ON CONFLICT(photo_id) DO UPDATE SET favorite_at = excluded.favorite_at`, id, timeutil.NowMillis())
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE photo_flags SET favorite_at = NULL WHERE photo_id = ?`, id)
		}
		if err != nil {
			return fmt.Errorf("ark/store: 更新照片 %d 的收藏标记：%w", id, err)
		}
	}
	return tx.Commit()
}

// TrashPhotos 把照片移入最近删除：只写 deleted_at 标记，不删除原文件。
func (s *PhotoStore) TrashPhotos(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		_, err = tx.ExecContext(ctx, `INSERT INTO photo_flags(photo_id, deleted_at) VALUES (?, ?)
			ON CONFLICT(photo_id) DO UPDATE SET deleted_at = COALESCE(photo_flags.deleted_at, excluded.deleted_at)`,
			id, timeutil.NowMillis())
		if err != nil {
			return fmt.Errorf("ark/store: 删除照片 %d：%w", id, err)
		}
	}
	return tx.Commit()
}

// RestorePhotos 把最近删除里的照片恢复到媒体库。
func (s *PhotoStore) RestorePhotos(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err = tx.ExecContext(ctx, `UPDATE photo_flags SET deleted_at = NULL WHERE photo_id = ?`, id); err != nil {
			return fmt.Errorf("ark/store: 恢复照片 %d：%w", id, err)
		}
	}
	return tx.Commit()
}

// ListTrashedPhotos 按移入最近删除的时间倒序返回照片；不含未删除的照片。
func (s *PhotoStore) ListTrashedPhotos(ctx context.Context) ([]model.Photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id FROM source_photos p
		JOIN photo_flags f ON f.photo_id = p.id
		WHERE f.deleted_at IS NOT NULL
		ORDER BY f.deleted_at DESC, p.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 列出最近删除：%w", err)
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
	return s.photosByIDs(ctx, ids)
}

// withoutDeletedIDs 过滤掉已移入最近删除的照片 ID；常规的列表 / 搜索都走这里。
func (s *PhotoStore) withoutDeletedIDs(ctx context.Context, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	ph := ""
	args := make([]any, len(ids))
	for i, id := range ids {
		if i > 0 {
			ph += ","
		}
		ph += "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT photo_id FROM photo_flags
		WHERE deleted_at IS NOT NULL AND photo_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 查询最近删除标记：%w", err)
	}
	deleted := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		deleted[id] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(deleted) == 0 {
		return ids, nil
	}
	out := make([]int64, 0, len(ids)-len(deleted))
	for _, id := range ids {
		if !deleted[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
