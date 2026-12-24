# Ark Agent 评测集

这些用例通过真实模型和真实的 `Runner` 流程运行，但使用隔离的临时数据库、会话目录和 fixture 数据，不会碰 `~/.myark` 或真实照片库。默认用例全部使用 `fixtures/demo.json`：它是演示库快照（34 张照片、18 个人物、本人绑定、用户档案、长期记忆和会话文件），所以评测内容与演示库一致。

## 运行

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval \
  -suite photos \
  -judge-model deepseek-flash
```

- 模型配置：`-provider`、`-model`、`-base-url`，API Key 从 `ARK_EVAL_API_KEY` 读取。
- 使用 OpenAI 兼容接口的第三方服务（例如火山方舟）时用 `-provider openai`，`-base-url` 填到版本前缀为止，CLI 会自行拼接 `/chat/completions`：

  ```bash
  # 在仓库根目录执行
  export ARK_EVAL_API_KEY="$ARK_API_KEY"

  go run ./cmd/ark-eval \
    -provider openai \
    -base-url https://ark.cn-beijing.volces.com/api/v3 \
    -model doubao-seed-2-2-turbo-261215 \
    -judge-model doubao-seed-2-2-turbo-261215 \
    -repeat 5
  ```

  Judge 不填时沿用主模型的供应商、接口地址和 API Key；不配置 Judge 会让 `grounded` / `abstain` 用例失败。
- `-judge-model` 可选。`grounded` / `abstain` 用例需要 Judge；没配置时这些用例会失败。
- `-out` 默认 `eval-results/`，每次在下面建一个时间目录。
- `-fail-on-failure=false` 时即使有失败用例也返回 0。
- `-suite` 多个 suite 用逗号分隔。
- `-baseline <旧 report.json>` 会打印相对上次的回归 / 改善 / 新增 / 移除。
- `-repeat N` 把每个用例重复 N 次（ID 加 `#1`、`#2`），报告按每次运行分别统计，用来观察模型稳定性，并额外汇总 `pass@k` / `pass^k`（k=1 到 N）。

  对一个原始用例的 n 次重复、其中 c 次通过：`pass@k` = 1 - C(n-c,k)/C(n,k)，表示随机取 k 次至少成功一次；`pass^k` = C(c,k)/C(n,k)，表示随机取 k 次全部成功。k=1 时两者都等于普通通过率；k=n 时 `pass@n` 是“至少一次通过”的用例占比，`pass^n` 是“全部通过”的用例占比。

报告包含：

- `report.md` / `report.json`：通过率、每用例检查、工具级统计
- `traces/<case>.json`：原始事件、最终回答、工具参数/结果、审批决定、token 和耗时

## 用例

每条用例是 `cases/*.jsonl` 的一行：

```json
{
  "id": "photos.wedding_location",
  "suite": "photos",
  "fixture": "basic",
  "prompt": "我结婚时在西湖拍的婚纱照，是哪一张照片？",
  "follow_ups": [],
  "approvals": [],
  "expect": {
    "must_call_any": ["query_photos_by_content"],
    "must_not_call": ["run_command"],
    "answer_contains": ["西湖"],
    "grounded": true,
    "max_tool_calls": 3
  }
}
```

- `approvals` 按出现顺序回复每一次审批中断，取值为 `approve` / `reject`；没有配置时出现中断会直接失败，不会静默放行。
- `must_call_args_contain` / `must_call_result_contain` 按工具名检查参数和返回片段。
- `expected_files` 检查会话目录里的文件；路径相对会话目录，支持 `contains`、`not_contains`、`absent`。
- `grounded` / `abstain` 交给可选 LLM Judge（`internal/eval/judge.go`）。

## 工具选择专用 suite

`cases/tool-selection.jsonl` 只写工具选择期望（`must_call_any` / `must_not_call` / `no_tools`），不写参数、回答、Judge、审批和文件副作用，用来单独看模型有没有选对工具：

```bash
ARK_EVAL_API_KEY=... go run ./cmd/ark-eval -suite tool-selection -repeat 5
```

这个 suite 不需要 `-judge-model`。框架仍会检查 `run.status` 和回答非空；需要严格只看工具选择时，在报告里只统计 `tools.*` 检查。

## Fixture

`fixtures/demo.json` 是演示库快照，包含演示库的用户档案、长期记忆、人设、会话文件，以及 34 张带时间、地点、人物、caption 和文件名的照片；`owner` 把 USER.md 的本人绑定指向“我”。`fixtures/basic.json` 保留为最小 fixture（4 张照片），供测试和扩展参考。

照片检索为了不依赖 sidecar，使用 fixture 专用的 **keyword embedder**：按照片的 `keywords` 做确定性匹配，用来测 Agent 的推理、工具选择和流程。真实 sidecar 的 embedding 检索质量不在这套 fixture 的评测范围内。

Fixture 字段补充：`photos[].origin_path` 会写入照片记录，Agent 可以直接引用文件名；`owner` 在照片与人物写入后会写成 USER.md 的本人绑定，对应 `query_photos_by_people` 里的“我”。

## 加入回归

把失败的真实会话整理成最小 fixture + 一行 jsonl 用例，补到对应 suite；先用 `-suite` 跑子集，再跑全量。每个用例都有自己的临时数据库和会话目录，可以安全重复执行。
