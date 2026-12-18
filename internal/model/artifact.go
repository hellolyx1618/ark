package model

import "time"

// MaxArtifactSize 是单个生成物的软上限。
const MaxArtifactSize = 200 << 20

// ArtifactMeta 是生成物索引与版本快照状态的组合视图。
type ArtifactMeta struct {
	FileName    string
	Version     int64
	StoragePath string // 该版本快照的完整路径
	Path        string // 该版本快照在磁盘上的绝对路径
	MimeType    string
	Size        int64
	CreateTime  time.Time
	Missing     bool
}

// ArtifactRecord 是 agent_artifacts 表的一行：生成物索引元数据，不含文件内容。
type ArtifactRecord struct {
	ID             string
	SessionID      string
	AppName        string
	UserID         string
	FileName       string
	Version        int64
	StoragePath    string // 该版本快照的完整路径
	Kind           string
	MimeType       string
	Size           int64
	SHA256         string
	CustomMetadata string
	CreateTime     time.Time
}
