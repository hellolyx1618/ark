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

	"ark/internal/config"
	"ark/internal/model"

	_ "modernc.org/sqlite"     // 驱动锁定：纯 Go、无 cgo（见 docs/design.md §4）
	_ "modernc.org/sqlite/vec" // sqlite-vec：空导入自动注册 vec0；代价是不可用 RegisterPageCache
)

//go:embed schema.sql
var schemaFS embed.FS

// ErrNotImplemented 表示该方法在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/store: 尚未实现（当前为框架骨架）")

// ErrBadVector 表示向量的维度与锁定的 EmbeddingDim 不一致。
// 向量空间一旦建库不可更换：遇到维度不符的向量应报错，而不是写入后检索不到。
var ErrBadVector = fmt.Errorf("ark/store: 向量维度应为 %d", model.EmbeddingDim)

// Store 是存储层的组合根：负责连接、schema、迁移和生命周期，
// 各领域的数据访问通过命名字段上的具体 Store 使用，不向调用方提升全部方法。
type Store struct {
	db            *sql.DB
	workspaceRoot string
	artifactRoot  string

	Photos      *PhotoStore
	Sessions    *SessionStore
	Artifacts   *ArtifactStore
	ImportTasks *ImportTaskStore
	Settings    *SettingsStore
	Workspaces  *WorkspaceStore
}

// Init 初始化默认媒体库：数据库固定为 config.DataDir()/ark.db，应用 schema 并建立连接。
// agent 工作区默认位于 ~/MyArk；目录不存在时创建。
func Init() (*Store, error) {
	dir, err := config.DataDir()
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取数据目录：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("ark/store: 创建数据目录 %s：%w", dir, err)
	}
	root, err := defaultWorkspaceRoot()
	if err != nil {
		return nil, err
	}
	return openStore(filepath.Join(dir, "ark.db"), root)
}

// InitAt 用指定路径初始化数据库并应用 schema，":memory:" 表示内存库。
// 主要供测试或独立工具使用；应用启动走 Init。
func InitAt(path string) (*Store, error) {
	root := ""
	if path != ":memory:" {
		var err error
		root, err = defaultWorkspaceRoot()
		if err != nil {
			return nil, err
		}
	}
	return openStore(path, root)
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

func defaultWorkspaceRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ark/store: 读取用户目录：%w", err)
	}
	return filepath.Join(home, "MyArk"), nil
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
	artifacts := &ArtifactStore{db: db, artifactRoot: artifactRoot}
	st := &Store{
		db:            db,
		workspaceRoot: root,
		artifactRoot:  artifactRoot,
		Photos:        &PhotoStore{db: db},
		Sessions:      &SessionStore{db: db},
		Artifacts:     artifacts,
		ImportTasks:   &ImportTaskStore{db: db},
		Settings:      &SettingsStore{db: db},
		Workspaces:    &WorkspaceStore{db: db, workspaceRoot: root, artifacts: artifacts},
	}
	if err := migrateLegacyArtifactFiles(db, artifactRoot, root); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// DB 返回底层 SQLite 连接。只供 service 层的 ADK 适配器访问会话表，
// 其他代码应使用各 Store 暴露的数据访问方法。
func (s *Store) DB() *sql.DB { return s.db }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
