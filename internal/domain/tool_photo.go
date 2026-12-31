package domain

import "encoding/json"

// PhotoHit 是工具返回给模型看的精简照片字段；避免把整条记录和时间指针都塞进 prompt。
//
// 它同时是界面上的证据条目：检索类工具的命中直接挂在工具卡上，
// 不再有一层重复的证据投影。
//
// 注意 People 是切片，**类型不可比较**：比较证据要按 ID 逐项比。
type PhotoHit struct {
	ID         int64    `json:"id"`
	Caption    string   `json:"caption,omitempty"`
	PlaceName  string   `json:"placeName,omitempty"`
	TsStart    string   `json:"tsStart,omitempty"`
	People     []string `json:"people,omitempty"`
	OriginPath string   `json:"originPath,omitempty"`
}

// PhotoHits 把照片库记录转成给模型看的精简命中。
func PhotoHits(items []Photo) []PhotoHit {
	out := make([]PhotoHit, 0, len(items))
	for _, it := range items {
		hit := PhotoHit{
			ID:         it.ID,
			Caption:    it.Caption,
			PlaceName:  it.PlaceName,
			People:     it.People,
			OriginPath: it.OriginPath,
		}
		if it.TsStart != nil {
			hit.TsStart = it.TsStart.Local().Format("2006-01-02 15:04")
		}
		out = append(out, hit)
	}
	return out
}

// PhotoHitsFromResult 从工具返回的原始 JSON 里解出照片命中。
//
// 工具结果有三种形状：直接数组、包在 result 里的数组、包在 output 里的数组。
func PhotoHitsFromResult(raw []byte) []PhotoHit {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		Result []PhotoHit `json:"result"`
		Output []PhotoHit `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		if items := cleanPhotoHits(wrapped.Result); len(items) > 0 {
			return items
		}
		if items := cleanPhotoHits(wrapped.Output); len(items) > 0 {
			return items
		}
	}
	var direct []PhotoHit
	if err := json.Unmarshal(raw, &direct); err == nil {
		return cleanPhotoHits(direct)
	}
	return nil
}

// cleanPhotoHits 丢掉空条目。
func cleanPhotoHits(items []PhotoHit) []PhotoHit {
	out := make([]PhotoHit, 0, len(items))
	for _, item := range items {
		if item.ID == 0 && item.OriginPath == "" && item.Caption == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}
