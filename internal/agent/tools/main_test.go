package tools

import (
	"os"
	"testing"

	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/regions/regionstest"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ark-tools-regions-")
	if err != nil {
		panic(err)
	}
	regions.SetRegionDataFile(regionstest.Write(dir))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
