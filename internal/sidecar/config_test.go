package sidecar

import (
	"path/filepath"
	"testing"
)

func TestDataDir(t *testing.T) {
	// 默认目录以 ark 结尾：记忆库与 Python 服务的模型权重（ark/models）放在同一个目录下。
	// 具体位置随系统而定（见 DataDir 的说明），这里不逐个系统重复那条规则。
	dir, err := DataDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "ark" || !filepath.IsAbs(dir) {
		t.Errorf("默认数据目录应是名为 ark 的绝对路径，实际 %q", dir)
	}

	// 环境变量可以把它改到别处；原样返回，不再拼接其他部分。
	override := filepath.Join(t.TempDir(), "data")
	t.Setenv("ARK_DATA_DIR", override)
	dir, err = DataDir()
	if err != nil || dir != override {
		t.Errorf("设置 ARK_DATA_DIR 后应原样返回 %q，实际 %q, %v", override, dir, err)
	}
}
