package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"strings"
	"time"
)

// runPolicyFile 是 ~/.myark/policy.json 的结构。所有字段都可省略，
// 省略时沿用代码里的默认值；指针用于区分“没配置”和“显式配成 0”。
type runPolicyFile struct {
	Run  runSettingsFile  `json:"run"`
	Tool toolSettingsFile `json:"tool"`
}

type runSettingsFile struct {
	WallClock   string `json:"wall_clock"`
	MaxLLMCalls *int   `json:"max_llm_calls"`
}

type toolSettingsFile struct {
	MaxCalls       *int `json:"max_calls"`
	MaxSameCall    *int `json:"max_same_call"`
	MaxErrorStreak *int `json:"max_error_streak"`
	MaxOutputBytes *int `json:"max_output_bytes"`
}

// loadRunPolicy 读取可选的策略文件；文件不存在时创建一份默认配置并使用
// 默认值，配置有误时记录日志并整体回退到默认值。
func loadRunPolicy(path string, defaults RunPolicy) RunPolicy {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := writeDefaultRunPolicy(path, defaults); err != nil {
			log.Printf("ark/agent: 创建默认策略配置 %s 失败，继续使用默认值：%v", path, err)
		}
		return defaults
	}
	if err != nil {
		log.Printf("ark/agent: 读取策略配置 %s 失败，使用默认值：%v", path, err)
		return defaults
	}
	policy, err := parseRunPolicy(data, defaults)
	if err != nil {
		log.Printf("ark/agent: 解析策略配置 %s 失败，使用默认值：%v", path, err)
		return defaults
	}
	return policy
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
	if clock := strings.TrimSpace(file.Run.WallClock); clock != "" {
		wallClock, err := time.ParseDuration(clock)
		if err != nil || wallClock < 0 {
			return RunPolicy{}, fmt.Errorf("run.wall_clock 不合法：%q", file.Run.WallClock)
		}
		policy.WallClock = wallClock
	}
	if file.Run.MaxLLMCalls != nil {
		if *file.Run.MaxLLMCalls < 0 {
			return RunPolicy{}, errors.New("run.max_llm_calls 不能为负数")
		}
		policy.MaxLLMCalls = *file.Run.MaxLLMCalls
	}
	if file.Tool.MaxCalls != nil {
		if *file.Tool.MaxCalls < 0 {
			return RunPolicy{}, errors.New("tool.max_calls 不能为负数")
		}
		policy.ToolBudget.MaxToolCalls = *file.Tool.MaxCalls
	}
	if file.Tool.MaxSameCall != nil {
		if *file.Tool.MaxSameCall < 0 {
			return RunPolicy{}, errors.New("tool.max_same_call 不能为负数")
		}
		policy.ToolBudget.MaxSameToolCall = *file.Tool.MaxSameCall
	}
	if file.Tool.MaxErrorStreak != nil {
		if *file.Tool.MaxErrorStreak < 0 {
			return RunPolicy{}, errors.New("tool.max_error_streak 不能为负数")
		}
		policy.ToolBudget.MaxToolErrorStreak = *file.Tool.MaxErrorStreak
	}
	if file.Tool.MaxOutputBytes != nil {
		if *file.Tool.MaxOutputBytes < 0 {
			return RunPolicy{}, errors.New("tool.max_output_bytes 不能为负数")
		}
		policy.MaxToolOutputBytes = *file.Tool.MaxOutputBytes
	}
	return policy, nil
}

func writeDefaultRunPolicy(path string, policy RunPolicy) error {
	data, err := json.MarshalIndent(defaultRunPolicyFile(policy), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func defaultRunPolicyFile(policy RunPolicy) runPolicyFile {
	return runPolicyFile{
		Run: runSettingsFile{
			WallClock:   policy.WallClock.String(),
			MaxLLMCalls: intPtr(policy.MaxLLMCalls),
		},
		Tool: toolSettingsFile{
			MaxCalls:       intPtr(policy.ToolBudget.MaxToolCalls),
			MaxSameCall:    intPtr(policy.ToolBudget.MaxSameToolCall),
			MaxErrorStreak: intPtr(policy.ToolBudget.MaxToolErrorStreak),
			MaxOutputBytes: intPtr(policy.MaxToolOutputBytes),
		},
	}
}

func intPtr(value int) *int {
	return &value
}
