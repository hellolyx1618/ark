package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/agent/guard"
)

// RunPolicy 是单轮运行的预算。字段为零时不启用对应预算；PolicyService 会填入默认值。
type RunPolicy struct {
	// WallClock 是一轮从开始到结束的总时长上限。
	WallClock time.Duration
	// MaxLLMCalls 是一轮最多允许多少次模型调用，由 ADK 的 RunConfig 执行。
	MaxLLMCalls int
	// MaxTotalTokens 是一轮累计 token 上限，包含模型主调用与压缩摘要调用；0 表示不启用。
	MaxTotalTokens int
	// ToolBudget 是工具调用与输出护栏的限制，对应策略文件里的 tool_ 前缀字段。
	ToolBudget guard.ToolBudgetPolicy

	// CompactionThresholdRatio 是触发上下文压缩的窗口占比；<=0 关闭压缩。
	CompactionThresholdRatio float64
	// CompactionFallbackThreshold 是连接窗口未知时使用的 prompt token 压缩阈值；
	// <=0 表示窗口未知时不启用压缩。已知窗口时以 window × ratio 为准。
	CompactionFallbackThreshold int
	// CompactionMinThreshold 是压缩阈值下限，低于该值时不启用压缩，
	// 避免固定系统提示词与工具声明占据大部分窗口时每轮反复压缩。
	CompactionMinThreshold int
	// EventRetentionSize 是压缩时保留原样的最近事件条数。
	EventRetentionSize int
	// SummaryTimeout 是单次摘要模型调用的超时。
	SummaryTimeout time.Duration
}

const (
	DefaultWallClock      = time.Hour
	DefaultMaxLLMCalls    = 30
	DefaultMaxTotalTokens = 200000

	DefaultCompactionThresholdRatio    = 0.75
	DefaultCompactionFallbackThreshold = 24576 // 相当于 32k 窗口 × 0.75，保守下限
	DefaultCompactionMinThreshold      = 4096
	DefaultEventRetentionSize          = 10
	DefaultSummaryTimeout              = 60 * time.Second
)

// DefaultRunPolicy 返回默认策略，供组装方创建 PolicyService。
func DefaultRunPolicy() RunPolicy {
	return defaultRunPolicy()
}

func defaultRunPolicy() RunPolicy {
	return RunPolicy{
		WallClock:                   DefaultWallClock,
		MaxLLMCalls:                 DefaultMaxLLMCalls,
		MaxTotalTokens:              DefaultMaxTotalTokens,
		ToolBudget:                  guard.DefaultToolBudgetPolicy(),
		CompactionThresholdRatio:    DefaultCompactionThresholdRatio,
		CompactionFallbackThreshold: DefaultCompactionFallbackThreshold,
		CompactionMinThreshold:      DefaultCompactionMinThreshold,
		EventRetentionSize:          DefaultEventRetentionSize,
		SummaryTimeout:              DefaultSummaryTimeout,
	}
}

// runPolicyFile 是 ~/.myark/policy.json 的平铺结构，键名与 RunPolicy 字段一一对应：
// tool_ 前缀对应 ToolBudget，compaction_ 前缀对应压缩配置。所有字段都可省略，
// 省略时沿用代码默认值；指针用于区分“没配置”和“显式配成 0”。
// tool_max_output_bytes 同时接受整数字节与带单位字符串（如 "128kb"、"1mb"）。
type runPolicyFile struct {
	WallClock                    string        `json:"wall_clock"`
	MaxLLMCalls                  *int          `json:"max_llm_calls"`
	MaxTotalTokens               *int          `json:"max_total_tokens"`
	ToolMaxCalls                 *int          `json:"tool_max_calls"`
	ToolMaxSameCall              *int          `json:"tool_max_same_call"`
	ToolMaxErrorStreak           *int          `json:"tool_max_error_streak"`
	ToolMaxOutputBytes           byteSizeValue `json:"tool_max_output_bytes"`
	CompactionThresholdRatio     *float64      `json:"compaction_threshold_ratio"`
	CompactionFallbackThreshold  *int          `json:"compaction_fallback_threshold"`
	CompactionMinThreshold       *int          `json:"compaction_min_threshold"`
	CompactionEventRetentionSize *int          `json:"compaction_event_retention_size"`
	CompactionSummaryTimeout     string        `json:"compaction_summary_timeout"`
}

// legacyRunPolicyFile 是旧版分组格式（run / tool / compaction），仅用于读时迁移。
type legacyRunPolicyFile struct {
	Run        legacyRunSettingsFile        `json:"run"`
	Tool       legacyToolSettingsFile       `json:"tool"`
	Compaction legacyCompactionSettingsFile `json:"compaction"`
}

type legacyRunSettingsFile struct {
	WallClock   string `json:"wall_clock"`
	MaxLLMCalls *int   `json:"max_llm_calls"`
}

type legacyToolSettingsFile struct {
	MaxCalls       *int `json:"max_calls"`
	MaxSameCall    *int `json:"max_same_call"`
	MaxErrorStreak *int `json:"max_error_streak"`
	MaxOutputBytes *int `json:"max_output_bytes"`
}

type legacyCompactionSettingsFile struct {
	ThresholdRatio *float64 `json:"threshold_ratio"`
	MinThreshold   *int     `json:"min_threshold"`
	RetentionSize  *int     `json:"event_retention_size"`
	SummaryTimeout string   `json:"summary_timeout"`
}

func parseRunPolicy(data []byte, defaults RunPolicy) (RunPolicy, error) {
	var file runPolicyFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return RunPolicy{}, fmt.Errorf("解析 JSON：%w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return RunPolicy{}, errors.New("JSON 末尾有多余内容")
	}

	policy := defaults
	if clock := strings.TrimSpace(file.WallClock); clock != "" {
		wallClock, err := time.ParseDuration(clock)
		if err != nil || wallClock < 0 {
			return RunPolicy{}, fmt.Errorf("wall_clock 不合法：%q", file.WallClock)
		}
		policy.WallClock = wallClock
	}
	if file.MaxLLMCalls != nil {
		if *file.MaxLLMCalls < 0 {
			return RunPolicy{}, errors.New("max_llm_calls 不能为负数")
		}
		policy.MaxLLMCalls = *file.MaxLLMCalls
	}
	if file.MaxTotalTokens != nil {
		if *file.MaxTotalTokens < 0 {
			return RunPolicy{}, errors.New("max_total_tokens 不能为负数")
		}
		policy.MaxTotalTokens = *file.MaxTotalTokens
	}
	if file.ToolMaxCalls != nil {
		if *file.ToolMaxCalls < 0 {
			return RunPolicy{}, errors.New("tool_max_calls 不能为负数")
		}
		policy.ToolBudget.MaxToolCalls = *file.ToolMaxCalls
	}
	if file.ToolMaxSameCall != nil {
		if *file.ToolMaxSameCall < 0 {
			return RunPolicy{}, errors.New("tool_max_same_call 不能为负数")
		}
		policy.ToolBudget.MaxSameToolCall = *file.ToolMaxSameCall
	}
	if file.ToolMaxErrorStreak != nil {
		if *file.ToolMaxErrorStreak < 0 {
			return RunPolicy{}, errors.New("tool_max_error_streak 不能为负数")
		}
		policy.ToolBudget.MaxToolErrorStreak = *file.ToolMaxErrorStreak
	}
	if file.ToolMaxOutputBytes.set {
		policy.ToolBudget.MaxOutputBytes = file.ToolMaxOutputBytes.bytes
	}
	if file.CompactionThresholdRatio != nil {
		ratio := *file.CompactionThresholdRatio
		if ratio < 0 || ratio > 1 {
			return RunPolicy{}, fmt.Errorf("compaction_threshold_ratio 应在 0 到 1 之间：%v", ratio)
		}
		policy.CompactionThresholdRatio = ratio
	}
	if file.CompactionFallbackThreshold != nil {
		if *file.CompactionFallbackThreshold < 0 {
			return RunPolicy{}, errors.New("compaction_fallback_threshold 不能为负数")
		}
		policy.CompactionFallbackThreshold = *file.CompactionFallbackThreshold
	}
	if file.CompactionMinThreshold != nil {
		if *file.CompactionMinThreshold < 0 {
			return RunPolicy{}, errors.New("compaction_min_threshold 不能为负数")
		}
		policy.CompactionMinThreshold = *file.CompactionMinThreshold
	}
	if file.CompactionEventRetentionSize != nil {
		if *file.CompactionEventRetentionSize < 0 {
			return RunPolicy{}, errors.New("compaction_event_retention_size 不能为负数")
		}
		policy.EventRetentionSize = *file.CompactionEventRetentionSize
	}
	if timeout := strings.TrimSpace(file.CompactionSummaryTimeout); timeout != "" {
		d, err := time.ParseDuration(timeout)
		if err != nil || d < 0 {
			return RunPolicy{}, fmt.Errorf("compaction_summary_timeout 不合法：%q", file.CompactionSummaryTimeout)
		}
		policy.SummaryTimeout = d
	}
	return policy, nil
}

// decodeLegacyRunPolicy 解析旧版分组格式；不是旧格式时 ok 为 false。
func decodeLegacyRunPolicy(data []byte) (legacyRunPolicyFile, bool, error) {
	var legacy legacyRunPolicyFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&legacy); err != nil {
		return legacyRunPolicyFile{}, false, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return legacyRunPolicyFile{}, false, errors.New("JSON 末尾有多余内容")
	}
	return legacy, true, nil
}

func legacyToFlatRunPolicyFile(legacy legacyRunPolicyFile) runPolicyFile {
	return runPolicyFile{
		WallClock:                    legacy.Run.WallClock,
		MaxLLMCalls:                  legacy.Run.MaxLLMCalls,
		ToolMaxCalls:                 legacy.Tool.MaxCalls,
		ToolMaxSameCall:              legacy.Tool.MaxSameCall,
		ToolMaxErrorStreak:           legacy.Tool.MaxErrorStreak,
		ToolMaxOutputBytes:           byteSizePtr(legacy.Tool.MaxOutputBytes),
		CompactionThresholdRatio:     legacy.Compaction.ThresholdRatio,
		CompactionMinThreshold:       legacy.Compaction.MinThreshold,
		CompactionEventRetentionSize: legacy.Compaction.RetentionSize,
		CompactionSummaryTimeout:     legacy.Compaction.SummaryTimeout,
	}
}

// byteSizeValue 兼容 policy.json 里的整数字节与带单位字符串（按 1024 进制）。
// set 用于区分字段省略与显式配置 0；序列化回写时统一输出整数字节。
type byteSizeValue struct {
	set   bool
	bytes int
}

func (b *byteSizeValue) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*b = byteSizeValue{}
		return nil
	}
	var raw string
	if len(trimmed) > 0 && trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return err
		}
	} else {
		raw = string(trimmed)
	}
	n, err := parseByteSize(raw)
	if err != nil {
		return err
	}
	*b = byteSizeValue{set: true, bytes: n}
	return nil
}

func (b byteSizeValue) MarshalJSON() ([]byte, error) {
	if !b.set {
		return []byte("null"), nil
	}
	return json.Marshal(b.bytes)
}

func byteSizeOf(value int) byteSizeValue {
	return byteSizeValue{set: true, bytes: value}
}

func byteSizePtr(value *int) byteSizeValue {
	if value == nil {
		return byteSizeValue{}
	}
	return byteSizeOf(*value)
}

// parseByteSize 解析整数字节或 "128kb" / "1mib" 这类带单位字符串，统一按 1024 进制。
func parseByteSize(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("不能为空")
	}
	lower := strings.ToLower(s)
	factor := 1
	for _, unit := range []struct {
		suffix string
		size   int
	}{
		{"kib", 1024},
		{"kb", 1024},
		{"mib", 1024 * 1024},
		{"mb", 1024 * 1024},
	} {
		if strings.HasSuffix(lower, unit.suffix) {
			factor = unit.size
			s = strings.TrimSpace(s[:len(s)-len(unit.suffix)])
			break
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > math.MaxInt/factor {
		return 0, fmt.Errorf("tool_max_output_bytes 不合法：%q（支持整数字节或 \"128kb\" / \"1mb\"）", raw)
	}
	return n * factor, nil
}

func defaultRunPolicyFile(policy RunPolicy) runPolicyFile {
	return runPolicyFile{
		WallClock:                    policy.WallClock.String(),
		MaxLLMCalls:                  intPtr(policy.MaxLLMCalls),
		MaxTotalTokens:               intPtr(policy.MaxTotalTokens),
		ToolMaxCalls:                 intPtr(policy.ToolBudget.MaxToolCalls),
		ToolMaxSameCall:              intPtr(policy.ToolBudget.MaxSameToolCall),
		ToolMaxErrorStreak:           intPtr(policy.ToolBudget.MaxToolErrorStreak),
		ToolMaxOutputBytes:           byteSizeOf(policy.ToolBudget.MaxOutputBytes),
		CompactionThresholdRatio:     floatPtr(policy.CompactionThresholdRatio),
		CompactionFallbackThreshold:  intPtr(policy.CompactionFallbackThreshold),
		CompactionMinThreshold:       intPtr(policy.CompactionMinThreshold),
		CompactionEventRetentionSize: intPtr(policy.EventRetentionSize),
		CompactionSummaryTimeout:     policy.SummaryTimeout.String(),
	}
}

func intPtr(value int) *int {
	return &value
}

func floatPtr(value float64) *float64 {
	return &value
}
