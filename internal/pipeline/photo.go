package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ark/internal/sidecar"
	"ark/internal/store"
)

// SourcePhoto 是照片类记忆在 memory_items.source_type 里的取值。
const SourcePhoto = "photo"

// Photo 是一张待入库的照片，以及调用方已经知道的拍摄信息。
//
// 拍摄时间与位置目前需要由调用方提供（暂时为空也可以入库）；
// 从照片文件里解析 EXIF 与 QuickTime 元数据的步骤尚未实现。
type Photo struct {
	Path      string     // 照片文件路径
	TakenAt   *time.Time // 拍摄时间
	Latitude  *float64   // 拍摄地点（WGS84）
	Longitude *float64
	PlaceName string // 地点名称（逆地理编码的结果）
}

// ProcessPhoto 把一张照片加工成一条记忆并写入记忆库，返回入库的条目（带 ID 与画面描述）。
//
// 顺序与 docs/design.md §5 一致：本地服务看图写出画面描述，再由调用方补充的拍摄信息
// 与描述（连同照片内的文字）一起写入 memory_items；描述按建库优先级向量化后写入向量表。
// 任何一步出错都不会留下写了一半的条目。
//
// 照片不存在或无法读取时返回包装了 sidecar.ErrRejected 的错误，这类照片应标记为失败；
// 本地服务暂不可用时返回包装了 sidecar.ErrUnavailable 的错误，可以稍后重试。
func ProcessPhoto(ctx context.Context, st *store.Store, client *sidecar.Client, photo Photo) (store.Item, error) {
	if strings.TrimSpace(photo.Path) == "" {
		return store.Item{}, fmt.Errorf("ark/pipeline: 照片路径为空：%w", sidecar.ErrRejected)
	}
	result, err := client.ProcessPhoto(ctx, sidecar.ProcessPhotoRequest{Path: photo.Path})
	if err != nil {
		return store.Item{}, fmt.Errorf("ark/pipeline: 加工照片 %s：%w", photo.Path, err)
	}
	if strings.TrimSpace(result.Caption) == "" {
		return store.Item{}, fmt.Errorf("ark/pipeline: 加工照片 %s：本地服务没有返回画面描述", photo.Path)
	}
	// 用来检索的文本：画面描述，加上照片里认出来的文字（招牌、票据）。
	text := strings.TrimSpace(result.Caption + "\n" + result.OCRText)
	vectors, err := client.Embed(ctx, []string{text}, sidecar.PriorityIndex)
	if err != nil {
		return store.Item{}, fmt.Errorf("ark/pipeline: 描述向量化：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != store.EmbeddingDim {
		return store.Item{}, fmt.Errorf("ark/pipeline: 嵌入服务应返回 1 个 %d 维向量，实际得到 %d 个",
			store.EmbeddingDim, len(vectors))
	}
	item := store.Item{
		SourceType:   SourcePhoto,
		OriginPath:   photo.Path,
		TsStart:      photo.TakenAt,
		Latitude:     photo.Latitude,
		Longitude:    photo.Longitude,
		PlaceName:    photo.PlaceName,
		Caption:      result.Caption,
		OCRText:      result.OCRText,
		CaptionModel: result.CaptionModel,
	}
	id, err := st.AddItem(ctx, item, vectors[0])
	if err != nil {
		return store.Item{}, fmt.Errorf("ark/pipeline: 写入记忆：%w", err)
	}
	item.ID = id
	return item, nil
}
