package usage

import (
	"sync"
	"time"

	"google.golang.org/adk/v2/session"
)

// Turn 是账本里的一条模型调用记录：TurnUsage 加上它是否属于旁路调用。
// Side 为 true 的调用计入总量与按模型汇总，但不会成为 Last()——
// 最近一次对话请求的模型与输入 token 才代表当前对话。
type Turn struct {
	TurnUsage
	Side bool
}

// Totals 汇总一组调用的用量（包括旁路调用）。
type Totals struct {
	Turns                    int
	InputTokens              int64
	CachedInputTokens        int64
	CacheCreationInputTokens int64
	OutputTokens             int64
	ThoughtsTokens           int64
	ToolUseTokens            int64
	TotalTokens              int64
}

// Tracker 是会话级用量账本：区分对话轮次与旁路调用，按 EventID 幂等，
// 只做持久化用量的纯累加，不维护上下文估算（上下文结果由 turn_usage 侧袋
// 事件保存）。零值不可用，用 NewTracker 创建；并发安全。
type Tracker struct {
	mu    sync.Mutex
	turns []Turn
	seen  map[string]struct{}
}

// NewTracker 创建空账本。
func NewTracker() *Tracker {
	return &Tracker{seen: map[string]struct{}{}}
}

// AppendUsage 记录一次对话轮次的用量。EventID 非空且已入账时不重复记录，
// 返回 false。
func (t *Tracker) AppendUsage(u TurnUsage) (Turn, bool) {
	return t.append(u, false)
}

// AppendSideUsage 记录一次旁路调用（会话标题、压缩摘要、子代理等）的用量。
// 它计入 Totals 与 TotalsByModel，但不会成为 Last()。
func (t *Tracker) AppendSideUsage(u TurnUsage) (Turn, bool) {
	return t.append(u, true)
}

func (t *Tracker) append(u TurnUsage, side bool) (Turn, bool) {
	if t == nil {
		return Turn{}, false
	}
	u = u.Clamped()
	if u.At.IsZero() {
		u.At = time.Now()
	}
	turn := Turn{TurnUsage: u, Side: side}
	t.mu.Lock()
	defer t.mu.Unlock()
	if u.EventID != "" {
		if t.seen == nil {
			t.seen = map[string]struct{}{}
		}
		if _, dup := t.seen[u.EventID]; dup {
			return Turn{}, false
		}
		t.seen[u.EventID] = struct{}{}
	}
	t.turns = append(t.turns, turn)
	return turn, true
}

// Last 返回最近一次对话轮次（跳过旁路调用）；还没有时返回零值与 false。
func (t *Tracker) Last() (Turn, bool) {
	if t == nil {
		return Turn{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.turns) - 1; i >= 0; i-- {
		if !t.turns[i].Side {
			return t.turns[i], true
		}
	}
	return Turn{}, false
}

// Totals 返回全部调用（含旁路）的累计用量。
func (t *Tracker) Totals() Totals {
	if t == nil {
		return Totals{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return totalsOf(t.turns)
}

// TotalsByModel 按模型名分组汇总累计用量。
func (t *Tracker) TotalsByModel() map[string]Totals {
	out := map[string]Totals{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	byModel := map[string][]Turn{}
	for _, turn := range t.turns {
		key := turn.ModelVersion
		if key == "" {
			key = turn.RequestedModel
		}
		byModel[key] = append(byModel[key], turn)
	}
	for model, turns := range byModel {
		out[model] = totalsOf(turns)
	}
	return out
}

func totalsOf(turns []Turn) Totals {
	var out Totals
	for _, turn := range turns {
		u := turn.TurnUsage.Clamped()
		out.Turns++
		out.InputTokens += u.InputTokens
		out.CachedInputTokens += u.CachedInputTokens
		out.CacheCreationInputTokens += u.CacheCreationInputTokens
		out.OutputTokens += u.OutputTokens
		out.ThoughtsTokens += u.ThoughtsTokens
		out.ToolUseTokens += u.ToolUseTokens
		out.TotalTokens += u.Total()
	}
	return out
}

// All 返回所有记录的副本。
func (t *Tracker) All() []Turn {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Turn, len(t.turns))
	copy(out, t.turns)
	return out
}

// RestoreTurns 追加已经入账的记录（例如从持久化账本读回），不重新计算，
// 也不触发任何回调；EventID 登记进幂等集合。
func (t *Tracker) RestoreTurns(turns ...Turn) {
	if t == nil || len(turns) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]struct{}{}
	}
	for _, turn := range turns {
		t.turns = append(t.turns, turn)
		if turn.EventID != "" {
			t.seen[turn.EventID] = struct{}{}
		}
	}
}

// Classify 判断一条持久化事件在用量账本里的角色：它是否携带一次模型调用
// 用量，以及这次调用是否属于旁路。持久化事件可能丢失 TurnComplete/Partial
// 标记，因此带非零 UsageMetadata 的非分片事件都按一次完整调用处理；压缩
// 摘要、side_usage 侧袋与 Branch 非空的子分支属于旁路；turn_usage 侧袋与
// 没有用量的普通事件不参与账本。
func Classify(ev *session.Event) (u TurnUsage, side bool, ok bool) {
	if ev == nil || ev.Partial {
		return TurnUsage{}, false, false
	}
	if _, model, su, ok := SideUsageFrom(ev.CustomMetadata); ok {
		su.EventID = ev.ID
		if !ev.Timestamp.IsZero() {
			su.At = ev.Timestamp
		}
		if su.ModelVersion == "" {
			su.ModelVersion = model
		}
		return su, true, true
	}
	if IsTurnContextEvent(ev.CustomMetadata) {
		return TurnUsage{}, false, false
	}
	if ev.UsageMetadata == nil {
		return TurnUsage{}, false, false
	}
	u = FromEvent(ev)
	if u.Empty() {
		return TurnUsage{}, false, false
	}
	if !ev.Timestamp.IsZero() {
		u.At = ev.Timestamp
	}
	side = ev.Actions.Compaction != nil || ev.Branch != ""
	return u, side, true
}

// NewTrackerFromEvents 回放持久化事件流，按 Classify 的口径重建会话账本；
// 用量只做累加，每轮的上下文结果由 turn_usage 侧袋单独提供。EventID 保证
// 重复回放不会重复计数。
func NewTrackerFromEvents(events []*session.Event) *Tracker {
	t := NewTracker()
	for _, ev := range events {
		u, side, ok := Classify(ev)
		if !ok {
			continue
		}
		if side {
			t.AppendSideUsage(u)
		} else {
			t.AppendUsage(u)
		}
	}
	return t
}
