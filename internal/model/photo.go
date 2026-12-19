// Package model 定义 Ark 的领域类型和常量，不依赖存储、界面或模型调用实现。
package model

import (
	"database/sql"
	"time"
)

// EmbeddingDim 是锁定的向量维度（Qwen3-Embedding-0.6B-4bit-DWQ）。
// 嵌入模型一旦建库不可更换：维度或向量空间变化意味着全库重建。
const EmbeddingDim = 1024

// MaxRelevantDistance 是语义检索可接受的最大 L2 距离，按锁定模型的真实向量标定：
// 有效问句约 0.97~1.06，问候和无关问句约 1.16~1.25。
const MaxRelevantDistance = 1.10

// FaceEmbeddingDim 是锁定的 ArcFace 向量维度（insightface buffalo_l）。
// 人脸模型一旦建库不可更换：维度变化意味着全库重新提取人脸向量。
const FaceEmbeddingDim = 512

// FaceEmbeddingModelVersion 是当前人脸向量的模型版本，聚类时禁止混用。
const FaceEmbeddingModelVersion = "insightface-buffalo_l-v1"

// Photo 是一张照片（对应 source_photos 表）。
type Photo struct {
	ID           int64      `json:"id"`
	OriginPath   string     `json:"originPath,omitempty"`
	TsStart      *time.Time `json:"tsStart,omitempty"`
	Latitude     *float64   `json:"latitude,omitempty"`
	Longitude    *float64   `json:"longitude,omitempty"`
	PlaceName    string     `json:"placeName,omitempty"`
	Caption      string     `json:"caption,omitempty"`
	OCRText      string     `json:"ocrText,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	People       []string   `json:"people,omitempty"`
	CaptionModel string     `json:"captionModel,omitempty"`
	ImportTaskID string     `json:"importTaskId,omitempty"`
	ImportItemID int64      `json:"importItemId,omitempty"`
	// Favorite 与 DeletedAt 来自 photo_flags。已删除的照片不会出现在 ListPhotos 等常规结果里。
	Favorite  bool       `json:"favorite,omitempty"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

// Person 是人物页展示的一位人物。
type Person struct {
	ID                    int64      `json:"id"`
	Name                  string     `json:"name"`
	Count                 int64      `json:"count"`
	RepresentativePhotoID int64      `json:"representativePhotoId"`
	RepresentativePath    string     `json:"representativePath"`
	Ignored               bool       `json:"ignored,omitempty"`
	LastPhotoAt           *time.Time `json:"lastPhotoAt,omitempty"`
	// RepresentativeFaceBox 是代表照片里此人的最大检测框（x, y, w, h，原图像素）。
	// 没有可用人脸框时为零值，界面退化为照片中心取景。
	RepresentativeFaceBox [4]int `json:"representativeFaceBox,omitempty"`
	// TogetherName/Count 是出现次数最多的同框人物；为 0 表示暂无同框人物。
	TogetherName  string `json:"togetherName,omitempty"`
	TogetherCount int64  `json:"togetherCount,omitempty"`
}

// Face 是一张照片里检测到的人脸，保存向量、原始检测框与模型版本。
type Face struct {
	Embedding    []float32
	Box          [4]int // x, y, w, h
	ModelVersion string
}

// FaceEmbedding 是聚类时从库里读出的人脸向量及其 ID。
type FaceEmbedding struct {
	ID           int64
	PhotoID      int64
	PersonID     sql.NullInt64
	Embedding    []float32
	ModelVersion string
}

// FaceAssignment 是聚类结果：第 ID 张脸属于第 ClusterID 个簇。
type FaceAssignment struct {
	FaceID    int64
	ClusterID int64
}

// ReclusterResult 汇总一次重聚类的分组数与冲突情况。
type ReclusterResult struct {
	ClusterCount    int
	ConflictCount   int
	ConflictFaceIDs []int64
}

// Place 是一个去重后的地点及其照片数量。
type Place struct {
	PlaceName string  `json:"placeName"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Count     int64   `json:"count"`
}

// PeopleMergeUndo 是一次人物合并前存下的最小快照。它只在当前窗口的
// 「撤销」提示有效期内使用，不写进数据库。
type PeopleMergeUndo struct {
	ToID       int64
	ToPhotoIDs []int64
	People     []PeopleMergePerson
	Links      []PeopleMergeLink
	Faces      []PeopleMergeFace
}

// PeopleMergePerson 是合并前要保留下来的一位人物（源人物）。
type PeopleMergePerson struct {
	ID        int64
	Name      string
	FaceCount int64
	Ignored   bool
	CreatedAt *time.Time
	UpdatedAt *time.Time
}

// PeopleMergeLink 是 source_people 的一行：合并前某个人物关联的照片。
type PeopleMergeLink struct {
	PersonID  int64
	PhotoID   int64
	VideoID   int64
	FromFaces bool
}

// PeopleMergeFace 是合并前去向某个源人物的人脸。
type PeopleMergeFace struct {
	ID       int64
	PersonID int64
}
