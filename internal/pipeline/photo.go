// Package pipeline 负责把照片加工成媒体库记录。
package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
)

// Photo 是一张待入库的照片，以及调用方已经知道的拍摄信息。
//
// 拍摄时间与位置可由调用方显式提供；为空时由 sidecar 从 EXIF 解析并回填。
// QuickTime 视频元数据仍属于视频管线，不在照片解析范围内。
type Photo struct {
	Path         string     // 照片文件路径
	TakenAt      *time.Time // 拍摄时间
	Latitude     *float64   // 拍摄地点（WGS84）
	Longitude    *float64
	PlaceName    string // 地点名称（逆地理编码的结果）
	TaskID       string // 任务化导入时写入 source_photos.import_task_id
	ImportItemID int64  // 任务化导入时写入 source_photos.import_item_id
}

// ProcessPhoto 把一张照片加工成一条记录并写入媒体库，返回入库的条目（带 ID 与画面描述）。
//
// 顺序：本地服务看图写出画面描述，再由调用方补充的拍摄信息
// 与描述（连同照片内的文字）一起写入 source_photos；描述按建库优先级向量化后写入向量表。
// 任何一步出错都不会留下写了一半的条目。
//
// 照片不存在或无法读取时返回包装了 sidecar.ErrRejected 的错误，这类照片应标记为失败；
// 本地服务暂不可用时返回包装了 sidecar.ErrUnavailable 的错误，可以稍后重试。
func ProcessPhoto(ctx context.Context, st *store.PhotoStore, client *sidecar.Client, photo Photo) (domain.Photo, error) {
	if strings.TrimSpace(photo.Path) == "" {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 照片路径为空：%w", sidecar.ErrRejected)
	}
	result, err := client.ProcessPhoto(ctx, sidecar.ProcessPhotoRequest{Path: photo.Path})
	if err != nil {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 加工照片 %s：%w", photo.Path, err)
	}
	if strings.TrimSpace(result.Caption) == "" {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 加工照片 %s：本地服务没有返回画面描述", photo.Path)
	}
	// 用来检索的文本：画面描述，加上照片里认出来的文字（招牌、票据）。
	text := strings.TrimSpace(result.Caption + "\n" + result.OCRText)
	vectors, err := client.Embed(ctx, []string{text}, sidecar.PriorityIndex)
	if err != nil {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 描述向量化：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != domain.EmbeddingDim {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 嵌入服务应返回 1 个 %d 维向量，实际得到 %d 个",
			domain.EmbeddingDim, len(vectors))
	}
	// 调用方显式传入的信息优先；为空时用 sidecar 从 EXIF 解析出的结果补齐。
	takenAt, latitude, longitude := photo.TakenAt, photo.Latitude, photo.Longitude
	if takenAt == nil {
		takenAt = result.TakenAt
	}
	if latitude == nil {
		latitude = result.Latitude
	}
	if longitude == nil {
		longitude = result.Longitude
	}
	stored := domain.Photo{
		OriginPath:   photo.Path,
		TsStart:      takenAt,
		Latitude:     latitude,
		Longitude:    longitude,
		PlaceName:    photo.PlaceName,
		Caption:      result.Caption,
		OCRText:      result.OCRText,
		CaptionModel: result.CaptionModel,
		ImportTaskID: photo.TaskID,
		ImportItemID: photo.ImportItemID,
	}
	faces := make([]domain.Face, 0, len(result.Faces))
	for _, face := range result.Faces {
		faces = append(faces, domain.Face{Embedding: face.Embedding, Box: face.Box, ModelVersion: domain.FaceEmbeddingModelVersion})
	}
	id, err := st.AddPhotoWithFaces(ctx, stored, vectors[0], faces)
	if err != nil {
		return domain.Photo{}, fmt.Errorf("ark/pipeline: 写入照片：%w", err)
	}
	stored.ID = id
	return stored, nil
}
