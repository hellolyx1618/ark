package chat

import (
	"encoding/json"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"

	"github.com/hellolyx1618/ark/internal/domain"
)

// approvalFileDiff 从审批 interrupt 的 payload 中解出结构化 diff 与说明文案。
// 只有带 kind=file_diff 的新审批才会返回非 nil；旧审批继续走纯文本 Detail。
func approvalFileDiff(metadata types.Metadata) (*domain.FileDiff, string) {
	if len(metadata) == 0 {
		return nil, ""
	}
	payload, ok := metadata["payload"]
	if !ok || payload == nil {
		return nil, ""
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, ""
	}
	var p struct {
		Kind string           `json:"kind"`
		Note string           `json:"note"`
		Diff *domain.FileDiff `json:"diff"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Kind != domain.ApprovalKindFileDiff || p.Diff == nil || p.Diff.Path == "" {
		return nil, ""
	}
	return p.Diff, p.Note
}

// toolResultFileDiff 从 ToolCallResultEvent.Metadata 中解出 write/edit 成功后的
// 文件 diff；没有或解析失败时返回 nil，此时工具详情回退到原始 JSON。
func toolResultFileDiff(metadata types.Metadata) *domain.FileDiff {
	if len(metadata) == 0 {
		return nil
	}
	value, ok := metadata[domain.FileDiffMetadataKey]
	if !ok || value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var diff domain.FileDiff
	if err := json.Unmarshal(raw, &diff); err != nil || diff.Path == "" {
		return nil
	}
	return &diff
}
