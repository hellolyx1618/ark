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

// newHostContextPlugin 在每次模型请求末尾追加一条临时宿主上下文。
// 时间在构造插件（一次 run）时固定，同一轮工具循环的多次模型请求复用同一份；
// 追加只发生在本次推理请求的副本上，不写回会话事件，也不修改任何历史消息，
// 因此持久化历史的前缀在多次请求间保持一致，可以被供应商缓存命中。
// 插件需要排在日志与追踪插件之前，它们才能看到模型实际收到的内容。
func newHostContextPlugin(sessionDir string, now func() time.Time) (*plugin.Plugin, error) {
	hostContext := hostContextText(sessionDir, now())
	return plugin.New(plugin.Config{
		Name: "host-context",
		BeforeModelCallback: llmagent.BeforeModelCallback(func(_ agent.Context, req *adkmodel.LLMRequest) (*adkmodel.LLMResponse, error) {
			injectHostContext(req, hostContext)
			return nil, nil
		}),
	})
}

// injectHostContext 在所有持久化消息之后追加一条临时用户消息承载宿主上下文。
// 不能修改已有消息：易变内容放进前缀会让其后的整段历史缓存失效；追加在尾部时
// 它后面没有旧内容，下一次请求仍能命中全部历史前缀。
//
// 按实际发给 LLM 的消息结构举例（tools 字段固定不变，略去；HC 为临时追加，
// 不持久化；✓ 表示本次请求能命中的前缀）：
//
//	第 1 轮第 1 次（用户提问 U1）：
//	  system    : ...
//	  user      : U1
//	  user      : HC1
//
//	第 1 轮第 2 次（模型调用 TC1，工具返回 R1）：
//	  system    : ...
//	  user      : U1
//	  assistant : tool_calls=[TC1]
//	  tool      : R1
//	  user      : HC1
//	  ✓ system + user(U1)
//
//	第 1 轮第 3 次（模型再调用 TC2，工具返回 R2）：
//	  system    : ...
//	  user      : U1
//	  assistant : tool_calls=[TC1]
//	  tool      : R1
//	  assistant : tool_calls=[TC2]
//	  tool      : R2
//	  user      : HC1
//	  ✓ system + user(U1) + assistant(TC1) + tool(R1)
//
//	第 2 轮（模型已给出回答 A1，用户追问 U2）：
//	  system    : ...
//	  user      : U1
//	  assistant : tool_calls=[TC1]
//	  tool      : R1
//	  assistant : tool_calls=[TC2]
//	  tool      : R2
//	  assistant : A1        ← 上一轮回答，第一次作为输入出现
//	  user      : U2
//	  user      : HC2
//	  ✓ 一直到 tool(R2)
//
// 每次请求都与上一次请求比较最长公共前缀：上一次末尾的 HC 对应这一次新追加的
// assistant/tool/user 消息，而 HC 后面没有旧内容，所以此前持久化的全部消息（直到
// 上一次请求的最后一条持久化消息）都留在命中前缀里；只有新产生的 assistant/tool、
// 新用户消息和 HC 自身需要重新计算。并行工具调用时，同一次响应里的多个
// assistant tool_calls 和随后多条 tool 结果是连续的新后缀，结论不变。审批恢复
// 同理：HC 追加在恢复的 tool 消息之后，公共前缀一直到暂停点。若把 HC 插到最早
// 的用户消息之前，分歧点会出现在 user(U1) 开头，其后的整段历史与工具结果全部
// 失配，只有 system/tools 能命中。
//
// 按消息角色简写的多轮命中示例（S 是 system+tools，U/A 是用户消息与最终回答，
// TC/R 是工具调用与结果，HC 是临时宿主上下文，不持久化；✓ 是本次请求命中的前缀）：
//
//	第 1 轮第 1 次：S, U1, HC1
//	第 1 轮第 2 次：S, U1, TC1, R1, HC1
//	               ✓   ✓
//	第 1 轮第 3 次：S, U1, TC1, R1, TC2, R2, HC1
//	               ✓   ✓   ✓    ✓
//	第 2 轮第 1 次：S, U1, TC1, R1, TC2, R2, A1, U2, HC2
//	               ✓   ✓   ✓    ✓   ✓    ✓
//	第 3 轮第 1 次：S, U1, TC1, R1, TC2, R2, A1, U2, A2, U3, HC3
//	               ✓   ✓   ✓    ✓   ✓    ✓   ✓   ✓   ✓
//
// 每行 ✓ 与前面逗号分隔的项一一对应：公共前缀截至分歧点之前，分歧点紧跟
// 上一次请求末尾的 HC 之后。
func injectHostContext(req *adkmodel.LLMRequest, hostContext string) {
	if req == nil || strings.TrimSpace(hostContext) == "" {
		return
	}
	contents := slices.Clone(req.Contents)
	contents = append(contents, &genai.Content{
		Role:  genai.RoleUser,
		Parts: []*genai.Part{{Text: hostContext}},
	})
	req.Contents = contents
}
