package agent

import (
	"slices"
	"strings"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/genai"
)

const hostContextTimeLayout = "2006-01-02 15:04:05 -07:00"

// hostContextText 生成每轮提供给模型的宿主上下文。会话目录进入模型请求，
// 但不进入 ADK 会话事件，所以不会被历史回放或界面展示。
func hostContextText(sessionDir string, now time.Time) string {
	var b strings.Builder
	b.WriteString("<host_context>\n")
	b.WriteString("当前时间：" + now.Format(hostContextTimeLayout) + "\n")
	if dir := strings.TrimSpace(sessionDir); dir != "" {
		b.WriteString("当前会话目录：" + dir + "\n")
	}
	b.WriteString("</host_context>")
	return b.String()
}

// newHostContextPlugin 在每次模型请求前把宿主上下文拼到当前用户消息前面。
// ADK 为模型请求复制会话内容，因此这里的改动只作用于本次推理请求，不会写回
// 会话事件。插件需要排在日志与追踪插件之前，它们才能看到模型实际收到的内容。
func newHostContextPlugin(sessionDir string, now func() time.Time) (*plugin.Plugin, error) {
	return plugin.New(plugin.Config{
		Name: "host-context",
		BeforeModelCallback: llmagent.BeforeModelCallback(func(_ agent.Context, req *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
			injectHostContext(req, hostContextText(sessionDir, now()))
			return nil, nil
		}),
	})
}

// injectHostContext 找到最近一条带文本的用户消息，在保留原消息结构的前提下
// 给第一个文本 Part 加上宿主上下文。找不到用户文本时什么也不做。
func injectHostContext(req *adkmodel.LLMRequest, hostContext string) {
	if req == nil || strings.TrimSpace(hostContext) == "" {
		return
	}
	for i := len(req.Contents) - 1; i >= 0; i-- {
		content := req.Contents[i]
		if content == nil || content.Role != genai.RoleUser {
			continue
		}
		parts := make([]*genai.Part, len(content.Parts))
		inserted := false
		for j, part := range content.Parts {
			if part == nil {
				continue
			}
			cp := *part
			if !inserted && cp.FunctionCall == nil && cp.FunctionResponse == nil && !cp.Thought && cp.Text != "" {
				if strings.HasPrefix(strings.TrimSpace(cp.Text), "<host_context>") {
					return
				}
				cp.Text = hostContext + "\n\n" + cp.Text
				inserted = true
			}
			parts[j] = &cp
		}
		if !inserted {
			continue
		}
		copied := *content
		copied.Parts = parts
		contents := slices.Clone(req.Contents)
		contents[i] = &copied
		req.Contents = contents
		return
	}
}
