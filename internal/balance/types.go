// Package balance 定义统一的余额/额度数据结构与各家供应商的解析逻辑。
// 查询结果统一为 Report：每个供应商产生一组 Entry，页面按 Entry 渲染。
package balance

import (
	"fmt"
	"strconv"
	"strings"
)

// Entry 是一条归一化的额度/余额记录。
type Entry struct {
	// Provider 是供应商标识：glm、deepseek、opencode-go、opencode-zen 或 trae。
	Provider string `json:"provider"`
	// Label 是展示名，如 "5小时额度"。
	Label string `json:"label"`
	// UsedPercent 是已用百分比（0-100）。仅比例型条目有值。
	UsedPercent *float64 `json:"used_percent,omitempty"`
	// Remaining 是剩余量的文本展示，如 "70%" 或 "¥120.50"。
	Remaining string `json:"remaining,omitempty"`
	// Detail 是补充说明，如套餐档位、币种。
	Detail string `json:"detail,omitempty"`
	// ResetAtMS 是额度窗口重置时间的 Unix 毫秒时间戳。0 表示未知。
	ResetAtMS int64 `json:"reset_at_ms,omitempty"`
	// Notice 标记该条目是状态提示而非额度数据（例如 OpenCode Go 已退订）。
	// 面板用灰色样式展示，不画进度条。
	Notice bool `json:"notice,omitempty"`
}

// Report 是一次完整查询的聚合结果。
type Report struct {
	// Entries 是全部供应商的额度条目，按配置顺序排列。
	Entries []Entry `json:"entries"`
	// Errors 按供应商记录查询失败原因；查询失败的供应商不产生 Entries。
	Errors map[string]string `json:"errors,omitempty"`
	// FetchedAtMS 是查询完成的 Unix 毫秒时间戳。
	FetchedAtMS int64 `json:"fetched_at_ms"`
}

// GLMUsageResponse 对应智谱 /api/monitor/usage/quota/limit 的返回结构。
type GLMUsageResponse struct {
	Code int          `json:"code"`
	Msg  string       `json:"msg"`
	Data GLMUsageData `json:"data"`
}

// GLMUsageData 是智谱返回的套餐额度数据。
type GLMUsageData struct {
	Limits []GLMLimit `json:"limits"`
	Level  string     `json:"level"`
}

// GLMLimit 是一条智谱额度窗口。TOKENS_LIMIT 的两条分别对应 5 小时和每周窗口。
type GLMLimit struct {
	Type          string  `json:"type"`
	Percentage    float64 `json:"percentage"`
	Usage         float64 `json:"usage"`
	CurrentValue  float64 `json:"currentValue"`
	Remaining     float64 `json:"remaining"`
	NextResetTime int64   `json:"nextResetTime"`
}

// OpenCodeUsageResponse 对应 OpenCode Zen Go /zen/go/v1/usage 的返回结构。
type OpenCodeUsageResponse struct {
	Usage OpenCodeUsage `json:"usage"`
}

// OpenCodeUsage 是 OpenCode Go 套餐的三个额度窗口。
type OpenCodeUsage struct {
	Rolling OpenCodeWindow `json:"rolling"`
	Weekly  OpenCodeWindow `json:"weekly"`
	Monthly OpenCodeWindow `json:"monthly"`
}

// OpenCodeWindow 是一个滚动窗口的用量。ResetsAt 是 RFC3339 时间字符串。
type OpenCodeWindow struct {
	Status   string  `json:"status"`
	Percent  float64 `json:"percent"`
	ResetsAt string  `json:"resetsAt"`
}

// OpenCodeBillingResponse 对应 OpenCode Zen /console/api/billing/status 的返回结构。
// 金额字段单位为 1/1,000,000 美分（MicroCents），以 JSON 字符串下发；
// creditLimitMicroCents 可能为 null（无信用额度）。
type OpenCodeBillingResponse struct {
	BillingMode           string `json:"billingMode"`
	Mode                  string `json:"mode"`
	BalanceMicroCents     string `json:"balanceMicroCents"`
	CreditLimitMicroCents string `json:"creditLimitMicroCents"`
	AvailableMicroCents   string `json:"availableMicroCents"`
}

// TraeCoreResponse 对应 Trae 企业控制台 get_personal_core_data 的返回结构。
// 时间字段为秒或毫秒时间戳，ResetTime 是当前配额周期的重置时间。
type TraeCoreResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		ResetTime     int64 `json:"ResetTime"`
		ChatStartTime int64 `json:"ChatStartTime"`
		ChatEndTime   int64 `json:"ChatEndTime"`
	} `json:"Data"`
}

// TraeQuotaResponse 对应 get_personal_quota 的返回结构。
// custom_model_quota_list 中 token_quota 的单位为 10,000 tokens。
type TraeQuotaResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	UserModelQuota struct {
		HasUserQuota         bool             `json:"has_user_quota"`
		CustomModelQuotaList []TraeModelQuota `json:"custom_model_quota_list"`
	} `json:"user_model_quota"`
}

// TraeModelQuota 是一个企业模型的周期额度。
type TraeModelQuota struct {
	ConfigName        string    `json:"config_name"`
	DisplayName       string    `json:"display_name"`
	TokenQuota        traeCount `json:"token_quota"`
	PerUserTokenQuota traeCount `json:"per_user_token_quota"`
	TotalTokenQuota   traeCount `json:"total_token_quota"`
}

// TraeUsageResponse 对应 get_user_model_usage 的返回结构。
// 管理员视角返回 enterprise_model_usages；成员账号只返回 user_usage_list 明细。
type TraeUsageResponse struct {
	Code                  int             `json:"code"`
	Message               string          `json:"message"`
	EnterpriseModelUsages []TraeModelUsage `json:"enterprise_model_usages"`
	UserUsageList         []TraeUserUsage  `json:"user_usage_list"`
}

// TraeUserUsage 是一个成员在当前周期的模型用量明细。
type TraeUserUsage struct {
	UserID string           `json:"user_id"`
	Models []TraeModelUsage `json:"model_usage_detail_list"`
}

// TraeModelUsage 是一个模型在当前周期内的已用 token。
type TraeModelUsage struct {
	ModelName       string    `json:"model_name"`
	ConfigName      string    `json:"config_name"`
	DisplayName     string    `json:"display_name"`
	ConfigSource    int       `json:"config_source"`
	TokenUsed       traeCount `json:"token_used"`
	TotalTokens     traeCount `json:"total_token_usage"`
	InputTokenUsed  traeCount `json:"input_token_used"`
	OutputTokenUsed traeCount `json:"output_token_used"`
	InputTokenUsage traeCount `json:"input_token_usage"`
	OutputTokenUsage traeCount `json:"output_token_usage"`
}

// traeCount 兼容数字与数字字符串形式的计数/额度字段。
type traeCount uint64

func (c *traeCount) UnmarshalJSON(raw []byte) error {
	value := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if value == "" || value == "null" {
		*c = 0
		return nil
	}
	if parsed, err := strconv.ParseUint(value, 10, 64); err == nil {
		*c = traeCount(parsed)
		return nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed < 0 {
		return fmt.Errorf("invalid trae count")
	}
	*c = traeCount(parsed)
	return nil
}

// DeepSeekBalanceResponse 对应 DeepSeek /user/balance 的返回结构。
type DeepSeekBalanceResponse struct {
	IsAvailable  bool                     `json:"is_available"`
	BalanceInfos []DeepSeekBalanceInfo    `json:"balance_infos"`
}

// DeepSeekBalanceInfo 是一种币种的余额。
type DeepSeekBalanceInfo struct {
	Currency         string `json:"currency"`
	TotalBalance     string `json:"total_balance"`
	GrantedBalance   string `json:"granted_balance"`
	ToppedUpBalance  string `json:"topped_up_balance"`
}
