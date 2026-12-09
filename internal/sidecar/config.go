// Package sidecar 负责本地 Python 服务的进程守护与 HTTP 客户端。
//
// P0 定案为单进程单端口（见 docs/design.md §3）：
// 一个 Python 进程监听 127.0.0.1:8970，内部含在线（/embed）与离线（加工）两条队列。
package sidecar

import (
	"os"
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

// DataDir 返回 Ark 存放记忆库与模型权重的目录：
// macOS 上是 ~/Library/Application Support/ark，Windows 上是 %LOCALAPPDATA%\ark，
// 其他系统上是 $XDG_DATA_HOME/ark（未设置时为 ~/.local/share/ark）。
//
// 规则与 Python 服务里 models_dir() 的默认值一致，所以记忆库（ark.db）与模型权重（models/）
// 总在同一个目录下。这里不按应用名推算目录：MyGo 的应用名在不打包运行时跟随可执行文件名，
// 开发模式、打包后的应用会各用各的目录，记忆库就会随启动方式而变。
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
	var base string
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home, "Library", "Application Support")
	case "windows":
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			base = local
		} else {
			base = filepath.Join(home, "AppData", "Local")
		}
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			base = xdg
		} else {
			base = filepath.Join(home, ".local", "share")
		}
	}
	return filepath.Join(base, "ark"), nil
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
	DataDir    string // ~/Library/Application Support/ark
	Port       int    // 默认 DefaultPort
	Role       Role   // 默认 RoleAll
}
