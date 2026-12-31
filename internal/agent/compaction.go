// 上下文压缩（Context Compaction）：怎么确定是否压缩、何时压缩、压多少
//
// 算法本身复用 adk-go v2.11.0 的 session/compaction，本文件只负责把当前连接的
// ContextWindow 与运行策略换算成 compaction.Config。Ark 不自己实现摘要或历史裁剪。
//
// 1. 为什么选 tail-retention（尾部保留），而不是 sliding window（滑动窗口）
//
// tail-retention：每次模型调用前检查 prompt token 数，超过 TokenThreshold 时，
// 把「除最近 EventRetentionSize 条事件以外」的历史交给摘要模型，生成一条
// Actions.Compaction 记录；下一次组装 prompt 时，该记录覆盖的时间范围内的原始
// 事件被丢弃，由摘要顶替。每一轮摘要都以上一轮摘要为种子，因此 prompt 大小有上限。
//
// sliding window：每 N 轮把整轮对话压成一段摘要，但摘要不再被二次摘要，prompt
// 仍会随对话长度增长，只能降低增速而不能封顶；与 tail-retention 同时启用还会
// 互相抢事件，导致 tail-retention 长期不触发。所以 Ark 只启用 tail-retention
// （CompactionInterval 保持 0）。
//
// 2. ContextWindow 从哪来
//
// 来自当前生效连接（llm_connections.context_window）：用户手填，或在设置页
// 「测试连接」/「保存」时自动探测（OpenAI 兼容 /models 与 /models/{id} 的
// context_length、top_provider.context_length、max_model_len、max_input_tokens
// 等字段；Ollama /api/show 的 parameters.num_ctx 与 model_info.*.context_length）。
// 探测不到就是 0，表示窗口未知。
//
// 3. 阈值怎么算
//
//   窗口已知：TokenThreshold = ContextWindow × CompactionThresholdRatio（默认 0.75）
//   窗口未知：TokenThreshold = CompactionFallbackThreshold（默认 24576）
//   EventRetentionSize = policy.EventRetentionSize（默认 10 条）
//   SummaryTimeout = policy.SummaryTimeout（默认 60s）
//
// ADK 比较的 token 数取自模型上一次报告的 PromptTokenCount（包含系统提示词、
// 工具声明、上一轮摘要与保留尾部），并加上此后新增事件的估算值。窗口已知时
// 0.75 留出约 25% 给回复输出和固定开销；窗口未知时不按模型名猜窗口，而是用
// 一条保守的绝对触发线（按至少 32k 窗口的 75% 取 24576，宁可早压缩也不撞
// 上下文上限），并允许通过 CompactionFallbackThreshold=0 退回「未知即关闭」。
// 若算出的阈值小于 CompactionMinThreshold（默认 4096），或已知窗口时阈值
// 不小于窗口，直接返回 nil 关闭压缩：固定开销本身就有几千 token，阈值过低
// 会导致压缩后立刻再次越线，每轮都多花一次摘要调用却压不下去。
// EventRetentionSize 必须大于 0，否则会把本轮正在回答的问题一起摘要掉；
// 最近 N 条事件始终以原始形态保留。
//
// 4. 触发、落库与降级
//
// 超过阈值且尾部之外存在可压缩窗口时，用当前连接的模型（非流式）生成摘要。
// 摘要使用中文提示词（见 summaryPromptTemplate），保留 ADK 默认模板的语言标注、
// 工具 grounding 与 Durable facts 逐字留存三条约束；摘要作为一条
// Actions.Compaction 事件写入会话历史，正文不在 ev.Content 上；
// AG-UI 转换层与历史回放都跳过它的正文，不把它显示成助手回复或空轮次，但把
// 摘要调用的 token 用量并入本轮。摘要失败不会中断回答：ADK 对 tail-retention
// 内部降级，Runner 对 post-invocation 的 compaction.ErrCompaction 记日志后
// 继续本轮。
//
// 5. 如何避免破坏 function response（call / response 配对）
//
// 压缩必须区分两件事：工具调用与响应的配对不能被切断，而摘要模型看到的工具
// 文本本身则会被限制长度。
//
// 配对完整性由 adk-go 保证，主要靠四层机制：
//   - 尾部保留与当前轮保护：EventRetentionSize 条最近事件始终以原始形态留在
//     prompt 尾部（ADK Config.Validate 禁止它为 0）；liveHead 还会单独锁住当前
//     invocation 的第一条事件（用户本轮提问），避免工具轮次多时把正在回答的
//     问题压掉。
//   - 自包含前缀：longestSelfContainedPrefix 从左到右用 openIDs 跟踪未闭合的
//     FunctionCall.ID、RequestedToolConfirmations、RequestedAuthConfigs，
//     FunctionResponse.ID 负责关闭对应义务；只有 openIDs 为空的位置才允许作为
//     压缩边界，找不到平衡点就放弃本次压缩，绝不把 call 摘要掉而把 response
//     留在 prompt 里变成孤儿。缺少 ID 的 call 使用事件下标合成键，永远无法被
//     关闭，因此宁可不压缩。
//   - 时间戳与竞态：压缩覆盖是闭区间 [StartTimestamp, EndTimestamp]，prompt
//     组装会删掉区间内所有原始事件，所以切分点必须避开同时间戳事件组
//     （tieSafeCut）；摘要生成期间落进区间的新事件由 RangeRaced 丢弃该摘要，
//     或由 RepairAfterAppend 记为 ExcludedEvents 洞继续保留原始事件。
//   - 阻塞头与长运行工具：skipBlockedHead 遇到长期未响应的 call 时跳过阻塞头，
//     并拒绝回答这些 call 的 response；Apply.recoverCompactedFunctionCalls
//     则在「call + 占位响应被压缩、真实结果稍后到达」时把原始 call 与并行兄弟
//     的最新 response 插回，保证配对（ADK 组装 prompt 会静默丢弃中间孤儿响应）。
//
// 工具响应文本本身：LLMSummarizer 默认 MaxToolContentChars=2000、
// MaxTranscriptChars=200000。formatEvents 渲染 FunctionCall.Args 与
// FunctionResponse.Response 时按字符截断到 2000 并附 "... [truncated N chars]"；
// 这仅作用于喂给摘要模型的一次性转录，不修改会话存储中的原始事件，也不影响
// 尾部保留的响应。转录超过 MaxTranscriptChars 时直接报错并跳过压缩，不会静默
// 丢弃旧事件再删除历史。Ark 当前只传 Model 与 Timeout，沿用这两个默认值；若
// 需要摘要看到更完整的工具输出，可调大 MaxToolContentChars（负值关闭截断），
// 代价是摘要调用输入与摘要文本变大。此外 tool_max_output_bytes（默认 128 KiB）
// 在工具输出落库前就限制单轮累计字节，减少超大响应进入上下文。
//
// 6. 可覆盖项
//
// ~/.myark/policy.json 的 compaction_threshold_ratio、compaction_fallback_threshold、
// compaction_min_threshold、compaction_event_retention_size、compaction_summary_timeout
// 可覆盖上述默认值；把 compaction_threshold_ratio 或 compaction_event_retention_size
// 显式配成 0 即关闭压缩。省略这些字段时沿用默认值。

package agent

import (
	"context"
	"fmt"
	"log/slog"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session/compaction"

	"github.com/hellolyx1618/ark/internal/llm"
)

// summaryPromptTemplate 是压缩摘要的中文提示词，逐条对应 ADK 默认模板的三条关键约束：
// 语言标注、工具名 grounding、Durable facts 逐字留存。必须保留
// compaction.ConversationHistoryPlaceholder，ADK 会填入转义后的事件转录。
const summaryPromptTemplate = "以下是一段用户与 AI 助手之间的对话历史，开头可能已经包含上一轮的压缩摘要。" +
	"请复述用户诉求，总结当前上下文、已作出的关键决定与已获得的信息，以及尚未解决的问题或任务。" +
	"用简洁的中文 Markdown 输出。\n\n" +
	"转录标签说明：user: 为用户发言，model: 为助手回复（若内容是一段摘要则为上一轮压缩结果），" +
	"Tool response from <工具名>: 为工具返回，<工具名> called tool: 为工具调用，(thought) 为模型思考。\n\n" +
	"强制要求：\n" +
	"1. 在摘要开头明确写出用户使用的主要语言，例如「对话语言：中文」。\n" +
	"2. 如果助手调用过工具，准确列出使用过的工具原名，保持工具依据。\n" +
	"3. 保留名为「Durable facts（持久事实）」的小节，逐条列出用户陈述过的每个具体细节：" +
	"标识符、姓名、日期、数字、选定的选项及其理由，全部逐字照抄，不得改写或概括。" +
	"这段历史可能已经是摘要的摘要，因此其中已有的持久事实即使年代久远、与最近话题无关，也必须原样延续；" +
	"为节省空间只能删减叙述，绝不能丢弃或泛化任何持久事实。\n" +
	"其余部分保持简洁，只保留交互要点。\n\n" +
	compaction.ConversationHistoryPlaceholder

// compactionConfigForWindow 把窗口与策略换算成 ADK 的 tail-retention 配置：
// 窗口已知时 TokenThreshold = window × threshold_ratio；窗口未知时直接用
// CompactionFallbackThreshold，避免因为探测不到窗口就完全不压缩。阈值必须
// 大于 0 且不低于 min_threshold，已知窗口时还必须严格小于 window；任一条件
// 不满足就返回 nil（关闭压缩）。摘要器绑定当前连接的模型，并受 SummaryTimeout 约束。
func compactionConfigForWindow(window int, policy RunPolicy, mdl adkmodel.LLM) (*compaction.Config, error) {
	if policy.CompactionThresholdRatio <= 0 || policy.EventRetentionSize <= 0 {
		return nil, nil
	}
	var threshold int
	if window > 0 {
		threshold = int(float64(window) * policy.CompactionThresholdRatio)
		if threshold >= window {
			return nil, nil
		}
	} else {
		threshold = policy.CompactionFallbackThreshold
	}
	if threshold <= 0 || threshold < policy.CompactionMinThreshold {
		return nil, nil
	}
	// 未设置 MaxToolContentChars / MaxTranscriptChars 时沿用 ADK 默认
	// （单段工具文本 2000 字符、整份转录 200000 字符），只影响摘要转录，
	// 不改动会话中保留的原始 function response。
	summarizer, err := compaction.NewLLMSummarizer(compaction.LLMSummarizerConfig{
		Model:          mdl,
		PromptTemplate: summaryPromptTemplate,
		Timeout:        policy.SummaryTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("构造上下文压缩摘要器失败：%w", err)
	}
	return &compaction.Config{
		TokenThreshold:     threshold,
		EventRetentionSize: policy.EventRetentionSize,
		Summarizer:         summarizer,
	}, nil
}

// compactionConfig 读取当前生效连接的 ContextWindow 并生成这一轮的压缩配置。
// 每轮都重新读取，切换连接或修改窗口后下一轮立即生效；读取失败只降级为不压缩。
func (r *Runner) compactionConfig(ctx context.Context, mdl adkmodel.LLM, policy RunPolicy) (*compaction.Config, error) {
	if r.settings == nil {
		return nil, nil
	}
	conn, err := llm.ActiveConnection(ctx, r.settings)
	if err != nil {
		slog.Warn("ark/agent: 读取当前连接失败，跳过上下文压缩", "err", err)
		return nil, nil
	}
	return compactionConfigForWindow(conn.ContextWindow, policy, mdl)
}
