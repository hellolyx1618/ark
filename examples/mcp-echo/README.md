# 示例 MCP 服务：ark-mcp-echo

一个最小的 stdio MCP server，供本地验证 Ark 的 MCP 支持。它提供两个工具：

- `echo`：原样返回输入的文本
- `current_time`：返回本机当前时间（RFC3339）

## 构建

```bash
cd /Users/flyme/Workspace/ark
go build -o ~/MyArk-demo/demo-tools/ark-mcp-echo ./examples/mcp-echo
```

## 在 Ark 中配置

编辑当前数据目录的 `mcp.json`（演示环境是 `~/.myark-demo/mcp.json`）：

```json
{
  "version": 1,
  "servers": {
    "echo": {
      "enabled": true,
      "name": "示例 MCP",
      "transport": "stdio",
      "command": "/Users/flyme/MyArk-demo/demo-tools/ark-mcp-echo"
    }
  }
}
```

保存后，在 **设置 → 扩展 → MCP 服务** 点“刷新状态”。第一次连接成功时，Ark 会把发现的工具名写入

```json
"tools": ["current_time", "echo"]
```

之后可以在服务卡片里分别启用/关闭工具。删除 `tools` 字段会重新物化当前工具列表。

## 技能依赖示例

其他技能的 `SKILL.md` 可以声明依赖这个 MCP 服务：

```yaml
metadata:
  ark.requires: "mcp:echo"
```

只有 `echo` 服务 `enabled=true`、连接成功，并且至少有一个工具启用时，依赖它的技能才会加载。
