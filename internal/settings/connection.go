package settings

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
)

// CheckPhase 是一次“测试连接”的阶段。
type CheckPhase string

const (
	CheckIdle     CheckPhase = ""
	CheckChecking CheckPhase = "checking"
	CheckOK       CheckPhase = "ok"
	CheckFailed   CheckPhase = "failed"
)

// ConnectionCheck 记录一次“测试连接”针对哪份配置、结果是什么。
// ConfigKey 是测试时草稿的指纹；草稿改动后，这份结果不再适用。
type ConnectionCheck struct {
	Phase         CheckPhase
	ConfigKey     string
	Message       string
	Latency       time.Duration
	ContextWindow int // 测试连接时顺带探测到的上下文窗口，0 表示未探测到
}

// connectionKey 把一份连接配置变成指纹。只用于比较“测试结果是否还对应当前草稿”
// 与“草稿是否等于已保存的配置”，不是密钥的存储方式。
func connectionKey(parts ...string) string {
	h := sha256.New()
	for _, value := range parts {
		value = strings.TrimSpace(value)
		h.Write([]byte(strconv.Itoa(len(value))))
		h.Write([]byte{':'})
		h.Write([]byte(value))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// maskSecret 返回脱敏后的密钥：长密钥保留开头 3 位与末尾 4 位，短密钥全部隐藏。
func maskSecret(secret string) string {
	runes := []rune(strings.TrimSpace(secret))
	if len(runes) == 0 {
		return ""
	}
	if len(runes) < 12 {
		return strings.Repeat("•", len(runes))
	}
	return string(runes[:3]) + "…" + string(runes[len(runes)-4:])
}

func formatCheckLatency(d time.Duration) string {
	switch {
	case d <= 0:
		return "0 ms"
	case d < time.Millisecond:
		return "<1 ms"
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Round(time.Millisecond).Milliseconds())
	default:
		return fmt.Sprintf("%.1f 秒", d.Round(100*time.Millisecond).Seconds())
	}
}

// saveStatusText 优先展示保存中与保存失败，其余时候有改动就提示未保存。
func saveStatusText(saving bool, status string, dirty bool) string {
	if saving {
		return "正在保存…"
	}
	if strings.HasPrefix(status, "保存失败") || strings.Contains(status, "未保存") {
		return status
	}
	if dirty {
		return "有未保存的更改"
	}
	return status
}

// connectionView 是设置卡片上“连接状态”的展示内容。
type connectionView struct {
	Badge  string
	Detail string
	Tone   s.Color
	Phase  CheckPhase
	Fresh  bool
	Saved  bool
}

// describeConnection 根据草稿指纹、已保存配置指纹与最近一次测试结果给出展示状态。
// 测试针对的是当时填写的内容；字段一改，旧结果就回到“未验证”，不会误标成已连接。
// current 表示这份配置就是当前生效的连接；为 false 时，即使已保存且测试通过，
// 也不能说成“当前生效”。
func describeConnection(key, saved string, check ConnectionCheck, current bool) connectionView {
	fresh := check.ConfigKey != "" && check.ConfigKey == key
	savedNow := key == saved
	if fresh {
		switch check.Phase {
		case CheckChecking:
			return connectionView{
				Badge: "测试中…", Detail: "正在检查网络、API Key 和模型…",
				Tone: s.Palette.Warning, Phase: check.Phase, Fresh: true, Saved: savedNow,
			}
		case CheckOK:
			detail := "连接成功 · 用时 " + formatCheckLatency(check.Latency) + " · 网络、API Key 与模型均可用"
			if check.ContextWindow > 0 {
				detail += " · 已探测上下文窗口 " + contextWindowText(check.ContextWindow) + " tokens"
			}
			badge := "测试通过 · 未保存"
			switch {
			case savedNow && current:
				badge = "当前生效 · 已连接"
			case savedNow:
				badge = "测试通过 · 未设为当前"
				detail += " · 点「保存并使用」后生效"
			default:
				detail += " · 保存后生效"
			}
			return connectionView{
				Badge: badge, Detail: detail,
				Tone: s.Palette.Success, Phase: check.Phase, Fresh: true, Saved: savedNow,
			}
		case CheckFailed:
			return connectionView{
				Badge: "连接失败", Detail: check.Message,
				Tone: s.Palette.Danger, Phase: check.Phase, Fresh: true, Saved: savedNow,
			}
		}
	}
	return connectionView{
		Badge: "未验证", Detail: "填写后点击「测试连接」，确认网络、API Key 和模型是否可用。",
		Tone: s.Palette.TextMuted,
	}
}

// conversationCheckView 读取当前草稿与测试结果，返回对话模型卡片要显示的连接状态。
func (m *Model) conversationCheckView() connectionView {
	current := m.EditingConnection.Get() == m.ActiveConnection.Get() &&
		m.EditingConnection.Get() != newConnectionID
	return describeConnection(m.conversationDraftKey(), m.ConvSaved.Get(), m.ConvCheck.Get(), current)
}

// imageCheckView 与 conversationCheckView 相同，用于图像生成配置。
func (m *Model) imageCheckView() connectionView {
	return describeConnection(m.imageDraftKey(), m.ImageSaved.Get(), m.ImageCheck.Get(), true)
}

// conversationDraftKey 是对话模型草稿的指纹；在绑定里调用会跟随全部编辑输入。
func (m *Model) conversationDraftKey() string {
	return connectionKey(m.Name.Get(), m.Provider.Get(), m.Model.Get(), m.BaseURL.Get(), m.APIKey.Get(),
		contextWindowDraftText(m.ContextWindow.Get()))
}

// imageDraftKey 是图像生成草稿的指纹；在绑定里调用会跟随四个输入。
func (m *Model) imageDraftKey() string {
	return connectionKey(m.ImageProvider.Get(), m.ImageModel.Get(), m.ImageBaseURL.Get(), m.ImageAPIKey.Get())
}

// contextWindowText 把探测或保存的窗口值格式化成输入框文本；0 表示未设置。
func contextWindowText(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// contextWindowDraftText 把输入框文本归一化成指纹里的窗口值：
// 允许用逗号或空格分组，例如 128,000；非法输入保留原文，避免被误判为已保存。
func contextWindowDraftText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if n, err := parseContextWindow(s); err == nil {
		return contextWindowText(n)
	}
	return s
}

// parseContextWindow 解析用户填写的上下文窗口（token）。留空返回 0。
func parseContextWindow(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	cleaned := strings.NewReplacer(",", "", " ", "", "_", "").Replace(s)
	n, err := strconv.Atoi(cleaned)
	if err != nil || n < 1000 || n > 10_000_000 {
		return 0, fmt.Errorf("上下文窗口请填写 1000 到 10000000 之间的整数（token），或留空")
	}
	return n, nil
}
