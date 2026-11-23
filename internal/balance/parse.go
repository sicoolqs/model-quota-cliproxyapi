package balance

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseGLM 把智谱用量接口的响应体解析为归一化条目。
// limits 里 TOKENS_LIMIT 按窗口顺序对应 5 小时与每周额度，TIME_LIMIT 是 MCP 月度调用。
func ParseGLM(body []byte) ([]Entry, error) {
	var parsed GLMUsageResponse
	if errUnmarshal := json.Unmarshal(body, &parsed); errUnmarshal != nil {
		return nil, fmt.Errorf("解析智谱响应失败: %w", errUnmarshal)
	}
	if parsed.Code != 200 && parsed.Code != 0 {
		return nil, fmt.Errorf("智谱接口返回错误 %d: %s", parsed.Code, parsed.Msg)
	}
	// 上游数组顺序不保证：TOKENS_LIMIT 按窗口先后对应 5 小时/每周，TIME_LIMIT 是 MCP 月度调用。
	// 分别收集后固定按 5小时 → 每周 → MCP 输出。
	var tokenLimits []GLMLimit
	var timeLimits []GLMLimit
	for _, limit := range parsed.Data.Limits {
		switch limit.Type {
		case "TOKENS_LIMIT":
			tokenLimits = append(tokenLimits, limit)
		case "TIME_LIMIT":
			timeLimits = append(timeLimits, limit)
		}
	}
	if len(tokenLimits) == 0 && len(timeLimits) == 0 {
		return nil, fmt.Errorf("智谱响应中没有额度数据，可能不是 Coding Plan 套餐 key")
	}
	entries := make([]Entry, 0, len(tokenLimits)+len(timeLimits))
	tokenLabels := []string{"5小时额度", "每周额度"}
	for i, limit := range tokenLimits {
		label := tokenLabels[len(tokenLabels)-1]
		if i < len(tokenLabels) {
			label = tokenLabels[i]
		}
		used := limit.Percentage
		entries = append(entries, Entry{
			Provider:    "glm",
			Label:       label,
			UsedPercent: &used,
			Remaining:   percentRemaining(used),
			Detail:      planLevel(parsed.Data.Level),
			ResetAtMS:   normalizeResetMS(limit.NextResetTime),
		})
	}
	for _, limit := range timeLimits {
		entries = append(entries, Entry{
			Provider:  "glm",
			Label:     "MCP 每月调用",
			Remaining: fmt.Sprintf("%s / %s 次", trimFloat(limit.CurrentValue), trimFloat(limit.Usage)),
			Detail:    planLevel(parsed.Data.Level),
			ResetAtMS: normalizeResetMS(limit.NextResetTime),
		})
	}
	return entries, nil
}

// ParseDeepSeek 把 DeepSeek 余额接口的响应体解析为归一化条目。
func ParseDeepSeek(body []byte) ([]Entry, error) {
	var parsed DeepSeekBalanceResponse
	if errUnmarshal := json.Unmarshal(body, &parsed); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 DeepSeek 响应失败: %w", errUnmarshal)
	}
	if len(parsed.BalanceInfos) == 0 {
		return nil, fmt.Errorf("DeepSeek 响应中没有余额数据")
	}
	entries := make([]Entry, 0, len(parsed.BalanceInfos))
	for _, info := range parsed.BalanceInfos {
		detail := "余额充足"
		if !parsed.IsAvailable {
			detail = "账户不可用"
		}
		entries = append(entries, Entry{
			Provider:  "deepseek",
			Label:     "账户余额",
			Remaining: strings.TrimSpace(info.TotalBalance),
			Detail:    currencyLabel(info.Currency) + " · " + detail,
		})
	}
	return entries, nil
}

// ParseOpenCode 把 OpenCode Zen Go 用量接口的响应体解析为归一化条目。
// usage 下固定含 rolling/weekly/monthly 三个窗口，按 5小时 → 每周 → 每月输出。
func ParseOpenCode(body []byte) ([]Entry, error) {
	var parsed OpenCodeUsageResponse
	if errUnmarshal := json.Unmarshal(body, &parsed); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 OpenCode 响应失败: %w", errUnmarshal)
	}
	usage := parsed.Usage
	windows := []struct {
		label   string
		window  OpenCodeWindow
	}{
		{"5小时额度", usage.Rolling},
		{"每周额度", usage.Weekly},
		{"每月额度", usage.Monthly},
	}
	if usage.Rolling.ResetsAt == "" && usage.Weekly.ResetsAt == "" && usage.Monthly.ResetsAt == "" &&
		usage.Rolling.Percent == 0 && usage.Weekly.Percent == 0 && usage.Monthly.Percent == 0 {
		return nil, fmt.Errorf("OpenCode 响应中没有额度数据")
	}
	entries := make([]Entry, 0, len(windows))
	for _, item := range windows {
		used := item.window.Percent
		entries = append(entries, Entry{
			Provider:    "opencode-go",
			Label:       item.label,
			UsedPercent: &used,
			Remaining:   percentRemaining(used),
			Detail:      openCodeStatusDetail(item.window.Status),
			ResetAtMS:   parseRFC3339MS(item.window.ResetsAt),
		})
	}
	return entries, nil
}

// ParseOpenCodeZen 把 OpenCode Zen 账单状态接口的响应体解析为归一化条目。
// 可用余额优先取 availableMicroCents，缺失时回退 balanceMicroCents。
func ParseOpenCodeZen(body []byte) ([]Entry, error) {
	var parsed OpenCodeBillingResponse
	if errUnmarshal := json.Unmarshal(body, &parsed); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 OpenCode Zen 响应失败: %w", errUnmarshal)
	}
	availableRaw := strings.TrimSpace(parsed.AvailableMicroCents)
	if availableRaw == "" {
		availableRaw = strings.TrimSpace(parsed.BalanceMicroCents)
	}
	if availableRaw == "" {
		return nil, fmt.Errorf("OpenCode Zen 响应中没有余额数据")
	}
	available, errFormat := formatUSDMicroCents(availableRaw)
	if errFormat != nil {
		return nil, errFormat
	}
	details := make([]string, 0, 3)
	if label := openCodeBillingLabel(parsed.BillingMode, parsed.Mode); label != "" {
		details = append(details, label)
	}
	if balanceRaw := strings.TrimSpace(parsed.BalanceMicroCents); balanceRaw != "" && balanceRaw != availableRaw {
		if balance, errBalance := formatUSDMicroCents(balanceRaw); errBalance == nil {
			details = append(details, "账户余额 "+balance)
		}
	}
	if creditRaw := strings.TrimSpace(parsed.CreditLimitMicroCents); creditRaw != "" {
		if credit, errCredit := formatUSDMicroCents(creditRaw); errCredit == nil {
			details = append(details, "信用额度 "+credit)
		}
	}
	return []Entry{{
		Provider:  "opencode-zen",
		Label:     "可用余额",
		Remaining: available,
		Detail:    strings.Join(details, " · "),
	}}, nil
}

// openCodeBillingLabel 把计费模式转换为展示文本，未知取值原样保留。
func openCodeBillingLabel(billingMode, mode string) string {
	labels := make([]string, 0, 2)
	switch strings.ToLower(strings.TrimSpace(billingMode)) {
	case "":
	case "prepaid":
		labels = append(labels, "预付")
	case "postpaid":
		labels = append(labels, "后付")
	default:
		labels = append(labels, strings.TrimSpace(billingMode))
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "":
	case "pay-as-you-go":
		labels = append(labels, "按量付费")
	default:
		labels = append(labels, strings.TrimSpace(mode))
	}
	return strings.Join(labels, " · ")
}

// formatUSDMicroCents 把 MicroCents（百万分之一美分）整数文本格式化为美元，
// 例：999966720 → "$9.9996672"。小数位保留实际精度并去掉末尾零。
func formatUSDMicroCents(value string) (string, error) {
	amount, errParse := strconv.ParseInt(value, 10, 64)
	if errParse != nil {
		return "", fmt.Errorf("OpenCode Zen 余额数值非法: %q", value)
	}
	sign := ""
	if amount < 0 {
		sign = "-"
		amount = -amount
	}
	whole := amount / 100000000
	fraction := amount % 100000000
	if fraction == 0 {
		return fmt.Sprintf("%s$%d", sign, whole), nil
	}
	fractionText := strings.TrimRight(fmt.Sprintf("%08d", fraction), "0")
	return fmt.Sprintf("%s$%d.%s", sign, whole, fractionText), nil
}

// openCodeStatusDetail 把非 ok 的窗口状态转换为展示文本；ok 返回空。
func openCodeStatusDetail(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "ok":
		return ""
	default:
		return "状态: " + status
	}
}

// parseRFC3339MS 把 RFC3339 时间字符串（如 2026-10-19T07:55:51.000Z）转为 Unix 毫秒。
// 解析失败返回 0（未知）。
func parseRFC3339MS(value string) int64 {
	if value == "" {
		return 0
	}
	parsed, errParse := time.Parse(time.RFC3339, value)
	if errParse != nil {
		return 0
	}
	return parsed.UnixMilli()
}

func percentRemaining(used float64) string {
	remaining := 100 - used
	if remaining < 0 {
		remaining = 0
	}
	return fmt.Sprintf("%s%%", trimFloat(remaining))
}

// normalizeResetMS 把智谱的 nextResetTime 统一为 Unix 毫秒。
// 上游可能给秒或毫秒时间戳：低于 1e12 视为秒并换算；0 或异常值返回 0（未知）。
func normalizeResetMS(value int64) int64 {
	switch {
	case value <= 0:
		return 0
	case value < 1e12:
		return value * 1000
	default:
		return value
	}
}

func planLevel(level string) string {
	if level == "" {
		return ""
	}
	return "套餐: " + level
}

func currencyLabel(code string) string {
	switch strings.ToUpper(code) {
	case "CNY":
		return "人民币"
	case "USD":
		return "美元"
	default:
		return code
	}
}

// trimFloat 输出整数时去掉小数点，避免 "70.0%" 这类展示。
func trimFloat(value float64) string {
	if value == float64(int64(value)) {
		return fmt.Sprintf("%d", int64(value))
	}
	return fmt.Sprintf("%.1f", value)
}
