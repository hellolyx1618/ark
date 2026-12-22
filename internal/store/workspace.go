package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/timeutil"
)

var errNoWorkspaceRoot = errors.New("ark/store: 未配置 agent 工作区根目录")

// WorkspaceStore 负责会话工作目录映射与删除。
type WorkspaceStore struct {
	db            *sql.DB
	workspaceRoot string
}

func (s *WorkspaceStore) ensureWorkspaceDir(ctx context.Context, sessionID string) (string, error) {
	return s.workspaceDir(ctx, sessionID, true)
}

// WorkspaceDir 返回并创建 sessionID 对应的会话目录。
func (s *WorkspaceStore) WorkspaceDir(sessionID string) (string, error) {
	return s.ensureWorkspaceDir(context.Background(), sessionID)
}

// DeleteSessionWorkspace 删除会话目录映射、会话文件索引和整个会话目录。
// 未配置工作区根目录的内存库没有可删除的目录，直接返回 nil。
func (s *WorkspaceStore) DeleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if s == nil || s.workspaceRoot == "" {
		return nil
	}
	return s.deleteSessionWorkspace(ctx, sessionID)
}

func (s *WorkspaceStore) workspaceDir(ctx context.Context, sessionID string, create bool) (string, error) {
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("ark/store: 创建工作区根目录：%w", err)
	}
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("ark/store: sessionID 不能为空")
	}

	var dirName string
	err = s.db.QueryRowContext(ctx, `SELECT dir_name FROM agent_workspaces WHERE session_id=?`, sessionID).Scan(&dirName)
	if err == nil {
		if err := validateDirName(dirName); err != nil {
			return "", err
		}
		path := filepath.Join(root, dirName)
		if create {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return "", fmt.Errorf("ark/store: 创建会话目录：%w", err)
			}
		}
		return path, nil
	}
	if !errors.Is(err, sql.ErrNoRows) || !create {
		return "", fmt.Errorf("ark/store: 查询会话目录：%w", err)
	}

	base := time.Now().Format("2006-01-02-15-04-05")
	for i := 1; ; i++ {
		candidate := base
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		path := filepath.Join(root, candidate)
		err := os.Mkdir(path, 0o755)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("ark/store: 创建会话目录：%w", err)
		}
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO agent_workspaces(session_id, dir_name, created_at) VALUES (?, ?, ?)`,
			sessionID, candidate, timeutil.NowMillis(),
		)
		if err == nil {
			return path, nil
		}
		_ = os.Remove(path)
		if isUniqueConflict(err) {
			continue
		}
		return "", fmt.Errorf("ark/store: 保存会话目录映射：%w", err)
	}
}

func (s *WorkspaceStore) deleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var dirName string
	err = tx.QueryRowContext(ctx, `SELECT dir_name FROM agent_workspaces WHERE session_id=?`, sessionID).Scan(&dirName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	found := err == nil
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_session_files WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	if found {
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_workspaces WHERE session_id=?`, sessionID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if found {
		if err := validateDirName(dirName); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(root, dirName)); err != nil {
			return fmt.Errorf("ark/store: 删除会话目录：%w", err)
		}
	}
	return nil
}

func (s *WorkspaceStore) requireWorkspaceRoot() (string, error) {
	if s == nil || strings.TrimSpace(s.workspaceRoot) == "" {
		return "", errNoWorkspaceRoot
	}
	return s.workspaceRoot, nil
}

func validateDirName(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return fmt.Errorf("ark/store: 非法会话目录名：%q", name)
	}
	return nil
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "constraint")
}
