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

测试默认使用替身服务、临时数据库和 `internal/media/regionstest` 里的合成行政区划数据，不会访问真实的 `~/.myark`、照片库或网络。需要真实本地服务的链路测试要先启动 sidecar 并下载对应模型：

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

## Agent 评测

[`cmd/ark-eval`](../cmd/ark-eval) 用真实模型跑完整的 Agent 链路，数据库、会话目录和 fixture 都是隔离的。用例默认跑在演示库快照上（`evals/fixtures/demo.json`：演示库的照片、人物、本人绑定、用户档案和长期记忆）。用例、fixture 与报告字段说明见 [`evals/README.md`](../evals/README.md)。

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval -suite photos -judge-model deepseek-flash
```

报告输出到 `eval-results/<时间>/`，包含通过率、工具统计、失败检查和每个用例的 trace。可选参数包括 `-provider`、`-model`、`-base-url`、`-judge-model`、`-baseline`、`-repeat`、`-thinking` 和 `-fail-on-failure`；`grounded` / `abstain` 检查需要配置 Judge 模型。

## Agent 单轮策略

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
