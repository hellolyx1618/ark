# ark-sidecar

Ark 的本地模型服务。它作为 Ark 桌面应用的独立进程运行，只监听本机回环地址
`127.0.0.1:8970`，负责：

- 文本向量化（`POST /embed`）：嵌入模型为 `Qwen3-Embedding-0.6B-4bit-DWQ`，输出 1024 维向量；
- 照片加工（`POST /process/photo`）：本地视觉模型生成画面描述，同时解析 EXIF 拍摄时间与 GPS；
- 人脸检测（`/process/photo` 的 `faces` 字段、`POST /cluster/faces`）：insightface `buffalo_l`，512 维向量；
- 缩略图解码（`POST /process/thumb`）：把 HEIC 等格式转成 JPEG；
- 模型管理与下载（`/models`）：列出模型、下载、取消下载、加载与卸载。

服务不负责对话逻辑，也不持有业务数据；对话、会话、照片记录和设置由 Ark 的 Go
主进程管理。没有下载模型时服务仍可启动，但 `/embed` 和 `/process/photo` 会返回 503。
视频加工与 OCR 尚未接入。

## 安装

需要 Python 3.11+ 和 [uv](https://docs.astral.sh/uv/)。基础依赖只包含 HTTP 服务与图像编解码，
模型相关的重型依赖按工位拆成可选组：

```bash
cd sidecar
uv sync --extra dev --extra embedding --extra vlm --extra faces
```

依赖默认从官方 PyPI 安装。国内本机访问官方 PyPI 较慢时，可以在用户级配置
`~/.config/uv/uv.toml` 里配置 proxy index，让解析和下载走镜像、`uv.lock` 仍保持官方地址
（不要写进仓库配置）：

```toml
preview-features = ["proxy-index"]

[[index]]
name = "pypi"
url = "https://pypi.org/simple/"

[[proxy-index]]
name = "tuna"
url = "https://pypi.tuna.tsinghua.edu.cn/simple/"
artifact-base-url = "https://pypi.tuna.tsinghua.edu.cn/packages/"
proxy-for = "pypi"
```

配置后照常执行 `uv sync`；`uv lock --check` 应通过，`uv.lock` 不应被改写。proxy-index 目前是
uv 的 preview 功能，不同版本的行为可能变化；不再需要加速时删掉这段配置即可。

如果只是临时换源，也可以用 `UV_DEFAULT_INDEX` 环境变量，但这会让 uv 重新解析并把
`uv.lock` 改成镜像地址，提交前需要还原 lock。

`--extra embedding`、`--extra vlm` 和 `--extra faces` 分别安装文本向量、视觉理解和人脸模型
所需的运行时。本地模型运行时（MLX）面向 Apple Silicon。

## 运行

```bash
cd sidecar
uv run ark-sidecar
```

默认监听 `127.0.0.1:8970`，可用 `--port` 指定端口。模型目录默认是 `~/.myark/models`，
可用 `ARK_MODELS_DIR` 覆盖；模型下载端点可用 `HF_ENDPOINT` 指定。完整说明、架构与第三方
许可信息见仓库根目录的 [README](../README.md)。

## 测试

```bash
cd sidecar
uv run pytest
```

需要真实模型的端到端测试从仓库根目录执行，说明见[开发文档](../docs/development.md)。

## 许可

Ark 的源代码采用 [MIT License](LICENSE) 发布。模型权重不随本包分发，下载和使用须遵守各自
的模型许可；其中 `insightface` / `buffalo_l` 预训练权重仅限非商业研究，商用前需要单独
获得授权。
