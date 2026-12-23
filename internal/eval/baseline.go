package eval

import (
	"encoding/json"
	"os"
	"sort"
)

type CaseChange struct {
	ID     string `json:"id"`
	Before bool   `json:"before"`
	After  bool   `json:"after"`
}

type BaselineComparison struct {
	Regressions  []CaseChange `json:"regressions,omitempty"`
	Improvements []CaseChange `json:"improvements,omitempty"`
	New          []CaseChange `json:"new,omitempty"`
	Removed      []CaseChange `json:"removed,omitempty"`
}

func LoadReport(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		return Report{}, err
	}
	return report, nil
}

// CompareReports 按用例 ID 比较上一次和这一次的通过结果。新增/删除的用例
// 单列，不视作回归；回归是上次通过、这次失败。
func CompareReports(previous, current Report) BaselineComparison {
	var out BaselineComparison
	old := make(map[string]CaseResult, len(previous.Cases))
	for _, c := range previous.Cases {
		old[c.ID] = c
	}
	seen := make(map[string]bool, len(current.Cases))
	for _, c := range current.Cases {
		seen[c.ID] = true
		prev, ok := old[c.ID]
		if !ok {
			out.New = append(out.New, CaseChange{ID: c.ID, After: c.Pass})
			continue
		}
		switch {
		case prev.Pass && !c.Pass:
			out.Regressions = append(out.Regressions, CaseChange{ID: c.ID, Before: prev.Pass, After: c.Pass})
		case !prev.Pass && c.Pass:
			out.Improvements = append(out.Improvements, CaseChange{ID: c.ID, Before: prev.Pass, After: c.Pass})
		}
	}
	for _, c := range previous.Cases {
		if !seen[c.ID] {
			out.Removed = append(out.Removed, CaseChange{ID: c.ID, Before: c.Pass})
		}
	}
	sort.Slice(out.New, func(i, j int) bool { return out.New[i].ID < out.New[j].ID })
	for _, list := range [][]CaseChange{out.Regressions, out.Improvements, out.Removed} {
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}
	return out
}
