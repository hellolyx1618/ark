package media

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/service"
)

// SearchStatus 是媒体库语义搜索的一次请求所处状态。
type SearchStatus int

const (
	SearchIdle SearchStatus = iota
	SearchLoading
	SearchReady
	// SearchFallback 表示本地语义服务不可用，结果是对 caption / 标签 / 地点做的文字匹配。
	SearchFallback
	SearchFailed
)

// SearchState 是最近一次搜索的状态。Query 是它对应的查询词（已去掉首尾空白）；
// IDs 是按相关度顺序返回的照片 ID。界面只在 Query 与当前输入一致时使用它。
type SearchState struct {
	Query  string
	Status SearchStatus
	IDs    []int64
	Error  string
}

func sameSearchState(a, b SearchState) bool {
	return a.Query == b.Query && a.Status == b.Status && a.Error == b.Error && slices.Equal(a.IDs, b.IDs)
}

const searchDebounce = 300 * time.Millisecond

// stopSearch 取消还在等待的防抖定时器和在途请求，并让旧请求的返回作废。
func (m *Model) stopSearch() {
	if m.searchTimerCancel != nil {
		m.searchTimerCancel()
		m.searchTimerCancel = nil
	}
	if m.searchReqCancel != nil {
		m.searchReqCancel()
		m.searchReqCancel = nil
	}
	m.searchSeq++
}

// onQueryChanged 由 Query 的 Watch 调用。先进入 Loading，防抖后再调本地语义服务；
// 查询词为空时回到 Idle 并取消旧任务。
func (m *Model) onQueryChanged(c *ui.Context, raw string) {
	m.stopSearch()
	m.clearSelection()
	m.resetMapView()
	q := strings.TrimSpace(raw)
	if q == "" {
		m.Search.Set(SearchState{})
		return
	}
	seq := m.searchSeq
	m.Search.Set(SearchState{Query: q, Status: SearchLoading})
	m.searchTimerCancel = c.After(searchDebounce, func() {
		m.searchTimerCancel = nil
		m.startSearch(c, q, seq)
	})
}

// retrySearch 重新执行当前查询词的搜索（例如在失败提示里点「重试」）。
func (m *Model) retrySearch(c *ui.Context) {
	m.onQueryChanged(c, m.Query.Peek())
}

func (m *Model) startSearch(c *ui.Context, q string, seq int) {
	if seq != m.searchSeq {
		return
	}
	if m.photos == nil {
		m.Search.Set(SearchState{Query: q, Status: SearchFailed, Error: "媒体库服务不可用"})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.searchReqCancel = cancel
	go func() {
		items, err := m.photos.Search(ctx, q, service.MaxSearchLimit)
		c.Post(func() {
			if seq != m.searchSeq {
				return
			}
			m.searchReqCancel = nil
			if err != nil {
				if errors.Is(err, service.ErrSidecarUnavailable) {
					// 本地模型服务没起来时不让搜索框失效：退回文字匹配，并在界面上明确标出。
					m.Search.Set(SearchState{Query: q, Status: SearchFallback, IDs: fallbackSearchIDs(m.Items.Peek(), q), Error: err.Error()})
				} else {
					m.Search.Set(SearchState{Query: q, Status: SearchFailed, Error: err.Error()})
				}
				return
			}
			ids := make([]int64, 0, len(items))
			for _, item := range items {
				ids = append(ids, item.ID)
			}
			m.Search.Set(SearchState{Query: q, Status: SearchReady, IDs: ids})
		})
	}()
}

// fallbackSearchIDs 在语义服务不可用时按文字匹配：描述、标签、地点、OCR 和人物名。
func fallbackSearchIDs(items []Item, query string) []int64 {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	ids := make([]int64, 0)
	for _, item := range items {
		hay := strings.ToLower(strings.Join(append([]string{
			item.Caption, item.PlaceName, item.OCRText, strings.Join(item.Tags, " "),
		}, item.People...), " "))
		if strings.Contains(hay, q) {
			ids = append(ids, item.ID)
		}
	}
	return ids
}
