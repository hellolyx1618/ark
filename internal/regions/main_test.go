package regions

import (
	"os"
	"testing"

	"github.com/hellolyx1618/ark/internal/regions/regionstest"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ark-regions-test-")
	if err != nil {
		panic(err)
	}
	SetRegionDataFile(regionstest.Write(dir))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
