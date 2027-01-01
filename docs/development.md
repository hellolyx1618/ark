# 开发

根 [README](../README.md) 介绍项目能力与快速开始，本文档说明构建、测试、图标生成、Agent 评测和单轮策略。

## 构建与测试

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

测试默认使用替身服务、临时数据库和 `internal/regions/regionstest` 里的合成行政区划数据，不会访问真实的 `~/.myark`、照片库或网络。需要真实本地服务的链路测试要先启动 sidecar 并下载对应模型：

```bash
ARK_E2E_SIDECAR=1 go test ./internal/agent/tools -run TestSearchPhotosWithRealSidecar
ARK_E2E_SIDECAR=1 go test ./internal/pipeline -run TestImportPhotoWithRealSidecar
```

导入链路测试默认生成一张测试图片；要换成自己的照片，同时设置 `ARK_E2E_PHOTO` 和用来检索的问句 `ARK_E2E_QUERY`。真实对话模型的 smoke test 需要已经在本机配置好设置，然后运行：

```bash
ARK_LLM_SMOKE=1 go test ./internal/agent -run TestRealLLMStream -v
```

## 图标

界面图标统一来自 [Lucide](https://lucide.dev)，全部生成在 [`internal/icons/icons_gen.go`](../internal/icons/icons_gen.go)。每个图标是独立函数，首次使用时解析并缓存；没有全量注册表，未用到的图标不会进入二进制。

```bash
go generate ./internal/icons
```

生成器默认下载固定版本 `1.94.0` 的 lucide-static；离线时可以用 `-src` 指向本地图标目录。图标许可证见 [`internal/icons/LICENSE`](../internal/icons/LICENSE)。

## 应用图标与社交预览

应用图标是 [`resources/icon.png`](../resources/icon.png)（1024×1024，MyGo 构建时转换成 `.icns` / `.ico`）；GitHub 的 Social preview 用图是 [`resources/social-preview.png`](../resources/social-preview.png)（1280×640），需要在仓库的 `Settings → General → Social preview` 手动上传。

## Agent 评测

[`cmd/ark-eval`](../cmd/ark-eval) 用真实模型跑完整的 Agent 链路，数据库、会话目录和 fixture 都是隔离的。用例默认跑在演示库快照上（`evals/fixtures/demo.json`：演示库的照片、人物、本人绑定、用户档案和长期记忆）。用例、fixture 与报告字段说明见 [`evals/README.md`](../evals/README.md)。

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval -suite photos -judge-model deepseek-flash
```

报告输出到 `eval-results/<时间>/`，包含通过率、工具统计、失败检查和每个用例的 trace。可选参数包括 `-provider`、`-model`、`-base-url`、`-judge-model`、`-baseline`、`-repeat`、`-thinking` 和 `-fail-on-failure`；`grounded` / `abstain` 检查需要配置 Judge 模型。

## Agent 单轮策略

首次启动会生成 `~/.myark/policy.json`，可调整单轮时长、模型调用次数、token 总量、工具调用次数、重复调用次数、连续失败次数、工具输出总量和上下文压缩参数。文件采用与 `RunPolicy` 字段对齐的平铺键，省略字段沿用代码默认值；修改后自动热加载，下一轮对话生效。默认值示例：

```json
{
  "wall_clock": "1h0m0s",
  "max_llm_calls": 30,
  "max_total_tokens": 200000,
  "tool_max_calls": 40,
  "tool_max_same_call": 3,
  "tool_max_error_streak": 3,
  "tool_max_output_bytes": 131072,
  "compaction_threshold_ratio": 0.75,
  "compaction_min_threshold": 4096,
  "compaction_event_retention_size": 10,
  "compaction_summary_timeout": "1m0s"
}
```

`max_total_tokens` 是一个逻辑轮次的累计 token 上限（包含主模型调用与压缩摘要调用，审批暂停/恢复会按 ADK invocation 带入暂停前的用量），默认 `200000`，显式设为 `0` 表示不启用；超限时当前回答会完整返回，但不再发起后续模型调用或工具执行，本轮以 `RUN_ERROR`（`token_budget`）结束。

`tool_max_output_bytes` 的单位是字节，`0` 表示不限制工具输出总量。

## 环境变量

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `ARK_ROOT_DIR` | Go 应用的数据根目录（数据库、人设、记忆、会话、模型等） | `~/.myark` |
| `ARK_WORKSPACE_DIR` | Agent 工作区根目录 | `~/MyArk` |
| `ARK_SIDECAR_BINARY` | 指定 `ark-sidecar` 可执行文件路径 | 从 `PATH` 或可执行文件所在工作区的 `sidecar/.venv` 查找 |
| `ARK_MODELS_DIR` | 手动启动 Python sidecar 时的模型目录 | `~/.myark/models` |
| `HF_ENDPOINT` | 手动启动 sidecar 时的 Hugging Face 下载端点 | 直连 Hugging Face |

由应用拉起的 sidecar 会使用数据根目录下的 `models/`，并接收设置页保存的下载镜像配置，因此通常不需要手动设置 `ARK_MODELS_DIR` 或 `HF_ENDPOINT`。测试和评测相关的环境变量见上面的“构建与测试”和“Agent 评测”小节。

## 目录结构

```text
ark/
├── main.go                  应用入口（MyGo 主进程）
├── mygo.json                MyGo 配置（应用名、标识符、版本与输出目录）
├── internal/
│   ├── app/                 窗口外壳、侧栏、路由与模块接线
│   ├── chat/                对话界面、会话、图片附件、生成物侧栏与审批卡片
│   ├── media/               媒体库：时间轴、地图、筛选、搜索与最近删除
│   ├── people/              人物页：筛选、改名、合并、本人与重新聚类
│   ├── importer/            导入页与导入任务
│   ├── settings/            设置页：对话模型、本地模型、人设、记忆与扩展
│   ├── memory/              长期记忆与用户档案的 Markdown 编辑器
│   ├── agent/               ADK-Go Runner、系统提示词与策略
│   │   ├── tools/           照片、文件、命令、导入、记忆与生成物工具
│   │   ├── guard/           工具调用预算与输出护栏
│   │   └── agui/            ADK 事件 → AG-UI 事件
│   ├── approval/            工具审批守卫、参数级约束、可信根与控制面保护
│   ├── mcp/                 MCP 连接、OAuth 凭据与工具包装
│   ├── skill/               本地技能扫描、依赖求值与提示块
│   ├── domain/              领域模型与工具参数类型
│   ├── usage/               用量归一化、旁路用量、上下文占用与会话账本
│   ├── store/               SQLite schema、向量表、会话、生成物与导入任务存储
│   ├── service/             照片、会话、导入、设置、生成物与原件等服务
│   ├── pipeline/            照片加工与入库流程
│   ├── sidecar/             Python 服务进程守护与 HTTP 客户端
│   ├── llm/                 对话模型供应商注册表
│   ├── imagegen/            图像生成后端（当前关闭）
│   ├── contextfiles/        人设、用户档案与长期记忆文件存储
│   ├── regions/             离线行政区划数据下载与地名识别
│   ├── config/              数据目录、工作区与控制面文件清单
│   ├── eval/                Agent 评测用例、检查、Judge 与报告
│   ├── tool/                ADK 工具治理：ManagedTool 审批、超时与重试
│   ├── utils/               通用工具：文本清洗、时间、UUID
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
├── docs/                    开发文档：构建、测试、图标、评测与单轮策略
└── resources/               应用图标与社交预览图
```
