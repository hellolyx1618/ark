package agui

// AG-UI 默认的 ID 生成器是随机的，实时流与历史重放会得到不同的 ID，
// 两条路径的渲染就无从对齐。Ark 全部改成派生 ID。
//
// 派生规则（docs/streaming-agui-design.md §5.4）：
//
//	threadId            = ADK sessionID
//	runId               = ADK invocationID
//	messageId           = "msg-" + <首个正文事件的 event ID>
//	工具结果 messageId  = "tool-" + toolCallId
//	reasoning messageId = "reason-msg-" + eventID

// messageID 是正文消息的 ID。
func messageID(eventID string) string { return "msg-" + eventID }

func toolCallMessageID(callID string) string { return "tool-" + callID }

func toolResultMessageID(callID string) string { return "tool-" + callID }

// reasoningMessageID 是思考消息的 ID。同一模型调用的多个 partial 块共用同一个思考消息，
// 折叠层按这个 ID 复用同一个 PartReasoning。
func reasoningMessageID(eventID string) string {
	return "reason-msg-" + eventID
}
