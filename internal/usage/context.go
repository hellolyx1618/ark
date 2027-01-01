package usage

// ContextFill 追踪当前对话上下文填满程度：最近一次模型请求实测的输入
// token 数，加上之后追加进历史、尚未被任何请求实测的内容估算。
//
// 只依赖实测值会漏掉两段：模型请求完成到下一次请求之间追加的助手回复与
// 工具结果；以及压缩把旧历史换成摘要、下一次请求还没发出之前，旧的实测
// 输入已经失效。Measure 用实测值替换旧的估算尾部；ResetBoundary 清掉
// 失效的实测值，从摘要内容重新开始估算，直到下一次 Measure 校准。
type ContextFill struct {
	measured      int64
	pendingTokens int64
	reset         bool
	baseline      int64
}

// NewContextFill 返回零值的 ContextFill。
func NewContextFill() *ContextFill { return &ContextFill{} }

// Measure 记录一次模型请求实测的输入 token 数，以及这次响应追加进历史
// 后给下一次请求新增的估算 token 数。实测值会替换掉旧的估算尾部。
func (c *ContextFill) Measure(promptTokens, appendedTokens int64) {
	if c == nil {
		return
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if appendedTokens < 0 {
		appendedTokens = 0
	}
	if c.reset {
		c.baseline = promptTokens
		c.reset = false
	}
	c.measured = promptTokens
	c.pendingTokens = appendedTokens
}

// AddPendingTokens 记录追加进历史、尚未被实测覆盖的内容估算 token 数。
func (c *ContextFill) AddPendingTokens(n int64) {
	if c == nil || n <= 0 {
		return
	}
	c.pendingTokens += n
}

// AddPendingBytes 按保守比例把追加的字节数折算成估算 token 数。
func (c *ContextFill) AddPendingBytes(n int64) {
	if c == nil || n <= 0 {
		return
	}
	c.pendingTokens += EstimateTokensFromBytes(n)
}

// ResetBoundary 标记历史在此处被压缩/检查点替换：之前实测的输入不再代表
// 当前上下文，估算从替换后的摘要内容重新开始，直到下一次 Measure 校准。
func (c *ContextFill) ResetBoundary(summaryTokens int64) {
	if c == nil {
		return
	}
	if summaryTokens < 0 {
		summaryTokens = 0
	}
	c.measured = 0
	c.pendingTokens = summaryTokens
	c.reset = true
	c.baseline = 0
}

// Used 返回当前上下文占用与是否含估算。还没有任何实测值且不在压缩边界
// 之后时返回 0 与 false——只凭尾部估算没有可对齐的基准，不报告占用。
func (c *ContextFill) Used() (tokens int64, estimated bool) {
	if c == nil {
		return 0, false
	}
	if c.measured == 0 && !c.reset {
		return 0, false
	}
	total := c.measured + c.pendingTokens
	if total <= 0 {
		return 0, false
	}
	return total, c.pendingTokens > 0 || c.reset
}

// Baseline 返回最近一次压缩边界之后第一次实测的输入 token 数（系统提示词、
// 工具声明与压缩摘要等不可再压缩的固定开销）；还没有该校准值时为 0。
func (c *ContextFill) Baseline() int64 {
	if c == nil || c.reset {
		return 0
	}
	return c.baseline
}

// PendingTokens 返回尚未被实测覆盖的尾部估算 token 数。
func (c *ContextFill) PendingTokens() int64 {
	if c == nil {
		return 0
	}
	return c.pendingTokens
}

// Measured 返回最近一次实测的输入 token 数；压缩边界后为 0。
func (c *ContextFill) Measured() int64 {
	if c == nil {
		return 0
	}
	return c.measured
}
