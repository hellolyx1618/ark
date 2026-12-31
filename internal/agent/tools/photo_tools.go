package tools

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
)

// ---------- query_photos_by_content ----------

// SearchPhotosArgs 是 query_photos_by_content 的入参。
type SearchPhotosArgs struct {
	DisplayArgs
	Query string `json:"query"`           // 用户的检索意图，自然语言
	Limit int    `json:"limit,omitempty"` // 返回条数上限，缺省 10
}

// ---------- query_photos_by_time ----------

// QueryTimelineArgs 是 query_photos_by_time 的入参（RFC 3339 时间）。
type QueryTimelineArgs struct {
	DisplayArgs
	Start string `json:"start"`
	End   string `json:"end"`
}

// ---------- query_photos_by_people ----------

// QueryPeopleArgs 是 query_photos_by_people 的入参。
// Go 方法名 QueryPhotosByPerson 是历史命名；对模型暴露的工具名是 query_photos_by_people。
type QueryPeopleArgs struct {
	DisplayArgs
	Name string `json:"name"` // 人物名称，如 "妈妈"
}

// ---------- query_photos_by_place ----------

// QueryPhotosByPlaceArgs 是 query_photos_by_place 的入参。
//
// Place 用省 / 市 / 区县名，例如「西安」「西安市」「北京市」「海淀区」。
// Start、End 可选，和 query_photos_by_time 一样是 RFC 3339 时间；两者都包含在范围内。
// People 可选，是人物名列表（可含「我」）；PeopleMatch 是 any（默认，出现任一人）
// 或 all（同框，需要所选人物都在同一张照片里）。所有条件都是 AND，筛选完后才应用 Limit。
type QueryPhotosByPlaceArgs struct {
	DisplayArgs
	Place       string   `json:"place"`
	Start       string   `json:"start,omitempty"`
	End         string   `json:"end,omitempty"`
	People      []string `json:"people,omitempty"`
	PeopleMatch string   `json:"peopleMatch,omitempty"` // any | all；默认 any
	Limit       int      `json:"limit,omitempty"`
}

// 这个文件放所有照片相关的 Agent 工具：查询、参数定义和 ADK 注册都在这里。
// 非照片工具（文件、导入任务、图片生成等）不在这里。

// errPhotoServiceMissing 表示没有注入照片服务，照片类工具不可用。
var errPhotoServiceMissing = errors.New("ark/tools: 尚未配置照片服务")

type photoTools struct {
	photos PhotoQueries
	owners OwnerLookup
	guard  *approval.Guard
}

const (
	// defaultPhotosByPlaceLimit 是 query_photos_by_place 未指定 limit 时的条数。
	defaultPhotosByPlaceLimit = 20
	// maxPhotosByPlaceLimit 是 query_photos_by_place 单次最多返回的条数。
	maxPhotosByPlaceLimit = 50
)

// ---------- query_photos_by_content ----------

// SearchPhotos 调用照片服务做一次语义检索：问句 → /embed → sqlite-vec KNN → 照片。
// 参数校验、默认条数和向量化都在 PhotoService 中，工具只做参数归类与结果精简。
func (t *photoTools) SearchPhotos(ctx agent.Context, args SearchPhotosArgs) ([]domain.PhotoHit, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	items, err := t.photos.Search(ctx, args.Query, args.Limit)
	if err != nil {
		if errors.Is(err, service.ErrInvalidSearchArgs) {
			return nil, fmt.Errorf("%w：%v", ErrInvalidArgs, err)
		}
		return nil, err
	}
	return domain.PhotoHits(items), nil
}

// ---------- query_photos_by_time ----------

// QueryPhotoTimeline 按时间范围查照片。
func (t *photoTools) QueryPhotoTimeline(ctx agent.Context, args QueryTimelineArgs) ([]domain.PhotoHit, error) {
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
	items, err := t.photos.QueryPhotoTimeline(ctx, start, end)
	if err != nil {
		return nil, err
	}
	return domain.PhotoHits(items), nil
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

// QueryPhotosByPerson 按人物查关联照片；"我" 会解析成 USER.md 绑定的 person_id。
func (t *photoTools) QueryPhotosByPerson(ctx agent.Context, args QueryPeopleArgs) ([]domain.PhotoHit, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	name, err := t.resolvePersonFilterName(ctx, args.Name)
	if err != nil {
		return nil, err
	}
	items, err := t.photos.PhotosForPerson(ctx, name)
	if err != nil {
		return nil, err
	}
	return domain.PhotoHits(items), nil
}

// resolvePersonFilterName 解析一个人物筛选项；「我」沿用人物页的本人绑定。
func (t *photoTools) resolvePersonFilterName(ctx agent.Context, raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", ErrInvalidArgs
	}
	if name == "我" {
		return t.resolveOwnerName(ctx)
	}
	return name, nil
}

// resolvePeopleFilter 去掉空白、去重，并把「我」解析成 USER.md 里绑定的名字。
func (t *photoTools) resolvePeopleFilter(ctx agent.Context, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	people := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, value := range raw {
		name, err := t.resolvePersonFilterName(ctx, value)
		if err != nil {
			if errors.Is(err, ErrInvalidArgs) {
				return nil, fmt.Errorf("%w：people 里有空白的人物名", ErrInvalidArgs)
			}
			return nil, err
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		people = append(people, name)
	}
	return people, nil
}

// photoMatchesPeople 判断照片是否满足人物过滤：any 是任一人，all 是所选人物同框。
func photoMatchesPeople(have, want []string, match string) bool {
	if len(want) == 0 {
		return true
	}
	found := 0
	for _, name := range want {
		for _, actual := range have {
			if actual == name {
				found++
				break
			}
		}
		if found > 0 && match == "any" {
			return true
		}
	}
	return match == "all" && found == len(want)
}

func (t *photoTools) resolveOwnerName(ctx agent.Context) (string, error) {
	if t == nil || t.owners == nil {
		return "", errors.New("ark/tools: 尚未配置个人上下文文件，无法解析“我”")
	}
	if t.photos == nil {
		return "", errPhotoServiceMissing
	}
	id, ok := t.owners.OwnerPersonID()
	if !ok {
		return "", errors.New("ark/tools: USER.md 还没有设置本人，请在人物卡点“设为我”")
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
	return "", fmt.Errorf("ark/tools: USER.md 绑定的本人 person_id=%d 已失效，请在人物页重新“设为我”", id)
}

// ---------- query_photos_by_place ----------

// QueryPhotosByPlace 按地名查本机有坐标的照片，可同时叠加时间范围和人物条件。
//
// 地名先经离线行政区划解析成边界多边形，再用经纬度判断是否落在这个地区里，
// 不联网、不依赖空的 place_name。命中照片按拍摄时间从新到旧返回；没有坐标的
// 照片不参与。省 / 直辖市名会落到它下面的整个地区，例如「北京」包含海淀。
// 同名地区（例如「朝阳」）或未知地名返回 ErrInvalidArgs，由模型追问用户或换名。
// People 支持多选：PeopleMatch=any 出现任一人即可，all 需要所选人物同框；名称为
// 「我」时按 USER.md 的本人解析。先应用全部条件，再按 Limit 截断。
func (t *photoTools) QueryPhotosByPlace(ctx agent.Context, args QueryPhotosByPlaceArgs) ([]domain.PhotoHit, error) {
	if t == nil || t.photos == nil {
		return nil, errPhotoServiceMissing
	}
	place := strings.TrimSpace(args.Place)
	if place == "" {
		return nil, fmt.Errorf("%w：place 不能为空", ErrInvalidArgs)
	}
	areas, err := regions.ResolvePlaceAreas(place)
	if err != nil {
		if errors.Is(err, regions.ErrRegionDataMissing) {
			return nil, newToolError(
				CodeUnavailable,
				true,
				err.Error(),
				"离线行政区划数据正在首次下载，请稍后重试；可在媒体库地图页查看下载进度。",
				err,
			)
		}
		if errors.Is(err, regions.ErrPlaceAmbiguous) {
			return nil, newToolError(
				CodeAmbiguous,
				false,
				err.Error(),
				"向用户确认是“朝阳市”还是“朝阳区”等完整地名，再用完整名称调用。",
				fmt.Errorf("%w：%w", ErrInvalidArgs, err),
			)
		}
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

	people, err := t.resolvePeopleFilter(ctx, args.People)
	if err != nil {
		return nil, err
	}
	match := strings.ToLower(strings.TrimSpace(args.PeopleMatch))
	if match == "" {
		match = "any"
	}
	if match != "any" && match != "all" {
		return nil, fmt.Errorf("%w：peopleMatch 只能是 any 或 all，实际 %q", ErrInvalidArgs, args.PeopleMatch)
	}

	photos, err := t.photos.ListPhotos(ctx)
	if err != nil {
		return nil, err
	}
	matches := make([]domain.Photo, 0)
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
		inArea := false
		for _, area := range areas {
			if area.Contains(*photo.Latitude, *photo.Longitude) {
				inArea = true
				if photo.PlaceName == "" {
					// 只补展示用粗地名，不回写数据库；已有更具体的地点名时保留。
					photo.PlaceName = area.Label()
				}
				break
			}
		}
		if !inArea || !photoMatchesPeople(photo.People, people, match) {
			continue
		}
		matches = append(matches, photo)
	}

	sortPhotosNewestFirst(matches)
	if len(matches) > limit {
		matches = matches[:limit]
	}
	if matches == nil {
		matches = []domain.Photo{}
	}
	return domain.PhotoHits(matches), nil
}

// sortPhotosNewestFirst 把照片按拍摄时间从新到旧排，时间未知的放最后；
// 同一时间的按 ID 从大到小，保证结果稳定。
func sortPhotosNewestFirst(items []domain.Photo) {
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

// PhotoTools 构建所有照片相关的 ADK 工具。新增照片工具时只改这个文件。
func PhotoTools(deps PhotoDeps) Group {
	if deps.Photos == nil {
		return NewGroup()
	}
	t := &photoTools{photos: deps.Photos, owners: deps.Owners, guard: deps.Approval}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name:        domain.ToolQueryPhotosByContent,
		Description: "按画面内容或照片中文字做语义检索本机照片库。适合按画面描述找照片；按时间范围找用 query_photos_by_time，按地名找用 query_photos_by_place，按人物找用 query_photos_by_people。",
	}, t.SearchPhotos, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolQueryPhotosByTime,
		Description: "按拍摄时间范围查本机照片。start、end 都需要是 RFC 3339 时间（例如 2024-01-01T00:00:00+08:00），范围包含两端，结果按拍摄时间从早到晚排列。只知道年份或地点的模糊问题先用 query_photos_by_content 或 query_photos_by_place；明确给了日期区间才用这个。",
	}, t.QueryPhotoTimeline, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolQueryPhotosByPeople,
		Description: "按人物名称查与该人相关的照片。用户提到某个人的名字时调用。",
	}, t.QueryPhotosByPerson, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolQueryPhotosByPlace,
		Description: "按地名查询本机的带坐标照片，可同时筛选地点、时间和人物：地名先解析为离线行政区划边界，再按照片经纬度判断，不联网。用户说「我去西安的照片」「海淀区拍的照片」时用这个，不要只靠 query_photos_by_content 猜；组合问句优先用这个工具。place 可用省 / 市 / 区县名；start、end 可选，为 RFC 3339 时间且包含两端；people 可选，是人物名列表（支持「我」）；peopleMatch 为 any 时出现任一人即可（默认），all 时需要所选人物同框。过滤后再应用 limit；结果按时间倒序，默认 20 张，limit 最多 50。地名有歧义或查不到会报错，请向用户确认完整地名后再调用。",
	}, t.QueryPhotosByPlace, readOnlyMeta())
	return b.group()
}
