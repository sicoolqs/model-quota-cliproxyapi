package balance

import (
	"fmt"
	"testing"
)

// TestIsOpenCodeGoEntitlement 锁定「退订」与「查询故障」的区分：
// 只有 403 且响应体带 EntitlementError 才视为没有生效中的 Go 订阅。
func TestIsOpenCodeGoEntitlement(t *testing.T) {
	entitlementBody := `{"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"403 + EntitlementError", &UpstreamError{StatusCode: 403, Message: "上游返回 HTTP 403", Body: entitlementBody}, true},
		{"包装后的 403 + EntitlementError", fmt.Errorf("查询失败: %w", &UpstreamError{StatusCode: 403, Body: entitlementBody}), true},
		{"401 + EntitlementError", &UpstreamError{StatusCode: 401, Body: entitlementBody}, false},
		{"403 + 鉴权错误", &UpstreamError{StatusCode: 403, Body: `{"type":"error","error":{"type":"AuthError"}}`}, false},
		{"403 + WAF HTML 拦截页", &UpstreamError{StatusCode: 403, Body: "<html><body>Forbidden</body></html>"}, false},
		{"403 无响应体", &UpstreamError{StatusCode: 403}, false},
		{"非上游错误", fmt.Errorf("网络不可达"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := IsOpenCodeGoEntitlement(c.err); got != c.want {
			t.Errorf("%s：IsOpenCodeGoEntitlement = %v，期望 %v", c.name, got, c.want)
		}
	}
}

// TestOpenCodeGoNotSubscribedEntries 锁定信息态条目的字段：面板靠 Notice 走灰色样式。
func TestOpenCodeGoNotSubscribedEntries(t *testing.T) {
	entries := OpenCodeGoNotSubscribedEntries()
	if len(entries) != 1 {
		t.Fatalf("应返回 1 条信息态条目，得到 %d", len(entries))
	}
	entry := entries[0]
	if entry.Provider != "opencode-go" {
		t.Errorf("Provider 应为 opencode-go，得到 %q", entry.Provider)
	}
	if !entry.Notice {
		t.Error("信息态条目必须标记 Notice")
	}
	if entry.Remaining != "未订阅" {
		t.Errorf("Remaining 应为「未订阅」，得到 %q", entry.Remaining)
	}
	if entry.UsedPercent != nil {
		t.Error("信息态条目不应带 used_percent，否则面板会画出进度条")
	}
	if entry.ResetAtMS != 0 {
		t.Error("信息态条目不应带重置时间")
	}
}
