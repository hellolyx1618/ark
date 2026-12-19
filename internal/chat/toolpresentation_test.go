package chat

import (
	"strings"
	"testing"
)

func TestSummarizeTruncatedReadFile(t *testing.T) {
	raw := []byte(`{"path":"/Users/flyme/notes.md","content":"abc","size":40960,"total_size":1048576,"truncated":true,"next_offset":40960}`)
	got := summarizeReadFileResult(raw)
	for _, want := range []string{"已读取", "notes.md", "已截断", "40.0 KB", "1.0 MB"} {
		if !strings.Contains(got, want) {
			t.Errorf("truncated read summary = %q, want %q", got, want)
		}
	}
}
