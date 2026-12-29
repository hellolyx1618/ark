// Package store 是媒体库的存储层：SQLite（元数据）+ sqlite-vec（向量检索）。
package store

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hellolyx1618/ark/internal/model"

	_ "modernc.org/sqlite"     // 驱动锁定：纯 Go、无 cgo
	_ "modernc.org/sqlite/vec" // sqlite-vec：空导入自动注册 vec0；代价是不可用 RegisterPageCache
)

//go:embed schema.sql
var schemaFS embed.FS

// ErrNotImplemented 表示该方法在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/store: 尚未实现（当前为框架骨架）")

// ErrBadVector 表示向量的维度与锁定的 EmbeddingDim 不一致。
// 向量空间一旦建库不可更换：遇到维度不符的向量应报错，而不是写入后检索不到。
var ErrBadVector = fmt.Errorf("ark/store: 向量维度应为 %d", model.EmbeddingDim)

// Store 是存储层的组合根：负责连接、schema 和生命周期，
// 各领域的数据访问通过命名字段上的具体 Store 使用，不向调用方提升全部方法。
type Store struct {
	db *sql.DB

	Photos       *PhotoStore
	Sessions     *SessionStore
	SessionFiles *SessionFileStore
	Artifacts    *ArtifactStore
	ImportTasks  *ImportTaskStore
	Settings     *SettingsStore
	Connections  *ConnectionStore
	Workspaces   *WorkspaceStore
}

// InitAt 用指定路径初始化数据库并应用 schema，":memory:" 表示内存库。它不配置
// Agent 工作区根目录；需要工作区的独立工具请用 InitWithWorkspaceRoot。
func InitAt(path string) (*Store, error) {
	return openStore(path, "")
}

// InitWithWorkspaceRoot 用指定数据库路径与显式 agent 工作区根目录初始化，主要给测试使用。
func InitWithWorkspaceRoot(path, root string) (*Store, error) {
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
		artifactRoot = filepath.Join(filepath.Dir(abs), "sessions")
	} else if root != "" {
		artifactRoot = filepath.Join(root, ".artifacts")
	}
	if path != ":memory:" {
		if err := restrictDBFilePermissions(path); err != nil {
			return nil, fmt.Errorf("ark/store: 设置数据库文件权限：%w", err)
		}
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
	if _, err := db.Exec(string(schema)); err != nil {
		db.Close()
		return nil, fmt.Errorf("ark/store: 应用 schema：%w", err)
	}
	st := &Store{
		db:           db,
		Photos:       &PhotoStore{db: db},
		Sessions:     &SessionStore{db: db},
		SessionFiles: &SessionFileStore{db: db},
		Artifacts:    &ArtifactStore{db: db, artifactRoot: artifactRoot},
		ImportTasks:  &ImportTaskStore{db: db},
		Settings:     &SettingsStore{db: db},
		Connections:  &ConnectionStore{db: db},
		Workspaces:   &WorkspaceStore{db: db, workspaceRoot: root},
	}
	return st, nil
}

// restrictDBFilePermissions 把数据库及其 WAL/SHM 伴随文件的权限收紧到 0600，
// 避免本机其他用户读取 settings 里的 API Key 等数据。数据库文件不存在时按 0600 创建。
func restrictDBFilePermissions(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// 旧版本创建的库和伴随文件可能是 0644，打开时一并收紧。
	for _, name := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if err := os.Chmod(name, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// DB 返回底层 SQLite 连接，供测试与诊断直接核对落库结果；
// 业务代码应使用各 Store 暴露的数据访问方法。
func (s *Store) DB() *sql.DB { return s.db }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
