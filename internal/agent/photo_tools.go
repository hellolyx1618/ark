package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"ark/internal/media"
	"ark/internal/model"
	"ark/internal/service"
)

// 这个文件放所有照片相关的 Agent 工具：查询、参数定义和 ADK 注册都在这里。
// 非照片工具（文件、导入任务、图片生成等）不在这里。

// errPhotoServiceMissing 表示没有注入照片服务，照片类工具不可用。
var errPhotoServiceMissing = errors.New("ark/agent: 尚未配置照片服务")

const (
	// defaultPhotosByPlaceLimit 是 query_photos_by_place 未指定 limit 时的条数。
	defaultPhotosByPlaceLimit = 20
	// maxPhotosByPlaceLimit 是 query_photos_by_place 单次最多返回的条数。
	maxPhotosByPlaceLimit = 50
)

// ---------- query_photos_by_content ----------

// SearchPhotosArgs 是 query_photos_by_content 的入参。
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

// ---------- query_photos_by_time ----------

// QueryTimelineArgs 是 query_photos_by_time 的入参（RFC 3339 时间）。
type QueryTimelineArgs struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// QueryPhotoTimeline 按时间范围查照片。
func (t *Tools) QueryPhotoTimeline(ctx context.Context, args QueryTimelineArgs) ([]model.Photo, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	start, err := parsePhotoToolTime("start", args.Start)
	if err != nil {
		return nil, err
	}
	end, err := parsePhotoToolTime("end", args.End)
	if err != nil {
		return nil, err
	}
	if start.After(end) {
		return nil, fmt.Errorf("%w：start 不能晚于 end", ErrInvalidArgs)
	}
	return t.photos.QueryPhotoTimeline(ctx, start, end)
}

func parsePhotoToolTime(field, value string) (time.Time, error) {
	v := strings.TrimSpace(value)
	parsed, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w：%s 应为 RFC 3339 时间：%q", ErrInvalidArgs, field, value)
	}
	return parsed, nil
}

// ---------- query_photos_by_people ----------

// QueryPeopleArgs 是 query_photos_by_people 的入参。
// Go 方法名 QueryPhotosByPerson 是历史命名；对模型暴露的工具名是 query_photos_by_people。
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

// ---------- query_photos_by_place ----------

// QueryPhotosByPlaceArgs 是 query_photos_by_place 的入参。
//
// Place 用省 / 市 / 区县名，例如「西安」「西安市」「北京市」「海淀区」。
// Start、End 可选，和 query_photos_by_time 一样是 RFC 3339 时间；两者都包含在范围内。
type QueryPhotosByPlaceArgs struct {
	Place string `json:"place"`
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// QueryPhotosByPlace 按地名查本机有坐标的照片。
//
// 地名先经离线行政区划解析成边界多边形，再用经纬度判断是否落在这个地区里，
// 不联网、不依赖空的 place_name。命中照片按拍摄时间从新到旧返回；没有坐标的
// 照片不参与。省 / 直辖市名会落到它下面的整个地区，例如「北京」包含海淀。
// 同名地区（例如「朝阳」）或未知地名返回 ErrInvalidArgs，由模型追问用户或换名。
func (t *Tools) QueryPhotosByPlace(ctx context.Context, args QueryPhotosByPlaceArgs) ([]model.Photo, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	place := strings.TrimSpace(args.Place)
	if place == "" {
		return nil, fmt.Errorf("%w：place 不能为空", ErrInvalidArgs)
	}
	areas, err := media.ResolvePlaceAreas(place)
	if err != nil {
		return nil, fmt.Errorf("%w：%w", ErrInvalidArgs, err)
	}
	limit := args.Limit
	if limit == 0 {
		limit = defaultPhotosByPlaceLimit
	}
	if limit < 0 || limit > maxPhotosByPlaceLimit {
		return nil, fmt.Errorf("%w：limit 应在 1 到 %d 之间，实际 %d", ErrInvalidArgs, maxPhotosByPlaceLimit, args.Limit)
	}

	var start, end time.Time
	hasStart, hasEnd := strings.TrimSpace(args.Start) != "", strings.TrimSpace(args.End) != ""
	if hasStart {
		if start, err = parsePhotoToolTime("start", args.Start); err != nil {
			return nil, err
		}
	}
	if hasEnd {
		if end, err = parsePhotoToolTime("end", args.End); err != nil {
			return nil, err
		}
	}
	if hasStart && hasEnd && start.After(end) {
		return nil, fmt.Errorf("%w：start 不能晚于 end", ErrInvalidArgs)
	}

	photos, err := t.photos.ListPhotos(ctx)
	if err != nil {
		return nil, err
	}
	matches := make([]model.Photo, 0)
	for _, photo := range photos {
		if photo.Latitude == nil || photo.Longitude == nil {
			continue
		}
		if hasStart && (photo.TsStart == nil || photo.TsStart.Before(start)) {
			continue
		}
		if hasEnd && (photo.TsStart == nil || photo.TsStart.After(end)) {
			continue
		}
		for _, area := range areas {
			if !area.Contains(*photo.Latitude, *photo.Longitude) {
				continue
			}
			if photo.PlaceName == "" {
				// 只补展示用粗地名，不回写数据库；已有更具体的地点名时保留。
				photo.PlaceName = area.Label()
			}
			matches = append(matches, photo)
			break
		}
	}

	sortPhotosNewestFirst(matches)
	if len(matches) > limit {
		matches = matches[:limit]
	}
	if matches == nil {
		matches = []model.Photo{}
	}
	return matches, nil
}

// sortPhotosNewestFirst 把照片按拍摄时间从新到旧排，时间未知的放最后；
// 同一时间的按 ID 从大到小，保证结果稳定。
func sortPhotosNewestFirst(items []model.Photo) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.TsStart == nil || b.TsStart == nil {
			if a.TsStart == nil && b.TsStart == nil {
				return a.ID > b.ID
			}
			return b.TsStart == nil
		}
		if !a.TsStart.Equal(*b.TsStart) {
			return a.TsStart.After(*b.TsStart)
		}
		return a.ID > b.ID
	})
}

// ---------- ADK tool definitions ----------

// buildPhotoTools 注册所有照片相关的 ADK 工具。新增照片工具时只改这个文件。
func (r *Runner) buildPhotoTools() ([]tool.Tool, error) {
	search, err := functiontool.New(functiontool.Config{
		Name:        ToolQueryPhotosByContent,
		Description: "按画面内容或照片中文字做语义检索本机照片库。适合按画面描述找照片；按时间范围找用 query_photos_by_time，按地名找用 query_photos_by_place，按人物找用 query_photos_by_people。",
	}, func(ctx agent.Context, args SearchPhotosArgs) ([]PhotoHit, error) {
		items, err := r.tools.SearchPhotos(ctx, args)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	people, err := functiontool.New(functiontool.Config{
		Name:        ToolQueryPhotosByPeople,
		Description: "按人物名称查与该人相关的照片。用户提到某个人的名字时调用。",
	}, func(ctx agent.Context, args QueryPeopleArgs) ([]PhotoHit, error) {
		items, err := r.tools.QueryPhotosByPerson(ctx, args)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	byPlace, err := functiontool.New(functiontool.Config{
		Name:        ToolQueryPhotosByPlace,
		Description: "按地名查询本机的带坐标照片：地名先解析为离线行政区划边界，再按照片经纬度判断；不联网。用户说「我去西安的照片」「海淀区拍的照片」时用这个，不要只靠 query_photos_by_content 猜。可用省 / 市 / 区县名，如「西安」「西安市」「海淀区」「北京」。可按可选的时间范围筛选（RFC 3339），返回按拍摄时间从新到旧排列的照片；默认最多 20 张，可用 limit 指定到最多 50 张。地名有歧义（例如「朝阳」）或查不到时会报错，请向用户确认完整地名后再调用。",
	}, func(ctx agent.Context, args QueryPhotosByPlaceArgs) ([]PhotoHit, error) {
		items, err := r.tools.QueryPhotosByPlace(ctx, args)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	timeline, err := functiontool.New(functiontool.Config{
		Name:        ToolQueryPhotosByTime,
		Description: "按拍摄时间范围查本机照片。start、end 都需要是 RFC 3339 时间（例如 2024-01-01T00:00:00+08:00），范围包含两端，结果按拍摄时间从早到晚排列。只知道年份或地点的模糊问题先用 query_photos_by_content 或 query_photos_by_place；明确给了日期区间才用这个。",
	}, func(ctx agent.Context, args QueryTimelineArgs) ([]PhotoHit, error) {
		items, err := r.tools.QueryPhotoTimeline(ctx, args)
		if err != nil {
			return nil, err
		}
		return PhotoHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	return []tool.Tool{search, timeline, people, byPlace}, nil
}
