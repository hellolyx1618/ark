package domain

import "time"

// SessionFile 是 Agent 生成/编辑过的会话文件索引。它只保存当前文件的路径与
// 元数据，不保存内容或历史版本；文件内容与真实性以磁盘上的用户文件为准。
//
// Missing 是查询时对磁盘存在性的检查结果，不写入数据库。
type SessionFile struct {
	ID        string
	SessionID string
	Path      string
	Name      string
	MimeType  string
	Size      int64
	CreatedAt time.Time
	UpdatedAt time.Time
	Missing   bool
}
