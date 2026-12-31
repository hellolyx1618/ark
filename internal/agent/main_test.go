package agent

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "ark-agent-test-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("ARK_ROOT_DIR", root)
	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
