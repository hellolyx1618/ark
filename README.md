# Ark

本地优先的桌面端个人记忆 Agent：把本机照片加工成带描述、拍摄时间、地点、人物和向量的记忆库，再通过对话检索、回忆与整理。界面是 Go 原生桌面 UI（MyGo），本地模型推理由独立的 Python sidecar 完成，照片和记忆默认只保存在本机。

当前版本 **0.1.0**，处于早期开发阶段，主要在 macOS / Apple Silicon 上开发和验证。下面列出的是当前代码已经具备的能力；尚未完成的部分见[现状与限制](#现状与限制)。

## 主要能力

### 对话

对话页是 Ark 的主要入口：左栏管理会话，中间是带执行过程的问答流，右侧栏按需展开交付文件和照片结果。

- 与 Agent 多轮对话，回答流式输出并支持 Markdown 渲染；可以随时停止生成，失败时显示错误信息和错误码。
- 一轮对话中的思考、工具调用、中间说明和审批收进可折叠的“处理过程”，结束后收起为思考次数、工具步数和用时的摘要；工具行展示动作、主要参数与结果，点开可查看原始输入 / 输出，命令工具直接展示 stdout / stderr，文件写入与编辑展示差异。
- 对话可以调用本机照片、文件、记忆、导入任务和命令工具，过程与结果都保留在会话里。
- 需要人工确认的操作会暂停本轮并显示审批卡片；命令会列出完整命令、工作目录和超时，文件修改会展示差异。批准后继续执行，拒绝的决定会交回 Agent。
- 会话自动保存并自动生成标题，支持改名、删除；删除会话会同时清理它的会话目录和生成物。
- 本轮的交付文件会在回答末尾列出，正文中的会话文件路径会变成可点击的链接，点击后从右侧栏预览文本、Markdown 和图片。
- 照片检索结果会在回答中给出缩略图，并可在右侧栏查看整轮结果；照片详情包含画面描述、时间、地点和人物。
- 回答支持复制和本地的赞 / 踩标记；每轮展示 token 用量及提供方 / 模型、缓存命中和输入输出明细。

### 照片与媒体库

- 从“导入”页添加照片或文件夹，支持 `jpg` / `jpeg` / `png` / `heic` / `heif` / `webp` / `gif` / `bmp` / `tif` / `tiff`。
- 每张照片在本地由视觉理解模型生成画面描述，解析 EXIF 拍摄时间与 GPS 坐标，再由文本嵌入模型生成 1024 维向量，写入 SQLite + sqlite-vec。
- 导入任务可以关联来源会话和本批成功导入的照片；Agent 也可以在对话里创建、查询、取消和重试导入任务。
- 媒体库提供时间轴和地图两种视图；地图可以拖动平移、使用滚轮或触控板捏合缩放（macOS 上触控板双指滑动平移、⌘ + 滚动缩放），并一键重置视角。支持按年份、人物、地点筛选，人物筛选可选“任一人”或“同框”，也可以直接搜索画面内容（本地嵌入服务不可用时会退回文字匹配）。
- 移入“最近删除”和恢复。删除只修改媒体库标记，不删除原始文件。
- 地图视图按经纬度把照片聚成地点簇，并用离线行政区划边界识别省 / 市 / 区县名（边界数据首次使用时下载到本机）；不加载在线底图，不请求逆地理编码服务。

### 人物

- 导入照片时用 insightface 检测人脸并保存 512 维向量；一批任务完成后自动聚类，人物页也可以手动“重新聚类”。
- 人物页支持全部 / 待命名 / 我 / 已忽略分页，搜索和排序，改名、合并、忽略与恢复、设为“本人”。
- 设为“本人”会记录到用户档案，之后查询里的“我”会按该人物解析。
- 人脸模型未下载或检测失败时，照片仍会正常导入，只是跳过人脸部分。

### 对话 Agent 的工具

工具统一在 Go 侧注册和执行，带超时、重试、单轮预算和输出长度限制。

| 工具 | 用途 |
| --- | --- |
| `query_photos_by_content` | 按画面描述做语义检索 |
| `query_photos_by_time` | 按 RFC 3339 拍摄时间范围查照片 |
| `query_photos_by_people` | 按人物查照片 |
| `query_photos_by_place` | 按离线行政区划地名查照片，可同时按时间、人物筛选 |
| `read_file` / `write_file` / `edit_file` | 读写会话目录或用户主目录内的文本文件；敏感、凭据路径拒绝访问 |
| `memory` | 以 `add` / `replace` / `remove` 维护长期记忆和用户档案 |
| `run_command` | 在当前会话目录或本机其它目录执行一条 shell 命令 |
| `create_import_task` / `get_import_task` / `list_import_tasks` / `cancel_import_task` / `retry_import_task` | 管理照片导入任务 |
| `list_artifacts` / `load_artifacts` | 查看当前会话的生成物及版本并加载内容 |

`run_command` 会以当前用户权限执行命令，**不经过沙箱**：默认在当前会话目录运行且不需要审批，工作目录在会话目录外时先请求批准；默认超时 120 秒、最长 10 分钟，超时或停止生成会终止整个进程组。文件工具默认限制在当前会话目录和用户主目录内；修改人设、记忆文件或会话目录外的文件，会先展示差异或说明并等待批准。

### 记忆与人设

应用把助手设定、用户档案和长期记忆保存为普通 Markdown 文件，在“设置”里可以直接编辑：

- `IDENTITY.md` / `SOUL.md`：助手身份与表达风格，首次运行会生成默认内容。
- `USER.md` / `MEMORY.md`：用户档案与长期记忆，支持由 Agent 的 `memory` 工具维护，并在写入前请求批准。
- 会话开始时会把这几份文件冻结进该会话的系统提示词快照；会话中途修改文件不会改变当前会话已注入的内容，新对话开始后生效。
- 长期记忆只应在用户明确要求“记住 / 修改 / 忘记”时由 Agent 写入。

### 本地模型与运行状态

- “设置 → 本地模型”可以启动、关闭、重启本地服务，查看内存占用和模型下载进度；模型支持在界面内下载、取消、运行和停止。
- 下载镜像可切换为 `hf-mirror.com` 或自定义地址；人脸模型包会校验 SHA-256。
- 内置模型如下：

| 模型 | 用途 | 说明 |
| --- | --- | --- |
| `Qwen3-Embedding-0.6B-4bit-DWQ` | 文本向量 | 1024 维，约 335 MB；随服务启动常驻，不可单独卸载，向量空间与检索索引绑定 |
| `Qwen3-VL-4B-Instruct-4bit` | 照片描述 | 约 3.1 GB；首次处理照片时按需加载，也可在界面手动运行 |
| `insightface / buffalo_l` | 人脸检测与聚类 | 约 275 MB；按需加载，可以不安装 |
| `Qwen3-ASR-0.6B-8bit` | 视频音轨转写 | 可以下载，但转写端点尚未接通，当前不能运行 |

## 现状与限制

- 目前只支持照片导入。视频、视频抽帧与音轨转写、OCR 文字识别、日记等其它资料类型尚未接入；`source_videos` 表和人脸之外的部分模型接口只是预留，`/process/video` 当前返回 501，照片结果里的 `ocr_text` 目前为空。
- 对话模型支持 DeepSeek（默认 `deepseek-flash`）、GLM、OpenAI 和 Ollama（本地 OpenAI 兼容接口）；Claude 仅在代码里预留，尚未接入。
- 本地模型服务不会随应用自动启动，崩溃后也不会自动重启，需要在设置里手动启动或重启。
- 数据库目前不做跨版本迁移，结构变化可能需要重建本地库；升级前请先备份 `~/.myark`。
- 地图只基于离线行政区划和经纬度聚簇，不提供在线底图、精准地址或轨迹信息。区划边界覆盖全国区县，数据不在仓库内，首次使用时从阿里云 DataV GeoAtlas 自动下载（下载约 20–30 MB，保存后约 24 MB）；下载失败或离线时地图仍显示地点簇，只是没有区划边界与地名，可在地图页重试或导入同格式文件。上游没有台湾省级子级边界。
- MLX 运行时和本地模型面向 Apple Silicon；其它平台尚未验证。
- API Key 保存在本机 SQLite 设置表里（数据库文件权限 0600），不是系统钥匙串。

## 快速开始

前置要求：

- Go 1.27.4 或更新版本（以 [`go.mod`](go.mod) 为准）。
- Python 3.11+ 和 [uv](https://docs.astral.sh/uv/)（运行本地模型服务需要）。
- macOS + Apple Silicon 用于运行 MLX 本地模型。

安装 Python 依赖并启动开发版应用：

```bash
cd sidecar
uv sync --extra dev --extra embedding --extra vlm --extra faces
cd ..

go tool mygo dev
```

Python 依赖默认从官方 PyPI 安装，`uv.lock` 记录的也是官方地址，避免境外 CI 访问镜像失败。国内本机访问官方 PyPI 较慢时，可以在用户级 `~/.config/uv/uv.toml` 里配置 uv 的 proxy index，让解析和下载走镜像、`uv.lock` 仍保持官方地址（不要写进仓库配置）：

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

配置后照常执行 `uv sync`；`uv lock --check` 应通过，`uv.lock` 不应被改写。proxy-index 目前是 uv 的 preview 功能，不同版本的行为可能变化；不再需要加速时删掉这段配置即可。

如果只是临时换源，也可以用 `UV_DEFAULT_INDEX` 环境变量，但这会让 uv 重新解析并把 `uv.lock` 改成镜像地址，提交前需要还原 lock。

然后在应用里完成首次配置：

1. 进入“设置 → 对话模型”，默认供应商是 DeepSeek，填写 API Key 并保存；可以点“测试连接”确认配置。
2. 进入“设置 → 本地模型”，启动本地服务，依次下载 `Qwen3-Embedding-0.6B-4bit-DWQ` 和 `Qwen3-VL-4B-Instruct-4bit`；需要人物识别时再下载 `insightface / buffalo_l`。嵌入模型下载完成后点击“运行”，视觉模型会在首次处理照片时自动加载。
3. 到“导入”页选择照片或文件夹，等待处理完成后，在“媒体库”“人物”和“对话”页查看和使用。

应用首次启动时会在后台自动下载全国区县级别的离线行政区划数据（下载约 20–30 MB，来自阿里云 DataV GeoAtlas）；地图页会显示下载进度，也可以取消、重试或导入一份同格式的本地 JSON。下载完成前，地图仍可展示地点簇，只是没有区划边界和地名。

本地服务也可以在终端手动启动：

```bash
cd sidecar
uv run ark-sidecar   # 监听 127.0.0.1:8970
```

应用启动时不会自动拉起它；如果服务已经在运行，设置页里的启动操作会直接接管现有进程。若应用找不到 `ark-sidecar` 可执行文件，可以用 `ARK_SIDECAR_BINARY` 指定路径，或把它放到 `PATH` 中。

默认数据目录是 `~/.myark`，模型放在 `~/.myark/models`；开发或测试时可用 `ARK_ROOT_DIR` 把整个数据根目录指到别处。

## 数据与隐私

默认的本地数据布局：

```text
~/.myark/
├── ark.db                     # SQLite：照片、向量、人物、会话、导入任务、设置等
├── models/                    # 本地模型权重
├── persona/
│   ├── IDENTITY.md
│   └── SOUL.md
├── memories/
│   ├── USER.md
│   └── MEMORY.md
├── regions/
│   └── region_boundaries.json  # 首次使用时下载的离线行政区划数据
├── sessions/
│   ├── <sessionID>.jsonl      # 每轮完成后的界面快照
│   └── <sessionID>/artifacts/ # 生成物版本快照
└── policy.json                # Agent 单轮预算配置（首次启动时生成默认值）
~/MyArk/
└── <会话目录>/                 # 每个会话独立的 Agent 工作目录与交付文件
```

- 原始照片的读取、描述生成、向量化、EXIF 解析和人脸向量计算都在本机完成；照片文件不会上传给对话模型。
- 使用 DeepSeek、GLM、OpenAI 等云端模型时，对话内容以及工具返回的结果会发送到所选供应商。照片工具的结果包含画面描述、地点、人物、文件名和原始路径，使用云端模型前请了解这一点。
- Ark 项目本身不收集使用数据；只有你配置的模型接口、主动触发的模型下载，以及首次使用时自动触发的阿里云 DataV GeoAtlas 离线行政区划数据下载会访问网络。
- 不使用对话模型时可以选 Ollama 走本机接口；这样除模型下载外不依赖云端服务。

## 工作原理

Ark 的技术栈：

| 层 | 技术 | 位置 |
| --- | --- | --- |
| 桌面端 | Go + [MyGo](https://github.com/egoist/mygo) 原生 UI | `main.go`、`internal/app` |
| Agent | [ADK-Go](https://github.com/google/adk-go) Runner、工具与会话 | `internal/agent` |
| 事件协议 | [AG-UI](https://github.com/ag-ui-protocol/ag-ui) | `internal/agent/agui` |
| 本地推理 | Python + FastAPI + MLX / insightface + Qwen3-VL + Qwen3-Embedding | `sidecar/` |
| 存储 | SQLite + sqlite-vec | `internal/store` |

对话时，MyGo 界面把请求交给 Go 侧的 ADK-Go Runner；Runner 负责模型调用、工具执行与审批中断，产出的事件经 `internal/agent/agui` 转成 AG-UI 事件，再由对话模块消费并更新界面。需要人工确认的工具会暂停当前 run，审批决定通过 AG-UI 的 resume 传回，继续同一轮对话。

```text
Go 桌面应用（MyGo 原生 UI）
├── internal/chat        对话界面与会话
├── internal/media       时间轴、搜索、筛选、地图
├── internal/people      人物卡片与聚类结果
├── internal/importer    导入任务界面
├── internal/settings    设置：模型、人设、记忆
├── internal/agent       ADK-Go Runner、系统提示词、工具与审批
├── internal/store       SQLite + sqlite-vec
└── internal/sidecar     本地 Python 服务的进程管理与 HTTP 客户端
                              │
                              ▼
                     sidecar/ark_sidecar（127.0.0.1:8970）
                     FastAPI：嵌入、照片描述、EXIF、人脸检测、模型下载
                     MLX / insightface
```

照片导入的主链路是：sidecar 生成描述并解析 EXIF / 人脸 → Go 侧写入照片记录 → sidecar 生成描述向量 → 写入 sqlite-vec。对话时，Agent 根据问题调用检索工具，工具结果再交给对话模型组织回答。

## 开发

```bash
go build ./...            # 编译 Go 侧
go test ./...             # Go 测试
go tool mygo vet          # Go vet + 原生 UI 检查
go tool mygo dev          # 开发版，改 Go 代码后自动重新构建并重启
go tool mygo build        # 打包；macOS 上生成 build/ 下的 .app 和 .dmg
```

Python sidecar：

```bash
cd sidecar
uv run pytest
```

测试默认使用替身服务、临时数据库和 `internal/media/regionstest` 里的合成行政区划数据，不会访问真实的 `~/.myark`、照片库或网络。需要真实本地服务的链路测试要先启动 sidecar 并下载对应模型：

```bash
ARK_E2E_SIDECAR=1 go test ./internal/agent/tools -run TestSearchPhotosWithRealSidecar
ARK_E2E_SIDECAR=1 go test ./internal/pipeline -run TestImportPhotoWithRealSidecar
```

导入链路测试默认生成一张测试图片；要换成自己的照片，同时设置 `ARK_E2E_PHOTO` 和用来检索的问句 `ARK_E2E_QUERY`。真实对话模型的 smoke test 需要已经在本机配置好设置，然后运行：

```bash
ARK_LLM_SMOKE=1 go test ./internal/agent -run TestRealLLMStream -v
```

### 图标

界面图标统一来自 [Lucide](https://lucide.dev)，全部生成在 [`internal/icons/icons_gen.go`](internal/icons/icons_gen.go)。每个图标是独立函数，首次使用时解析并缓存；没有全量注册表，未用到的图标不会进入二进制。

```bash
go generate ./internal/icons
```

生成器默认下载固定版本 `1.94.0` 的 lucide-static；离线时可以用 `-src` 指向本地图标目录。图标许可证见 [`internal/icons/LICENSE`](internal/icons/LICENSE)。

### Agent 评测

[`cmd/ark-eval`](cmd/ark-eval) 用真实模型跑完整的 Agent 链路，数据库、会话目录和 fixture 都是隔离的。用例、fixture 与报告字段说明见 [`evals/README.md`](evals/README.md)。

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval -suite photos -judge-model deepseek-flash
```

报告输出到 `eval-results/<时间>/`，包含通过率、工具统计、失败检查和每个用例的 trace。可选参数包括 `-provider`、`-model`、`-base-url`、`-judge-model`、`-baseline`、`-repeat`、`-thinking` 和 `-fail-on-failure`；`grounded` / `abstain` 检查需要配置 Judge 模型。

### Agent 单轮策略

首次启动会生成 `~/.myark/policy.json`，可调整单轮时长、模型调用次数、工具调用次数、重复调用次数、连续失败次数和工具输出总量。默认值示例：

```json
{
  "run": {
    "wall_clock": "1h0m0s",
    "max_llm_calls": 30
  },
  "tool": {
    "max_calls": 40,
    "max_same_call": 3,
    "max_error_streak": 3,
    "max_output_bytes": 131072
  }
}
```

## 目录结构

```text
ark/
├── main.go                  应用入口（MyGo 主进程）
├── mygo.json                MyGo 配置（应用名、标识符、版本）
├── internal/
│   ├── app/                 窗口外壳、侧栏、路由与模块接线
│   ├── chat/                对话界面、会话、历史、生成物侧栏和审批界面
│   ├── media/               媒体库：时间轴、地图、筛选、搜索与最近删除
│   ├── people/              人物页：筛选、改名、合并、本人与重新聚类
│   ├── importer/            导入页与导入任务
│   ├── settings/            设置页：对话模型、本地模型、人设、记忆
│   ├── memory/              长期记忆与用户档案的 Markdown 编辑器
│   ├── agent/               ADK-Go Runner、系统提示词与策略
│   │   ├── tools/           照片、文件、命令、导入、记忆与生成物工具
│   │   ├── guard/           工具调用预算与输出护栏
│   │   └── agui/            ADK 事件 → AG-UI 事件
│   ├── store/               SQLite schema、向量表、会话、生成物与导入任务存储
│   ├── service/             照片、会话、导入、设置、本地模型、生成物等服务
│   ├── pipeline/            照片加工与入库流程
│   ├── sidecar/             Python 服务进程守护与 HTTP 客户端
│   ├── llm/                 对话模型供应商注册表
│   ├── localmodels/         本地模型清单与展示信息
│   ├── contextfiles/        人设、用户档案与长期记忆文件存储
│   ├── config/              数据目录与工作区配置
│   ├── eval/                Agent 评测用例、检查、Judge 与报告
│   ├── icons/               Lucide 图标生成结果与生成器
│   ├── uikit/               主题与通用样式
│   ├── thumbs/              缩略图缓存
│   └── uitest/              界面测试辅助
├── cmd/ark-eval/            Agent 评测命令行
├── sidecar/                 Python 本地模型服务（FastAPI，127.0.0.1:8970）
│   └── ark_sidecar/
│       ├── api/             HTTP 路由
│       ├── core/            EXIF、图像编解码、模型管理与下载
│       └── workers/         MLX / insightface 推理工位
├── evals/                   评测用例、fixture 与说明
└── resources/icon.png       应用图标
```

## 环境变量

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `ARK_ROOT_DIR` | Go 应用的数据根目录（数据库、人设、记忆、会话、模型等） | `~/.myark` |
| `ARK_WORKSPACE_DIR` | Agent 工作区根目录 | `~/MyArk` |
| `ARK_SIDECAR_BINARY` | 指定 `ark-sidecar` 可执行文件路径 | 从 `PATH` 或可执行文件所在工作区的 `sidecar/.venv` 查找 |
| `ARK_MODELS_DIR` | 手动启动 Python sidecar 时的模型目录 | `~/.myark/models` |
| `HF_ENDPOINT` | 手动启动 sidecar 时的 Hugging Face 下载端点 | 直连 Hugging Face |

由应用拉起的 sidecar 会使用数据根目录下的 `models/`，并接收设置页保存的下载镜像配置，因此通常不需要手动设置 `ARK_MODELS_DIR` 或 `HF_ENDPOINT`。与测试和评测相关的环境变量见上面的“开发”和“Agent 评测”小节。

## 许可

Ark 的源代码采用 [MIT License](LICENSE) 发布。

第三方内容不在本项目许可范围内，各自遵循原始许可：

- Lucide 图标见 [`internal/icons/LICENSE`](internal/icons/LICENSE)（ISC）。
- 离线行政区划数据不随仓库分发，应用首次使用时从阿里云 DataV GeoAtlas 下载；上游数据来自高德开放平台，仅供学习交流，不得商用，不在 MIT 许可范围内，具体条款以高德开放平台为准。
- 模型权重不随仓库分发，下载和使用须遵守各自的模型许可；其中 `insightface` / `buffalo_l` 预训练权重仅限非商业研究，商用前需要单独获得授权。

## 参与

欢迎提交 Issue 和 Pull Request。修改后请至少运行 `go test ./...` 和 `sidecar` 下的 `uv run pytest`；涉及本地模型链路的改动，再运行对应的真实 sidecar 测试。提交日志或截图前请移除本机的个人路径、照片、密钥和对话内容。
