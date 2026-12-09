// Package agent 承载记忆检索工具，以及 adk-go 事件到 MyGo 事件的桥接。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

// searchMemoryLimit 是 search_memory 单次返回条数的上限。
const searchMemoryLimit = 50

// Tools 是暴露给对话模型的四个检索工具。它们的 Go 侧依赖是记忆库与嵌入服务。
type Tools struct {
	store   *store.Store
	embeder Embedder
}

// NewTools 创建工具集。
func NewTools(st *store.Store, emb Embedder) *Tools { return &Tools{store: st, embeder: emb} }

// SearchMemoryArgs 是 search_memory 的入参。
type SearchMemoryArgs struct {
	Query string `json:"query"`           // 用户的检索意图，自然语言
	Limit int    `json:"limit,omitempty"` // 返回条数上限，缺省 10
}

// SearchMemory 做一次语义向量检索：问句 → /embed → sqlite-vec KNN → 记忆条目。
// 入参以原始 JSON 传入，由本方法负责解析与校验。
func (t *Tools) SearchMemory(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	var args SearchMemoryArgs
	if err := json.Unmarshal(raw, &args); err != nil || args.Query == "" {
		return nil, ErrInvalidArgs
	}
	limit := args.Limit
	if limit == 0 {
		limit = 10
	}
	if limit < 0 || limit > searchMemoryLimit {
		return nil, fmt.Errorf("%w：limit 应在 1 到 %d 之间，实际 %d", ErrInvalidArgs, searchMemoryLimit, args.Limit)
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

// QueryTimeline 按时间范围查记忆。
func (t *Tools) QueryTimeline(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	return nil, ErrNotImplemented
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

// QueryPeople 按人物查关联记忆。
func (t *Tools) QueryPeople(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	var args QueryPeopleArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return nil, ErrInvalidArgs
	}
	return t.store.QueryPeople(ctx, strings.TrimSpace(args.Name))
}
