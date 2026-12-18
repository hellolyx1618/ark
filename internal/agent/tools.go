// Package agent 承载照片检索工具，以及 adk-go 事件到 MyGo 事件的桥接。
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ark/internal/model"
	"ark/internal/personal"
	"ark/internal/service"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/agent: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/agent: 工具参数不合法")

// errPhotoServiceMissing 表示没有注入照片服务，照片类工具不可用。
var errPhotoServiceMissing = errors.New("ark/agent: 尚未配置照片服务")

// Tools 是暴露给对话模型的工具集合。照片能力依赖 service.PhotoService，
// 导入任务与文件工具依赖对应的导入服务和文件服务。
type Tools struct {
	photos   *service.PhotoService
	imports  *service.ImportService // 非空时才暴露导入任务工具
	files    *service.FileService   // 非空时才暴露普通文件工具
	personal *personal.Store        // 非空时才暴露个人上下文文件工具
}

// NewTools 创建工具集。photos、imports、files 或 personal 为 nil 时，对应能力不启用。
func NewTools(photos *service.PhotoService, imports *service.ImportService, files *service.FileService, ps *personal.Store) *Tools {
	return &Tools{photos: photos, imports: imports, files: files, personal: ps}
}

// SearchPhotosArgs 是 search_photos 的入参。
type SearchPhotosArgs struct {
	Query string `json:"query"`           // 用户的检索意图，自然语言
	Limit int    `json:"limit,omitempty"` // 返回条数上限，缺省 10
}

// SearchPhotos 调用照片服务做一次语义检索：问句 → /embed → sqlite-vec KNN → 照片。
// 参数校验、默认条数和向量化都在 PhotoService 中，工具只做协议适配与错误归类。
func (t *Tools) SearchPhotos(ctx context.Context, args SearchPhotosArgs) ([]model.Photo, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	items, err := t.photos.Search(ctx, args.Query, args.Limit)
	if errors.Is(err, service.ErrInvalidSearchArgs) {
		return nil, fmt.Errorf("%w：%v", ErrInvalidArgs, err)
	}
	return items, err
}

// QueryTimelineArgs 是 query_timeline 的入参（RFC 3339 时间）。
type QueryTimelineArgs struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// QueryPhotoTimeline 按时间范围查照片。
func (t *Tools) QueryPhotoTimeline(ctx context.Context, args QueryTimelineArgs) ([]model.Photo, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	start, err := time.Parse(time.RFC3339, strings.TrimSpace(args.Start))
	if err != nil {
		return nil, fmt.Errorf("%w：start 应为 RFC 3339 时间：%q", ErrInvalidArgs, args.Start)
	}
	end, err := time.Parse(time.RFC3339, strings.TrimSpace(args.End))
	if err != nil {
		return nil, fmt.Errorf("%w：end 应为 RFC 3339 时间：%q", ErrInvalidArgs, args.End)
	}
	if start.After(end) {
		return nil, fmt.Errorf("%w：start 不能晚于 end", ErrInvalidArgs)
	}
	return t.photos.QueryPhotoTimeline(ctx, start, end)
}

// QueryPlacesArgs 是 query_places 的入参（WGS84 经纬度包围盒）。
type QueryPlacesArgs struct {
	MinLat float64 `json:"minLat"`
	MinLng float64 `json:"minLng"`
	MaxLat float64 `json:"maxLat"`
	MaxLng float64 `json:"maxLng"`
}

// QueryPlaces 按地理范围查足迹。
func (t *Tools) QueryPlaces(ctx context.Context, args QueryPlacesArgs) ([]model.Place, error) {
	return nil, ErrNotImplemented
}

// QueryPeopleArgs 是 query_people 的入参。
type QueryPeopleArgs struct {
	Name string `json:"name"` // 人物名称，如 "妈妈"
}

// QueryPhotosByPerson 按人物查关联照片；"我" 会解析成 USER.md 绑定的 person_id。
func (t *Tools) QueryPhotosByPerson(ctx context.Context, args QueryPeopleArgs) ([]model.Photo, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return nil, ErrInvalidArgs
	}
	if name == "我" {
		resolved, err := t.resolveOwnerName(ctx)
		if err != nil {
			return nil, err
		}
		name = resolved
	}
	return t.photos.PhotosForPerson(ctx, name)
}

func (t *Tools) resolveOwnerName(ctx context.Context) (string, error) {
	if t == nil || t.personal == nil {
		return "", errors.New("ark/agent: 尚未配置个人上下文文件，无法解析“我”")
	}
	if t.photos == nil {
		return "", errPhotoServiceMissing
	}
	id, ok := t.personal.OwnerPersonID()
	if !ok {
		return "", errors.New("ark/agent: USER.md 还没有设置本人，请在人物卡点“设为我”")
	}
	people, err := t.photos.ListPeople(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range people {
		if p.ID == id {
			return p.Name, nil
		}
	}
	return "", fmt.Errorf("ark/agent: USER.md 绑定的本人 person_id=%d 已失效，请在人物页重新“设为我”", id)
}
