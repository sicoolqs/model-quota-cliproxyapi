package balance

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// UpstreamError 携带上游 HTTP 状态码与响应体副本，供调用方映射到 JSON 信封的 http_status，
// 以及识别上游的结构化错误（例如 OpenCode 的 EntitlementError）。
type UpstreamError struct {
	StatusCode int
	Message    string
	// Body 是上游响应体的截断副本。用于在状态码之外判断业务语义，
	// 例如 403 + EntitlementError 表示「没有生效中的订阅」而不是鉴权故障。
	Body string
}

func (e *UpstreamError) Error() string {
	return e.Message
}

// NewUpstreamError 构造一个上游状态码错误。
func NewUpstreamError(statusCode int, format string, args ...any) *UpstreamError {
	return &UpstreamError{StatusCode: statusCode, Message: fmt.Sprintf(format, args...)}
}

// ErrOpenCodeNoUsageData 表示 Go 用量接口返回 200 但没有任何窗口数据。
// 常见于订阅到期后控制台残留的空记录：它不是查询故障，按信息态展示即可。
var ErrOpenCodeNoUsageData = errors.New("OpenCode 响应中没有额度数据")

// IsOpenCodeGoEntitlement 判断错误是否为「没有 Go 订阅」的明确拒绝。
// 只有 403 且响应体是 EntitlementError 时才成立：Cloudflare/WAF 之类返回的
// 403（HTML 拦截页）属于瞬时故障，不能被误判成「未订阅」。
func IsOpenCodeGoEntitlement(err error) bool {
	var upstream *UpstreamError
	if !errors.As(err, &upstream) {
		return false
	}
	if upstream.StatusCode != http.StatusForbidden {
		return false
	}
	return strings.Contains(upstream.Body, "EntitlementError")
}

// OpenCodeGoNotSubscribedEntries 返回「未订阅 OpenCode Go」的信息态条目。
// Notice 让面板用灰色样式展示，不画进度条，也不当作额度数据。
func OpenCodeGoNotSubscribedEntries() []Entry {
	return []Entry{{
		Provider:  "opencode-go",
		Label:     "订阅状态",
		Remaining: "未订阅",
		Detail:    "当前没有生效中的 Go 套餐，用量从 Zen 账户余额按量扣费",
		Notice:    true,
	}}
}
