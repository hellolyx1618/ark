// Package agent 承载记忆检索工具，以及 adk-go 事件到 MyGo 事件的桥接。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ark/internal/app"
	"ark/internal/personal"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/agent: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/agent: 工具参数不合法")

// Embedder 把文本变成查询向量（由 sidecar 的 /embed 在线队列提供）。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// QueryEmbedder 把 sidecar 客户端用作 Embedder：始终按查询优先级向量化，
// 也就是用户的提问会带上查询指令，并且优先于建库写入。
type QueryEmbedder struct {
	Client *sidecar.Client
}

// Embed 以查询优先级把文本变成向量。
func (q QueryEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return q.Client.Embed(ctx, texts, sidecar.PriorityQuery)
}

// searchPhotosLimit 是 search_photos 单次返回条数的上限。
const searchPhotosLimit = 50

// Tools 是暴露给对话模型的工具集合，Go 侧依赖记忆库、嵌入服务与应用服务。
type Tools struct {
	store    *store.Store
	embeder  Embedder
	svc      *app.Service    // 非空时才暴露导入任务工具
	personal *personal.Store // 非空时才暴露个人上下文文件工具
}

// NewTools 创建工具集。
func NewTools(st *store.Store, emb Embedder) *Tools { return &Tools{store: st, embeder: emb} }

// NewToolsWithService 创建带导入任务能力的工具集。
func NewToolsWithService(st *store.Store, emb Embedder, svc *app.Service) *Tools {
	return &Tools{store: st, embeder: emb, svc: svc}
}

// SetPersonal 注入个人上下文文件存储。
func (t *Tools) SetPersonal(ps *personal.Store) {
	if t != nil {
		t.personal = ps
	}
}

// SearchPhotosArgs 是 search_photos 的入参。
type SearchPhotosArgs struct {
	Query string `json:"query"`           // 用户的检索意图，自然语言
	Limit int    `json:"limit,omitempty"` // 返回条数上限，缺省 10
}

// SearchPhotos 做一次语义向量检索：问句 → /embed → sqlite-vec KNN → 照片。
// 入参以原始 JSON 传入，由本方法负责解析与校验。
func (t *Tools) SearchPhotos(ctx context.Context, raw json.RawMessage) ([]store.Photo, error) {
	var args SearchPhotosArgs
	if err := json.Unmarshal(raw, &args); err != nil || args.Query == "" {
		return nil, ErrInvalidArgs
	}
	limit := args.Limit
	if limit == 0 {
		limit = 10
	}
	if limit < 0 || limit > searchPhotosLimit {
		return nil, fmt.Errorf("%w：limit 应在 1 到 %d 之间，实际 %d", ErrInvalidArgs, searchPhotosLimit, args.Limit)
	}
	vectors, err := t.embeder.Embed(ctx, []string{args.Query})
	if err != nil {
		return nil, fmt.Errorf("问句向量化失败：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != store.EmbeddingDim {
		return nil, fmt.Errorf("ark/agent: 嵌入服务返回的向量应为 1 个 %d 维向量，实际得到 %d 个", store.EmbeddingDim, len(vectors))
	}
	return t.store.SearchMemoryRelevant(ctx, vectors[0], limit)
}

// QueryTimelineArgs 是 query_timeline 的入参（RFC 3339 时间）。
type QueryTimelineArgs struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// QueryPhotoTimeline 按时间范围查照片。
func (t *Tools) QueryPhotoTimeline(ctx context.Context, raw json.RawMessage) ([]store.Photo, error) {
	var args QueryTimelineArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, ErrInvalidArgs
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
	return t.store.QueryPhotoTimeline(ctx, start, end)
}

// QueryPlacesArgs 是 query_places 的入参（WGS84 经纬度包围盒）。
type QueryPlacesArgs struct {
	MinLat float64 `json:"minLat"`
	MinLng float64 `json:"minLng"`
	MaxLat float64 `json:"maxLat"`
	MaxLng float64 `json:"maxLng"`
}

// QueryPlaces 按地理范围查足迹。
func (t *Tools) QueryPlaces(ctx context.Context, raw json.RawMessage) ([]store.Place, error) {
	return nil, ErrNotImplemented
}

// QueryPeopleArgs 是 query_people 的入参。
type QueryPeopleArgs struct {
	Name string `json:"name"` // 人物名称，如 "妈妈"
}

// QueryPhotosByPerson 按人物查关联照片；"我" 会解析成 USER.md 绑定的 person_id。
func (t *Tools) QueryPhotosByPerson(ctx context.Context, raw json.RawMessage) ([]store.Photo, error) {
	var args QueryPeopleArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return nil, ErrInvalidArgs
	}
	name := strings.TrimSpace(args.Name)
	if name == "我" {
		resolved, err := t.resolveOwnerName(ctx)
		if err != nil {
			return nil, err
		}
		name = resolved
	}
	return t.store.QueryPhotosByPerson(ctx, name)
}

func (t *Tools) resolveOwnerName(ctx context.Context) (string, error) {
	if t == nil || t.personal == nil {
		return "", errors.New("ark/agent: 尚未配置个人记忆文件，无法解析“我”")
	}
	id, ok := t.personal.OwnerPersonID()
	if !ok {
		return "", errors.New("ark/agent: USER.md 还没有设置本人，请在人物卡点“设为我”")
	}
	people, err := t.store.ListPeople(ctx)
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
