package approval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// ToArgsMap 将任意工具入参（struct、map[string]any、JSON 字节等）统一转换为 map[string]any
func ToArgsMap(args any) map[string]any {
	if args == nil {
		return nil
	}
	if m, ok := args.(map[string]any); ok {
		return m
	}
	// 利用 JSON 序列化兜底转换强类型结构体（如 functiontool 的 TArgs）
	raw, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil
	}
	return res
}

// matchRule 判断单条规则是否命中当前工具调用
func matchRule(r Rule, toolName string, args map[string]any) bool {
	if r.ToolName != toolName {
		return false
	}
	// 无额外参数约束时，直接匹配整个工具
	if r.Constraints == nil {
		return true
	}
	return matchConstraints(r.Constraints, args)
}

func matchConstraints(c *Constraints, args map[string]any) bool {
	// 1. 检查 ArgExact（所有指定键必须完全相等）
	for k, expected := range c.ArgExact {
		actual, exists := args[k]
		if !exists || !reflect.DeepEqual(actual, expected) {
			return false
		}
	}

	// 2. 检查 ArgPrefix（所有指定键必须满足前缀匹配，自动兼容路径清洗）
	for k, prefix := range c.ArgPrefix {
		val, exists := args[k]
		if !exists {
			return false
		}
		strVal, ok := val.(string)
		if !ok {
			return false
		}
		cleanVal := filepath.Clean(strVal)
		cleanPrefix := filepath.Clean(prefix)
		// 按路径层级匹配，避免 /tmp/a 命中 /tmp/ab。
		if cleanVal != cleanPrefix && !strings.HasPrefix(cleanVal, cleanPrefix+string(os.PathSeparator)) {
			return false
		}
	}

	// 3. 检查 ArgContains（任意参数值包含任一敏感子串即视为命中）
	if len(c.ArgContains) > 0 {
		matchedAny := false
		for _, v := range args {
			s := fmt.Sprintf("%v", v)
			for _, sub := range c.ArgContains {
				if sub != "" && strings.Contains(s, sub) {
					matchedAny = true
					break
				}
			}
			if matchedAny {
				break
			}
		}
		if !matchedAny {
			return false
		}
	}

	return true
}
