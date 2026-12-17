// Package config 管理 Ark 的全局目录配置。
package config

import (
	"os"
	"path/filepath"
)

// DataDir 返回 Ark 存放媒体库和会话数据的目录：~/.myark。
//
// 模型权重放在同级的 ~/.myark/models，见 ModelsDir。Agent 生成物放在用户可见的 ~/MyArk，
// 三个目录各管一类数据，不按应用名推算：MyGo 的应用名在不打包运行时跟随可执行文件名，
// 开发模式、打包后的应用会各用各的目录，媒体库就会随启动方式而变。
//
// 环境变量 ARK_DATA_DIR 可以把数据目录改到别处，供开发与测试使用；目录不存在时会创建。
func DataDir() (string, error) {
	if dir := os.Getenv("ARK_DATA_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".myark"), nil
}

// ModelsDir 返回模型权重目录：~/.myark/models。
//
// 这是用户主目录下的隐藏目录，只放下载的模型文件；媒体库仍在 DataDir。
// 环境变量 ARK_MODELS_DIR 可以覆盖，供开发与测试使用。
func ModelsDir() (string, error) {
	if dir := os.Getenv("ARK_MODELS_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".myark", "models"), nil
}
