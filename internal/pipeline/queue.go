// Package pipeline 是建库任务的编排层：Go 侧任务队列，驱动 Python sidecar 的离线队列。
package pipeline

import (
	"context"
	"errors"
	"time"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/pipeline: 尚未实现（当前为框架骨架）")

// Kind 是任务类型。
type Kind string

const (
	KindPhoto    Kind = "photo"    // 照片：EXIF → VLM 描述 → 人脸 → OCR → 向量化
	KindVideo    Kind = "video"    // 视频：抽帧 → 逐帧 VLM → 音轨转写 → 向量化
	KindDiary    Kind = "diary"    // 日记：分块 → 向量化
	KindFaceSync Kind = "faceSync" // 全库人脸聚类
)

// State 是任务状态。
type State string

const (
	StateQueued  State = "queued"
	StateRunning State = "running"
	StateDone    State = "done"
	StateFailed  State = "failed"
	StateSkipped State = "skipped"
)

// Task 是队列中的一个建库任务。
type Task struct {
	ID        int64     `json:"id"`
	Kind      Kind      `json:"kind"`
	Path      string    `json:"path"`    // 源文件路径
	PhotoID   int64     `json:"photoId"` // 对应的 source_photos.id
	State     State     `json:"state"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Queue 串行消费建库任务。
//
// 设计约束（见 docs/design.md §9）：
//   - 离线队列单任务串行，同一时间只有一个重型模型在算；
//   - 写入向量化走 /embed 的低优先级，查询请求始终优先；
//   - 任务状态需落库，sidecar 崩溃或空闲回收重启后可断点续跑。
type Queue struct{}

// New 创建任务队列。
func New() *Queue { return &Queue{} }

// Enqueue 把一个文件加入队列并返回任务。
func (q *Queue) Enqueue(ctx context.Context, kind Kind, path string) (Task, error) {
	return Task{}, ErrNotImplemented
}

// Run 开始消费队列，直到 ctx 被取消。每个任务完成后经回调报告进度。
func (q *Queue) Run(ctx context.Context, onProgress func(Task)) error { return ErrNotImplemented }
