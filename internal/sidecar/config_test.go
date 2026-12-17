package sidecar

import (
	"path/filepath"
	"testing"
)

func TestDataDir(t *testing.T) {
	// 默认目录是 ~/.myark：这里只放媒体库；模型权重另放 ~/.myark/models。
	t.Setenv("ARK_DATA_DIR", "")
	dir, err := DataDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != ".myark" || !filepath.IsAbs(dir) {
		t.Errorf("默认数据目录应是 ~/.myark 的绝对路径，实际 %q", dir)
	}

	// 环境变量可以把它改到别处；原样返回，不再拼接其他部分。
	override := filepath.Join(t.TempDir(), "data")
	t.Setenv("ARK_DATA_DIR", override)
	dir, err = DataDir()
	if err != nil || dir != override {
		t.Errorf("设置 ARK_DATA_DIR 后应原样返回 %q，实际 %q, %v", override, dir, err)
	}
}

func TestModelsDir(t *testing.T) {
	dir, err := ModelsDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "models" || filepath.Base(filepath.Dir(dir)) != ".myark" || !filepath.IsAbs(dir) {
		t.Errorf("默认模型目录应是 ~/.myark/models 的绝对路径，实际 %q", dir)
	}

	override := filepath.Join(t.TempDir(), "models")
	t.Setenv("ARK_MODELS_DIR", override)
	dir, err = ModelsDir()
	if err != nil || dir != override {
		t.Errorf("设置 ARK_MODELS_DIR 后应原样返回 %q，实际 %q, %v", override, dir, err)
	}
}
