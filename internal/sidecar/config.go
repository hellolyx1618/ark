// Package sidecar 负责本地 Python 服务的进程守护与 HTTP 客户端。
//
// P0 定案为单进程单端口（见 docs/design.md §3）：
// 一个 Python 进程监听 127.0.0.1:8970，内部含在线（/embed）与离线（加工）两条队列。
package sidecar

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// DefaultPort 是本地服务端口，仅绑定回环地址。
const DefaultPort = 8970

// Role 是 sidecar 二进制的启动角色。
//
// P0 只使用 RoleAll。拆分角色是保留的升级路径：若 M1 实测同进程并发不达标，
// 可改启动方式拆成两个进程，二进制与代码不用重写。
type Role string

const (
	RoleAll      Role = "all"      // P0：加工与 /embed 共用一个进程
	RoleMLWorker Role = "mlworker" // 预留：仅重型加工
	RoleEmbedder Role = "embedder" // 预留：仅常驻嵌入
)

// String 返回启动参数 --role 的取值。
func (r Role) String() string { return string(r) }

// DataDir 返回 Ark 存放媒体库的目录：~/.myark。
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

// DefaultBinaryPath 返回 sidecar 可执行文件的默认位置。
// 发布版随 Ark.app 打包；开发版优先用 ARK_SIDECAR_BINARY，其次从 PATH 或工作区 .venv 查找。
func DefaultBinaryPath() string {
	if path := os.Getenv("ARK_SIDECAR_BINARY"); path != "" {
		return path
	}
	if path, err := exec.LookPath("ark-sidecar"); err == nil {
		return path
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	relative := []string{"sidecar/.venv/bin/ark-sidecar"}
	if runtime.GOOS == "windows" {
		relative = []string{"sidecar/.venv/Scripts/ark-sidecar.exe"}
	}
	for dir := filepath.Dir(exe); ; dir = filepath.Dir(dir) {
		for _, rel := range relative {
			path := filepath.Join(dir, filepath.FromSlash(rel))
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return ""
}

// EmbedPriority 是 /embed 请求的优先级：查询请求优先于建库写入。
type EmbedPriority string

const (
	PriorityQuery EmbedPriority = "query" // 用户提问时的问句向量化
	PriorityIndex EmbedPriority = "index" // 建库时的写入向量化
)

// Config 是 Manager 拉起 sidecar 所需的配置。
type Config struct {
	BinaryPath string // PyInstaller 产物的路径（开发期为 Python 入口）
	DataDir    string // ~/.myark
	ModelsDir  string // ~/.myark/models
	Port       int    // 默认 DefaultPort
	Role       Role   // 默认 RoleAll
	HFEndpoint string // 非空时覆盖父进程 HF_ENDPOINT，空串表示继承父进程环境
}
