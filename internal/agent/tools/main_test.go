package tools

import (
	"os"
	"testing"

	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/media/regionstest"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ark-tools-regions-")
	if err != nil {
		panic(err)
	}
	media.SetRegionDataFile(regionstest.Write(dir))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
