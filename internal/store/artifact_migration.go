package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const artifactTableColumns = `id, session_id, app_name, user_id, file_name, version,
  storage_path, kind, mime_type, size, sha256, custom_metadata, create_time`

// migrateArtifactTable 把旧版 agent_artifacts 的 UNIQUE(session_id, file_name)
// 改为版本化的 UNIQUE(session_id, file_name, version)。SQLite 不能直接修改
// UNIQUE 约束，因此重建表并保留原行。
func migrateArtifactTable(db *sql.DB, schemaSQL string) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='agent_artifacts'`).Scan(&ddl); err != nil {
		return fmt.Errorf("ark/store: 读取 agent_artifacts schema：%w", err)
	}
	if !strings.Contains(ddl, "UNIQUE (session_id, file_name)") {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("ark/store: 升级生成物表：%w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`ALTER TABLE agent_artifacts RENAME TO agent_artifacts_old`); err != nil {
		return fmt.Errorf("ark/store: 重命名旧生成物表：%w", err)
	}
	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("ark/store: 重建生成物表：%w", err)
	}
	if _, err := tx.Exec(`INSERT INTO agent_artifacts (` + artifactTableColumns + `)
		SELECT ` + artifactTableColumns + ` FROM agent_artifacts_old`); err != nil {
		return fmt.Errorf("ark/store: 迁移旧生成物记录：%w", err)
	}
	if _, err := tx.Exec(`DROP TABLE agent_artifacts_old`); err != nil {
		return fmt.Errorf("ark/store: 删除旧生成物表：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ark/store: 提交生成物表升级：%w", err)
	}
	return nil
}

// migrateLegacyArtifactFiles 把旧库里指向真实工作区文件的记录复制到版本快照目录，
// 然后把 storage_path 改为快照路径。旧的真实文件保持不动。
// 它是启动迁移，只在 openStore 初始化时调用。
func migrateLegacyArtifactFiles(db *sql.DB, artifactRoot, workspaceRoot string) error {
	if artifactRoot == "" || workspaceRoot == "" {
		return nil
	}
	rows, err := db.Query(`SELECT id, storage_path FROM agent_artifacts`)
	if err != nil {
		return fmt.Errorf("ark/store: 读取旧生成物路径：%w", err)
	}
	type legacyRow struct {
		id, storagePath string
	}
	var legacy []legacyRow
	for rows.Next() {
		var r legacyRow
		if err := rows.Scan(&r.id, &r.storagePath); err != nil {
			rows.Close()
			return fmt.Errorf("ark/store: 读取旧生成物路径：%w", err)
		}
		if !strings.HasPrefix(filepath.ToSlash(r.storagePath), "versions/") {
			legacy = append(legacy, r)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range legacy {
		rel := filepath.Join("versions", r.id)
		target := filepath.Join(artifactRoot, rel)
		source := r.storagePath
		if !filepath.IsAbs(source) {
			source = filepath.Join(workspaceRoot, source)
		}
		if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
			if err := copySnapshotFile(source, target); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("ark/store: 迁移生成物 %s：%w", r.id, err)
			}
		}
		if _, err := db.Exec(`UPDATE agent_artifacts SET storage_path=? WHERE id=?`, rel, r.id); err != nil {
			return fmt.Errorf("ark/store: 更新生成物路径 %s：%w", r.id, err)
		}
	}
	return nil
}

func copySnapshotFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
