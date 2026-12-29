package agent

import (
	"fmt"
	"slices"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
)

// newStripAgentIdentityPlugin 去掉 ADK 在每次模型请求前自动追加的
// agent 身份提示。ADK v2.11 的 identityRequestProcessor 会无条件追加
// `You are an agent. Your internal name is ...`，没有配置开关；这里在
// 其他插件和模型调用看到请求之前把它移除，避免它干扰 Ark 自己的提示词。
func newStripAgentIdentityPlugin(name, description string) (*plugin.Plugin, error) {
	identity := agentIdentityText(name, description)
	return plugin.New(plugin.Config{
		Name: "strip-agent-identity",
		BeforeModelCallback: llmagent.BeforeModelCallback(func(_ agent.Context, req *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
			stripAgentIdentity(req, identity)
			return nil, nil
		}),
	})
}

// agentIdentityText 与 ADK identityRequestProcessor 生成的内容保持一致。
func agentIdentityText(name, description string) string {
	parts := []string{fmt.Sprintf("You are an agent. Your internal name is %q.", name)}
	if description != "" {
		parts = append(parts, fmt.Sprintf("The description about you is %q.", description))
	}
	return strings.Join(parts, " ")
}

// stripAgentIdentity 从系统提示词的末尾移除 ADK 追加的身份提示。
// AppendInstructions 把身份提示拼在最后一个文本部分末尾；没有前置内容时
// 会单独变成一个部分，这两种形态都要处理。
func stripAgentIdentity(req *adkmodel.LLMRequest, identity string) {
	if req == nil || req.Config == nil || req.Config.SystemInstruction == nil || identity == "" {
		return
	}
	parts := req.Config.SystemInstruction.Parts
	if len(parts) == 0 {
		return
	}
	last := parts[len(parts)-1]
	if last == nil {
		return
	}
	if last.Text == identity {
		req.Config.SystemInstruction.Parts = parts[:len(parts)-1]
		return
	}
	suffix := "\n\n" + identity
	if !strings.HasSuffix(last.Text, suffix) {
		return
	}
	copied := slices.Clone(parts)
	lastCopy := *last
	lastCopy.Text = strings.TrimSuffix(last.Text, suffix)
	copied[len(copied)-1] = &lastCopy
	req.Config.SystemInstruction.Parts = copied
}
