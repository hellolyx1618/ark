# Ark

本地优先的桌面端个人记忆 Agent：把照片、视频、日记等个人资料加工成结构化记忆库，通过对话检索与回忆。

当前状态：**M1 进行中**。最小链路已跑通：在应用的“导入”页选择照片，本地的看图模型写出画面描述，
Go 侧把描述变成向量、与照片一起写入 SQLite，之后用问句就能检索到这条记忆。
对话页已接入 Agent：提问后由 DeepSeek（默认 `deepseek-flash`）检索本机记忆并流式生成回答；设置页可配置供应商、模型、接口地址和本机 API Key，也可切到 GLM / OpenAI / Ollama。
记忆页的时间轴已经按拍摄时间分组显示真实记忆；人物页支持手动添加、改名、合并、忽略，点击人物可进入该人物的记忆时间轴。
导入照片时会用 insightface 检测人脸并保存 512 维向量，一批照片导入完成后自动聚类生成人物；人物页也可手动点“重新聚类”。人脸模型未下载时照片照常导入，只是跳过人脸检测。
地图页仍是占位；视频转写、文字识别和进程守护尚未实现，相关方法仍返回"尚未实现"。

## 目录结构

```
ark/
├── main.go                 应用入口（MyGo 主进程）
├── mygo.json               MyGo 配置（应用名、标识符、版本）
├── internal/               Go 侧
│   ├── gui/                原生界面：MyGo 原生 UI，纯 Go 绘制，不使用网页
│   ├── icons/              Lucide 图标函数（自动生成）与生成器
│   ├── app/                服务层与跨进程事件
│   ├── agent/              检索工具与对话运行器（adk-go 事件桥接）
│   ├── llm/                对话模型供应商注册表
│   ├── model/              领域类型与常量（照片、人物、消息、导入任务）
│   ├── pipeline/           把一张照片加工成记忆（看图描述 → 向量化 → 入库）
│   ├── sidecar/            本地 Python 服务的守护与客户端（含测试用的替身 sidecartest）
│   └── store/              SQLite schema 与存储层
├── models/                 开发期本地模型权重（不入库；发布版默认 ~/.myark/models）
└── sidecar/                Python 本地模型服务（FastAPI，127.0.0.1:8970）
```

## 开发

前置：Go 1.27+、Python 3.11+（仅 Python 服务需要）。界面是原生 UI，不需要 npm、Node 或 Bun。

```bash
go tool mygo dev      # 启动开发版应用，修改 Go 代码后自动重新构建并重启
go tool mygo vet      # Go vet，并检查原生 UI 的常见错误
go tool mygo build    # 打包应用到 build/
```

```bash
go build ./...        # 编译 Go 侧（零 cgo，可用 CGO_ENABLED=0 验证）
go test ./...         # Go 测试
```

测试用到的文件型数据库固定写在各测试包目录下的 `ark.db`（例如 `internal/store/ark.db`），
都在项目目录内并已被 `.gitignore` 忽略；每次测试前清理，结束后自动删除。内存库测试不受影响。

### 图标

界面图标统一使用 [Lucide](https://lucide.dev)，全部生成在
[`internal/icons/icons_gen.go`](internal/icons/icons_gen.go)。每个图标是一个独立函数
（如 `icons.Search`、`icons.ChevronRight`），第一次使用时才解析并缓存；没有全量图标
注册表，所以程序里没用到的图标不会进入最终二进制。导航、按钮、菜单、状态与路径图标
都用 Lucide，不再用文字符号或 emoji 代替图标。

```go
ui.Icon(icons.Search()).Style(
    s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted),
)
```

宽度、高度和颜色都接受 MyGo 的信号或函数，因此可以随布局和主题变化。重新生成图标：

```bash
go generate ./internal/icons   # 下载固定版本的 lucide-static，离线时用 -src 指向本地图标目录
```

Lucide 版本在 `internal/icons/gen/main.go` 的 `defaultVersion` 中固定。图标许可证见
[`internal/icons/LICENSE`](internal/icons/LICENSE)。少数 Lucide 别名会映射出相同的 Go
名称（如 `arrow-down-0-1` 和 `arrow-down-01`），生成器会给后者加 `Alias` 后缀以保证
两者都能访问。

## 在应用里导入照片

应用不会自己启动本地模型服务，需要先在终端把它启动起来（见下一节），再启动应用：

```bash
cd sidecar && ARK_MODELS_DIR=../models uv run ark-sidecar   # 第一个终端
go tool mygo dev                                             # 第二个终端
```

在侧栏进入“导入”页，点击右上角的“添加照片…”并选择照片。照片逐张处理，每张约 3 到 5 秒，
页面上会显示它的画面描述；处理失败的会写明原因，可以点“重试没有完成的”再来一次。
已经导入过的照片再次选择时会跳过，不会产生重复的记忆。

导入时会解析照片的 EXIF 拍摄时间与 GPS 坐标：时间优先取 `DateTimeOriginal`，没有时回退到文件修改时间；
坐标写入 `latitude`/`longitude`。逆地理编码（坐标转地名）尚未接入。

- 记忆库是 `~/.myark/ark.db`；模型权重单独放在 `~/.myark/models/`，Agent 工作文件在 `~/MyArk`。
  当前开发阶段不做旧库迁移，旧应用数据目录中的数据库不会自动导入。
- 开发或测试时不想动真实的记忆库，可以用环境变量 `ARK_ROOT_DIR` 把数据根目录（数据库、人设、记忆、模型）指到别处；Agent 工作区用 `ARK_WORKSPACE_DIR` 覆盖。
- 应用启动时不自动拉起本地模型服务；在“设置 → 本地模型”里可以启动、关闭、重启，并查看模型下载与加载状态。
- 本地模型服务没有运行时，导入页和侧栏仍会提示“本地模型服务没有运行”。
- iPhone 默认拍摄的 HEIC/HEIF 照片可原生导入；sidecar 用 `pillow-heif` 解码，时间轴缩略图由 sidecar 转成 JPEG 后显示。

导入后回到“对话”页输入问句（如“我的结婚照”），Agent 会通过 `search_memory` / `query_photos_by_people` 查本机记忆，并把回答逐字显示出来。
对话会话与消息保存在本机 SQLite；关闭应用再打开，侧栏会话列表和消息流都会恢复，Agent 也会读取最近消息作为多轮上下文。
检索带相关性阈值：问句与最近记忆的向量距离过大时，工具不返回内容，Agent 应直接说明没有找到。
首次使用先在“设置”页填 DeepSeek API Key；没填时对话会明确报错。本地服务没有运行时，记忆检索工具不可用，界面仍会提示启动它。

Agent 也可以通过 `run_command` 在本机执行 shell 命令：命令默认在当前会话目录运行；在会话目录内执行
不需要审批，也可以把 `cwd` 指到用户主目录内已有的其它目录，此时会先请求用户批准。命令没有交互输入，可设超时
（默认 120 秒，最长 10 分钟），超时或停止生成时会终止整个进程组，非零退出码和 stdout / stderr
会一起返回，超长输出只保留首尾。命令以当前用户权限执行，不经过文件工具的敏感路径过滤；会话目录外的命令请在批准前确认内容。
最终回答里出现的 Agent 工作区文件路径会显示为可点击的文件名，点击后在右侧栏预览；
`run_command` 创建、尚未进入生成物索引的文件也能这样打开。

## Agent 评测

`cmd/ark-eval` 用真实模型跑完整的 Agent 链路，使用临时数据库和 fixture，不会改真实记忆库。
例如：

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval -suite photos -judge-model deepseek-flash
```

用例与 fixture 在 [`evals/`](evals/)，说明见 [`evals/README.md`](evals/README.md)。报告写到 `eval-results/<时间>/`，
包含通过率、工具统计、失败检查和每个用例的完整 trace。

## Python 服务

Python 服务在 `sidecar/` 下用 uv 管理，需要 Python 3.11+。包来源固定为清华镜像。

```bash
cd sidecar
uv sync --extra dev --extra embedding --extra vlm --extra faces  # 含 MLX 运行时、看图模型与 insightface
uv run pytest                           # 服务的测试；已下载模型时会一并检验真实的向量化与照片描述
uv run ark-sidecar                      # 启动服务，监听 127.0.0.1:8970
```

### 下载模型

服务启动时只加载已下载的模型，不会自己联网下载。首次使用先下载两个模型，共约 3.5 GB；需要人脸识别时再下载约 275 MB 的 buffalo_l 模型包：

```bash
cd sidecar
ARK_MODELS_DIR=../models HF_ENDPOINT=https://hf-mirror.com uv run python -c \
  "from ark_sidecar.core import model_store; print(model_store.download('Qwen3-Embedding-0.6B-4bit-DWQ'))"
ARK_MODELS_DIR=../models HF_ENDPOINT=https://hf-mirror.com uv run python -c \
  "from ark_sidecar.core import model_store; print(model_store.download('Qwen3-VL-4B-Instruct-4bit'))"
ARK_MODELS_DIR=../models uv run python -c \
  "from ark_sidecar.core import model_store; print(model_store.download('insightface'))"
```

- 发布版模型默认放在 `~/.myark/models/`；上面的 `ARK_MODELS_DIR` 把它放到仓库根目录的 `models/` 下，便于开发。
- 模型下载镜像也可在“设置 → 本地模型”里配置；上面的 `HF_ENDPOINT` 只用于命令行下载，能直接访问 Hugging Face 时可以去掉。
- 之后启动服务时要带上同一个 `ARK_MODELS_DIR`。模型未下载时服务照常启动，但 `/embed` 与 `/process/photo` 返回 503。
- 嵌入模型锁定为 `Qwen3-Embedding-0.6B-4bit-DWQ`：6 亿参数，4 位 DWQ 量化，1024 维，权重约 335 MB。加载时会核对权重精度，目录里放了其他精度的权重时模型不会加载，`/embed` 返回 503。
- 看图模型默认用 `Qwen3-VL-4B-Instruct-4bit`：约 40 亿参数，4 位量化，权重约 3.1 GB。服务启动时不加载它，第一次提交照片时才加载（几秒）；之后单张照片约 3 到 5 秒。
- 人脸模型锁定为 `insightface==2.1` + `buffalo_l`，输出 512 维向量；模型包解压到 `<ARK_MODELS_DIR>/buffalo_l`，由 insightface 直接加载该目录。下载时会校验官方 Release 的 SHA-256。insightface 库代码是 MIT，但预训练权重仅限非商业研究，商用前需单独取得授权。
- 人脸检测按需加载；模型没下载时 `/process/photo` 仍返回描述，`faces` 为空。导入一批照片后会自动聚类，也可以在人物页点“重新聚类”。
- iPhone 默认拍摄的 HEIC/HEIF 照片由 sidecar 的 `pillow-heif` 插件解码；`/process/thumb` 会把它们转成 JPEG 缩略图给 GUI 显示。

### 验证 Go 侧到服务的完整链路

服务运行期间，下面的测试会通过真实的模型向量化记忆并检索：

```bash
ARK_E2E_SIDECAR=1 go test ./internal/agent -run TestSearchMemoryWithRealSidecar
```

### 验证从导入照片到检索的完整链路

同样需要服务运行，并且已下载看图模型。下面的测试导入一张程序生成的画，把它变成一条记忆，再确认它能从几条无关的记忆中被检索出来：

```bash
ARK_E2E_SIDECAR=1 go test ./internal/pipeline -run TestImportPhotoWithRealSidecar
```

要换成自己的照片，同时指定照片路径和用来找它的问句：

```bash
ARK_E2E_SIDECAR=1 ARK_E2E_PHOTO=/path/to/photo.jpg ARK_E2E_QUERY=" 问句 " \
  go test ./internal/pipeline -run TestImportPhotoWithRealSidecar
```

`faces` 组已锁定 `insightface==2.1` 与 `onnxruntime==1.32.0`；模型包来源和许可证见上文。

## 许可

Ark 的源代码采用 [MIT License](LICENSE) 发布。

第三方内容不在本项目许可范围内，各自遵循原始许可：

- Lucide 图标见 [`internal/icons/LICENSE`](internal/icons/LICENSE)。
- `thirdparty/datavageoatlas/` 的离线行政区划边界数据来自 DataV GeoAtlas，仅供学习交流，不在 MIT 许可范围内，见该目录的 [README](thirdparty/datavageoatlas/README.md)。
- 模型权重不随仓库分发，下载和使用须遵守各自的模型许可；其中 `buffalo_l` 预训练权重仅限非商业研究。
