package chat

import (
	"testing"

	"ark/internal/config"
)

func testPaths(t *testing.T) config.Paths {
	t.Helper()
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return paths
}
