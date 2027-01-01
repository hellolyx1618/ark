# Ark

本地优先的桌面端个人 Agent：对话是一个通用 Agent，支持文字与图片输入、流式输出、工具调用、人工审批、预算与上下文压缩、MCP 与技能扩展，以及交付文件与生成物；同时内置本地模型部署，把本机照片加工成带描述、拍摄时间、地点、人物和向量的记忆库，再由 Agent 检索、回忆与整理。界面是 Go 原生桌面 UI（MyGo），本地模型推理由独立的 Python sidecar 完成，照片和记忆默认只保存在本机。

当前版本 **0.1.0**，处于早期开发阶段，主要在 macOS / Apple Silicon 上开发和验证。下面列出的是当前代码已经具备的能力；尚未完成的部分见[现状与限制](#现状与限制)。

## 演示

下面是一段约 35 秒的录屏，展示在对话中检索照片、生成并交付 Markdown 报告：

https://github.com/user-attachments/assets/bf6d62b4-b244-4856-a4e1-5bdd8fd5b6fc

## 工作原理

Ark 的技术栈：

| 层 | 技术 | 位置 |
| --- | --- | --- |
| 桌面端 | Go + [MyGo](https://github.com/egoist/mygo) 原生 UI | `main.go`、`internal/app` |
| Agent | [ADK-Go](https://github.com/google/adk-go) Runner、工具与会话 | `internal/agent` |
| 事件协议 | [AG-UI](https://github.com/ag-ui-protocol/ag-ui) | `internal/agent/agui` |
| 扩展 | MCP（stdio / Streamable HTTP、OAuth 2.1）与本地 `SKILL.md` 技能 | `internal/mcp`、`internal/skill` |
| 本地推理 | Python + FastAPI + MLX / insightface + Qwen3-Embedding + Qwen3-VL | `sidecar/` |
| 存储 | SQLite + sqlite-vec | `internal/store` |

对话时，MyGo 界面把请求交给 Go 侧的 ADK-Go Runner，事件经 `internal/agent/agui` 转成 AG-UI 事件驱动界面；需确认的工具会暂停当前 run，审批决定通过 resume 传回后继续同一轮对话。

## 主要能力

### 对话

对话页是 Ark 的主要入口：左栏管理会话，中间是带执行过程的问答流，右侧栏按需展开交付文件和照片结果。

- 多轮对话，支持文字与图片输入（选图 / 拖图，单轮最多 4 张、单张 ≤10 MiB、JPEG / PNG / GIF / WebP），流式 Markdown 回答，可随时停止；失败时显示错误码。
- 思考、工具调用、中间说明和审批收进可折叠的“处理过程”，可展开查看原始输入 / 输出与文件差异；每轮展示 token 用量、模型、缓存命中和上下文占用。
- 可调用照片、文件检索、记忆、导入任务、命令、MCP 与技能工具；单轮默认预算为 1 小时、30 次模型调用、200000 token、40 次工具调用、128 KiB 工具输出（`~/.myark/policy.json` 可覆盖并热加载），并在达到上下文阈值时自动压缩历史。
- 需确认的操作暂停并显示审批卡片，支持单次 / 本会话 / 始终允许与参数级约束；`run_command` 会话目录与可信根内普通命令免审批，`cwd` 在二者之外、高危命令或涉及外部/敏感路径时需审批，控制面文件禁止工具访问。`allowlist.json` 支持 `trusted_roots`（路径可信根：根内普通读写与命令 cwd/路径不因位置触发审批，敏感路径仍审批）。
- 会话自动保存、生成标题并支持改名与删除；交付文件、照片结果与输入图片附件可在界面中预览和回放。
- 对话模型内置 DeepSeek（默认 `deepseek-flash`）、OpenAI、火山方舟、通义千问、Kimi、智谱 GLM、硅基流动、OpenRouter 与 Ollama 预设，也支持任意 OpenAI 兼容网关；设置与输入框内均可切换。

### 本地模型与运行状态

- “设置 → 本地模型”可以启动、关闭、重启本地服务；模型支持在界面内下载、取消、运行和停止。
- 下载镜像可切换为 `hf-mirror.com` 或自定义地址；人脸模型包会校验 SHA-256。
- 内置模型：
  - `Qwen3-Embedding-0.6B-4bit-DWQ`：文本向量（1024 维），随服务启动常驻，向量空间与检索索引绑定。
  - `Qwen3-VL-4B-Instruct-4bit`：照片描述，首次处理照片时按需加载。
  - `insightface / buffalo_l`：人脸检测与聚类，按需加载，可不安装。

### 照片与媒体库

- 从“导入”页添加照片或文件夹，支持 `jpg` / `jpeg` / `png` / `heic` / `heif` / `webp` / `gif` / `bmp` / `tif` / `tiff`。
- 每张照片在本地由视觉理解模型生成画面描述，解析 EXIF 拍摄时间与 GPS 坐标，再由文本嵌入模型生成 1024 维向量，写入 SQLite + sqlite-vec。
- 导入任务可以关联来源会话和本批成功导入的照片；Agent 也可以在对话里创建、查询、取消和重试导入任务。
- 媒体库提供时间轴和地图视图，支持按年份、人物、地点筛选（人物可选“任一人”或“同框”）与画面内容搜索；地图按地点簇展示，并用离线行政区划识别省 / 市 / 区县名。

### 人物

- 导入照片时用 insightface 检测人脸并保存 512 维向量；一批任务完成后自动聚类，人物页也可以手动“重新聚类”。
- 人物页支持全部 / 待命名 / 我 / 已忽略分页，搜索和排序，改名、合并、忽略与恢复、设为“本人”。
- 设为“本人”会记录到用户档案，之后查询里的“我”会按该人物解析。
- 人脸模型未下载或检测失败时，照片仍会正常导入，只是跳过人脸部分。

### 记忆与人设

应用把助手设定、用户档案和长期记忆保存为普通 Markdown 文件，在“设置”里可以直接编辑：

- `IDENTITY.md` / `SOUL.md`：助手身份与表达风格，首次运行会生成默认内容。
- `USER.md` / `MEMORY.md`：用户档案与长期记忆，支持由 Agent 的 `memory` 工具维护，并在写入前请求批准。
- 会话开始时会把这几份文件冻结进该会话的系统提示词快照；会话中途修改文件不会改变当前会话已注入的内容，新对话开始后生效。
- 长期记忆只应在用户明确要求“记住 / 修改 / 忘记”时由 Agent 写入。

### MCP 与技能

- **MCP 扩展**：在“设置 → 扩展”或 `~/.myark/mcp.json` 配置 MCP 服务，支持 `stdio` 与 Streamable HTTP（`http`）两种传输；可按服务启用 / 关闭、重连、刷新状态，按单个工具开关白名单，工具过多时可折叠展开，首次连接会把发现的工具名物化进配置（之后新增工具默认关闭）。暴露给模型的工具名为 `mcp__<serverID>__<原始工具名>`。
- **技能**：把技能目录放到 `~/.myark/skills/<name>/`（包含 `SKILL.md`，可选 `references/`、`assets/`、`scripts/`），支持从本地文件夹安装、启停与重新扫描。系统提示词会注入当前可用技能清单，模型在需要时调用 `list_skills` / `load_skill` / `load_skill_resource` 读取完整说明。SKILL.md 的 `metadata.ark.requires` 可声明依赖（内置工具名、PATH 中的命令或 `mcp:<serverID>`），依赖不满足时该技能不会进入本轮。技能清单随会话系统提示词冻结（新对话生效），MCP 配置变更在下轮对话生效。

## 现状与限制

- 对话除图片附件外不支持 PDF / 音频 / 视频与语音输入；图片随会话存入 SQLite，历史回放会再次发给所选模型。
- 资料导入仅支持照片，视频加工、OCR 与音轨转写尚未接通；图像生成工具入口关闭。
- MCP 仅支持 tools（不含 resources / prompts、旧版 SSE），无动态工具发现；OAuth 凭据清除未接界面。
- 单 Agent 架构，无子代理编排、定时任务、主动对话与中途追问；预算与压缩均为单轮口径，无累计费用上限。
- `run_command` 以当前用户权限运行、无沙箱；本地模型服务需手动启停、sidecar 无鉴权；API Key 与 OAuth 凭据为 0600 明文存储，非系统钥匙串。
- 地图仅基于离线行政区划与聚簇，无在线底图或精准地址；MLX 推理仅面向 Apple Silicon，其它平台未验证。

## 快速开始

前置要求：

- Go 1.27.4 或更新版本（以 [`go.mod`](go.mod) 为准）。
- 仅使用对话 Agent 不需要 Python 与本地模型；要使用媒体库（照片导入、描述、人物与向量检索）还需要 Python 3.11+、[uv](https://docs.astral.sh/uv/)，MLX 本地模型另需 macOS + Apple Silicon。

只用对话 Agent：

```bash
go tool mygo dev
```

启动后在“设置 → 对话模型”点默认连接旁的“编辑”，填写 API Key 并保存（可点“测试连接”确认），即可在对话页使用 Ark Agent。需要其他供应商或网关时点“添加模型提供商”新增连接，再“设为当前”切换，也可以在输入框内直接切换模型。可选：在“设置 → 扩展”配置 MCP 服务与技能，或直接编辑 `~/.myark/mcp.json` 与 `~/.myark/skills/`。

使用媒体库（可选）：

```bash
cd sidecar
uv sync --extra dev --extra embedding --extra vlm --extra faces
cd ..
```

Python 依赖默认从官方 PyPI 安装；国内换源方式见 [`sidecar/README.md` 的安装小节](sidecar/README.md#安装)。

在“设置 → 本地模型”启动本地服务并下载所需模型（访问 Hugging Face 较慢时可切换下载镜像），再到“导入”页选择照片或文件夹，处理完成后即可在“媒体库”“人物”和“对话”页使用。

本地服务也可以在终端手动启动：

```bash
cd sidecar
uv run ark-sidecar   # 监听 127.0.0.1:8970
```

## 数据与隐私

默认的本地数据布局：

```text
~/.myark/
├── ark.db                     # SQLite：照片、向量、人物、会话事件（含对话图片）、导入任务、设置等
├── models/                    # 本地模型权重
├── persona/
│   ├── IDENTITY.md
│   └── SOUL.md
├── memories/
│   ├── USER.md
│   └── MEMORY.md
├── skills/                    # 本地技能目录：<name>/SKILL.md 与 references/assets/scripts
├── regions/
│   └── region_boundaries.json  # 首次使用时下载的离线行政区划数据
├── sessions/
│   ├── <sessionID>.jsonl      # 每轮完成后的界面快照（图片附件只记元数据）
│   └── <sessionID>/artifacts/ # 生成物版本快照
├── mcp.json                   # MCP 服务与工具白名单配置
├── mcp-oauth.json             # MCP OAuth 凭据（0600）
├── allowlist.json             # 工具审批授权规则与路径可信根（支持参数级约束）
└── policy.json                # Agent 单轮预算与压缩配置（首次启动时生成默认值）
~/MyArk/
├── originals/                 # 导入照片的托管原件副本
└── <会话目录>/                 # 每个会话独立的 Agent 工作目录与交付文件
```

`allowlist.json`、`policy.json`、`mcp.json`、`mcp-oauth.json` 与 `ark.db` 及其 WAL 伴随文件属于受保护的控制面文件，所有工具（含 MCP 与 shell 命令）都不能借入参访问或修改它们。

`allowlist.json` 除工具级 `rules` 外还支持人工维护的路径可信根 `trusted_roots`（保存后自动热加载）：

```json
{
  "version": 1,
  "rules": [],
  "trusted_roots": ["~/Workspace/ark"]
}
```

- `trusted_roots`：路径可信根（绝对路径或 `~/`，不能是文件系统根目录）。根内普通文件的写入/编辑免审批，`run_command` 的 `cwd` 与路径引用视同会话目录内；敏感路径（`.env`、`.ssh`、`.pem` 等）、高危命令以及控制面保护文件不受可信根豁免。

- 原始照片的读取、描述生成、向量化、EXIF 解析和人脸向量计算都在本机完成；照片文件本身不会上传给对话模型。
- 使用 DeepSeek、OpenAI 等云端模型时，对话内容、上传的图片以及工具返回的结果会发送到所选供应商。照片工具的结果包含画面描述、地点、人物、文件名和原始路径，使用云端模型前请了解这一点。
- Ark 项目本身不收集使用数据；只有你配置的模型接口、主动触发的模型下载，以及首次启动时的离线行政区划数据下载会访问网络。
- 不想使用云端对话模型时可以选 Ollama（本机接口），这样除模型下载外不依赖云端服务。

## 开发

构建、测试、图标生成、Agent 评测、单轮策略、环境变量与打包说明见[开发文档](docs/development.md)；常用命令为 `go test ./...`、`go tool mygo dev`、`go tool mygo build`（macOS 上生成 `build/` 下的 `.app` 和 `.dmg`）。

## 目录结构

源码目录与各包职责见[开发文档](docs/development.md#目录结构)。

## 许可

Ark 的源代码采用 [MIT License](LICENSE) 发布。

第三方内容不在本项目许可范围内，各自遵循原始许可：

- Lucide 图标见 [`internal/icons/LICENSE`](internal/icons/LICENSE)（ISC）。
- 离线行政区划数据不随仓库分发，应用首次使用时从阿里云 DataV GeoAtlas 下载；上游数据来自高德开放平台，仅供学习交流，不得商用，不在 MIT 许可范围内，具体条款以高德开放平台为准。
- 模型权重不随仓库分发，下载和使用须遵守各自的模型许可；其中 `insightface` / `buffalo_l` 预训练权重仅限非商业研究，商用前需要单独获得授权。

## 参与

欢迎提交 Issue 和 Pull Request。提交前请运行 `go test ./...` 与 `sidecar` 下的 `uv run pytest`，并移除日志或截图中的个人路径、照片、密钥和对话内容。
