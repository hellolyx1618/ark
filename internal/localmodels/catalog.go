// Package localmodels 定义 Ark 内置且不可编辑的本地模型清单。
//
// Python sidecar 负责实际下载与推理；这里的 catalog 负责 Go 侧 UI 展示与操作能力。
// 两侧的模型 ID 必须一致（见 sidecar/tests/test_catalog_consistency.py）。
package localmodels

import (
	"os"
	"path/filepath"
)

// 与 Python 配置保持一致：人脸权重目录固定为 buffalo_l。
// 详情链接指向国内镜像所用的 Hugging Face 数据集副本；它不是常规模型仓库。
const (
	faceModelPackage     = "buffalo_l"
	faceModelDetailURL   = "https://huggingface.co/datasets/Gourieff/ReActor/blob/main/models/buffalo_l.zip"
	faceModelDetailLabel = "Gourieff/ReActor · buffalo_l.zip"
)

// faceModelFiles 与 sidecar 的 model_store.is_downloaded 判定保持一致。
var faceModelFiles = []string{
	"det_10g.onnx",
	"w600k_r50.onnx",
	"2d106det.onnx",
	"1k3d68.onnx",
	"genderage.onnx",
}

// Descriptor 描述一个内置模型。
type Descriptor struct {
	ID              string
	Kind            string // vlm | embedding | faces | asr
	Group           string
	GroupLabel      string
	Label           string
	Description     string
	Repo            string
	Default         bool
	Selectable      bool
	Pinned          bool
	RequiresReindex bool
	Enabled         bool
	Reason          string
	Memory          string  // 展示给用户的运行时内存预估文案
	MemoryMinGB     float64 // 运行时内存预估下限，用于服务总览
	MemoryMaxGB     float64 // 运行时内存预估上限，用于服务总览
}

// DetailURL 返回模型详情页 URL。普通模型指向 Hugging Face 仓库；
// faces 指向镜像所用的 Hugging Face 数据集文件，官方 GitHub Release 是回退源。
func (d Descriptor) DetailURL() string {
	if d.Kind == "faces" {
		return faceModelDetailURL
	}
	if d.Repo == "" {
		return ""
	}
	return "https://huggingface.co/" + d.Repo
}

// DetailLabel 返回详情链接的显示文字。
func (d Descriptor) DetailLabel() string {
	if d.Kind == "faces" {
		return faceModelDetailLabel
	}
	return d.Repo
}

// DetailPrefix 返回详情链接行的前缀，避免把数据集误标成模型仓库。
func (d Descriptor) DetailPrefix() string {
	if d.Kind == "faces" {
		return "详情："
	}
	if d.Repo == "" {
		return ""
	}
	return "仓库："
}

// Downloadable 报告该模型是否允许从 UI 发起下载。
// faces 没有 HF 模型仓库，但镜像数据集与官方 Release 都是固定来源。
func (d Descriptor) Downloadable() bool {
	return d.Enabled && (d.Repo != "" || d.Kind == "faces")
}

// Loadable 报告该模型下载后是否可以在当前进程内运行。
// ASR 的转写端点尚未接入，因此只下载、不运行；其余模型可通过 /models/load 加载。
func (d Descriptor) Loadable() bool {
	return d.Enabled && d.Kind != "asr"
}

// DownloadedAt 按与 Python model_store.is_downloaded 相同的规则检查本地权重，
// 让 sidecar 未启动时也能显示磁盘上的真实下载状态。
func (d Descriptor) DownloadedAt(root string) bool {
	if root == "" {
		return false
	}
	if d.Kind == "faces" {
		dir := filepath.Join(root, faceModelPackage)
		for _, name := range faceModelFiles {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || !info.Mode().IsRegular() {
				return false
			}
		}
		return true
	}
	dir := filepath.Join(root, d.ID)
	config, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil || !config.Mode().IsRegular() {
		return false
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.safetensors"))
	if err != nil {
		return false
	}
	for _, match := range matches {
		if info, err := os.Stat(match); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

var catalog = []Descriptor{
	{
		ID:          "Qwen3-VL-4B-Instruct-4bit",
		Kind:        "vlm",
		Group:       "vlm",
		GroupLabel:  "照片描述模型",
		Label:       "Qwen3-VL-4B-Instruct-4bit",
		Description: "照片描述固定档，约 3.1 GB 权重；含视觉编码器与 KV 缓存",
		Repo:        "mlx-community/Qwen3-VL-4B-Instruct-4bit",
		Default:     true,
		Selectable:  false,
		Enabled:     true,
		Reason:      "固定默认，照片描述不提供切换",
		Memory:      "常驻 4–6 GB",
		MemoryMinGB: 4,
		MemoryMaxGB: 6,
	},
	{
		ID:              "Qwen3-Embedding-0.6B-4bit-DWQ",
		Kind:            "embedding",
		Group:           "embedding",
		GroupLabel:      "文本检索模型",
		Label:           "Qwen3-Embedding-0.6B-4bit-DWQ",
		Description:     "1024 维文本向量，随服务启动常驻；切换版本需要重建索引",
		Repo:            "mlx-community/Qwen3-Embedding-0.6B-4bit-DWQ",
		Selectable:      false,
		Pinned:          true,
		RequiresReindex: true,
		Enabled:         true,
		Reason:          "向量空间与检索索引绑定，不能切换或卸载",
		Memory:          "常驻 0.6–1 GB",
		MemoryMinGB:     0.6,
		MemoryMaxGB:     1,
	},
	{
		ID:          "insightface",
		Kind:        "faces",
		Group:       "faces",
		GroupLabel:  "人脸模型",
		Label:       "insightface / buffalo_l",
		Description: "人物聚类用的人脸检测与 512 维 ArcFace 向量",
		Selectable:  false,
		Enabled:     true,
		Reason:      "按需加载，可与照片描述模型共存",
		Memory:      "按需 0.5–1 GB",
		MemoryMinGB: 0.5,
		MemoryMaxGB: 1,
	},
	{
		ID:          "Qwen3-ASR-0.6B-8bit",
		Kind:        "asr",
		Group:       "asr",
		GroupLabel:  "视频转写模型",
		Label:       "Qwen3-ASR-0.6B-8bit",
		Description: "视频音轨转写模型，可下载；转写端点尚未接通",
		Repo:        "mlx-community/Qwen3-ASR-0.6B-8bit",
		Selectable:  false,
		Enabled:     true,
		Reason:      "只允许下载；转写功能接通前不加载、不卸载",
		Memory:      "准备中 0.6–1 GB",
		MemoryMinGB: 0.6,
		MemoryMaxGB: 1,
	},
}

// All 返回 catalog 的副本。
func All() []Descriptor {
	return append([]Descriptor(nil), catalog...)
}

// Get 按模型 ID 查找内置描述。
func Get(id string) (Descriptor, bool) {
	for _, descriptor := range catalog {
		if descriptor.ID == id {
			return descriptor, true
		}
	}
	return Descriptor{}, false
}

// IDs 返回全部内置模型 ID。
func IDs() []string {
	ids := make([]string, 0, len(catalog))
	for _, descriptor := range catalog {
		ids = append(ids, descriptor.ID)
	}
	return ids
}
