// Command ark-mcp-echo is a minimal MCP server for trying Ark's MCP support.
//
// It exposes two stdio tools:
//   - echo: returns the text it receives
//   - current_time: returns the local time in RFC3339
//
// Build and point Ark's ~/.myark/mcp.json at the binary:
//
//	go build -o ~/MyArk-demo/demo-tools/ark-mcp-echo ./examples/mcp-echo
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type echoInput struct {
	Text string `json:"text" jsonschema:"要原样返回的文本"`
}

type echoOutput struct {
	Text string `json:"text"`
}

type timeOutput struct {
	Time string `json:"time"`
}

func main() {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "ark-mcp-echo",
		Version: "1.0.0",
	}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "echo",
		Description: "原样返回输入的文本，用来验证 MCP 工具调用链路。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in echoInput) (*mcp.CallToolResult, echoOutput, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: in.Text}},
		}, echoOutput{Text: in.Text}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "current_time",
		Description: "返回本机当前时间（RFC3339）。",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, timeOutput, error) {
		now := time.Now().Format(time.RFC3339)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: now}},
		}, timeOutput{Time: now}, nil
	})

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		slog.Error("ark-mcp-echo 运行失败", "err", err)
		os.Exit(1)
	}
}
