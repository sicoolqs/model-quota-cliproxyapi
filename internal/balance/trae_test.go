package balance

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	traeCoreJSON = `{"code":0,"message":"ok","Data":{"ChatStartTime":1793000000000,"ChatEndTime":1795592000000,"ResetTime":1795592000000}}`

	traeQuotaJSON = `{"code":0,"user_model_quota":{"has_user_quota":true,"custom_model_quota_list":[
		{"config_name":"glm-5.1","display_name":"GLM-5.1","token_quota":5},
		{"config_name":"kimi-k3","display_name":"Kimi K3","per_user_token_quota":10},
		{"config_name":"rotated-model","display_name":"10月Rotated","token_quota":1},
		{"config_name":"disabled-model","display_name":"Disabled","token_quota":0}
	]}}`

	traeUsageJSON = `{"code":0,"enterprise_model_usages":[
		{"model_name":"glm-5.1","config_source":2,"token_used":12500},
		{"model_name":"builtin-model","config_source":1,"token_used":99999}
	]}`

	traeMemberUsageJSON = `{"code":0,"user_usage_list":[
		{"user_id":"u1","model_usage_detail_list":[
			{"config_name":"glm-5.1","display_name":"GLM-5.1","config_source":2,"total_token_usage":10000},
			{"config_name":"builtin-model","config_source":1,"total_token_usage":99999}
		]},
		{"user_id":"u2","model_usage_detail_list":[
			{"config_name":"glm-5.1","display_name":"GLM-5.1","config_source":2,"total_token_usage":2500}
		]}
	]}`

	traeAIQuotaJSON = `{"code":0,"user_model_quota":{"has_user_quota":true,"custom_model_quota_list":[
		{"config_name":"glm-5.1","display_name":"GLM-5.1","token_quota":5},
		{"config_name":"AI/GLM-5.3-Flash","display_name":"11月AI/GLM-5.3-Flash","token_quota":8},
		{"config_name":"AI/deekseek-v4.1-flash","display_name":"11月AI/deepseek-v4.1-flash","per_user_token_quota":10}
	]}}`

	traeAIUsageJSON = `{"code":0,"enterprise_model_usages":[
		{"model_name":"AI/GLM-5.3-Flash","config_source":2,"token_used":40000}
	]}`
)

func TestParseTraeQuota(t *testing.T) {
	entries, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(traeQuotaJSON), []byte(traeUsageJSON), true)
	if errParse != nil {
		t.Fatalf("ParseTraeQuota 失败: %v", errParse)
	}
	if len(entries) != 2 {
		t.Fatalf("期望 2 条企业模型额度，得到 %d", len(entries))
	}
	glm := entries[0]
	if glm.Provider != "trae" || glm.Label != "glm-5.1" {
		t.Errorf("第一条应为 trae/glm-5.1（config_name），得到 %s/%s", glm.Provider, glm.Label)
	}
	if glm.UsedPercent == nil || *glm.UsedPercent != 25 {
		t.Errorf("GLM-5.1 已用应为 25%%，得到 %v", glm.UsedPercent)
	}
	if glm.Remaining != "75%" {
		t.Errorf("GLM-5.1 剩余应为 75%%，得到 %q", glm.Remaining)
	}
	if want := "已用 1.25万 / 5.00万 tokens（25%）"; glm.Detail != want {
		t.Errorf("Detail 应为 %q，得到 %q", want, glm.Detail)
	}
	if glm.ResetAtMS != 1795592000000 {
		t.Errorf("重置时间应为 1795592000000，得到 %d", glm.ResetAtMS)
	}
	kimi := entries[1]
	if kimi.UsedPercent == nil || *kimi.UsedPercent != 0 || kimi.Remaining != "100%" {
		t.Errorf("无用量模型应按 0%% 已用展示，得到 %v / %q", kimi.UsedPercent, kimi.Remaining)
	}
	if kimi.Label != "kimi-k3" {
		t.Errorf("第二条应展示 config_name（kimi-k3），得到 %q", kimi.Label)
	}
}

func TestParseTraeQuotaMemberUsageFallback(t *testing.T) {
	entries, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(traeQuotaJSON), []byte(traeMemberUsageJSON), true)
	if errParse != nil {
		t.Fatalf("ParseTraeQuota 失败: %v", errParse)
	}
	if len(entries) != 2 {
		t.Fatalf("停用/历史占位模型应被过滤，期望 2 条，得到 %d", len(entries))
	}
	// 成员明细跨用户汇总：10000 + 2500 = 12500，占 50000 的 25%。
	if entries[0].UsedPercent == nil || *entries[0].UsedPercent != 25 {
		t.Errorf("成员用量回退后 GLM-5.1 已用应为 25%%，得到 %v", entries[0].UsedPercent)
	}
}

func TestParseTraeQuotaWithoutUsage(t *testing.T) {
	entries, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(traeQuotaJSON), nil, true)
	if errParse != nil {
		t.Fatalf("ParseTraeQuota 失败: %v", errParse)
	}
	if len(entries) != 2 {
		t.Fatalf("期望 2 条企业模型额度，得到 %d", len(entries))
	}
	if entries[0].UsedPercent != nil {
		t.Errorf("用量未知时不应输出百分比，得到 %v", *entries[0].UsedPercent)
	}
	if entries[0].Remaining != "5.00万 tokens" {
		t.Errorf("用量未知时应展示周期限额，得到 %q", entries[0].Remaining)
	}
	if entries[0].Detail != "周期限额 · 已用量未知" {
		t.Errorf("Detail 应为周期限额提示，得到 %q", entries[0].Detail)
	}
}

func TestParseTraeQuotaErrors(t *testing.T) {
	if _, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(`{"code":0,"user_model_quota":{"custom_model_quota_list":[]}}`), nil, true); errParse == nil {
		t.Fatal("无企业模型额度时应返回错误")
	}
	if _, errParse := ParseTraeQuota([]byte(`{"code":1002,"message":"token expired"}`), []byte(traeQuotaJSON), nil, true); errParse == nil {
		t.Fatal("周期接口错误码应返回错误")
	}
	if _, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(`not-json`), nil, true); errParse == nil {
		t.Fatal("非法 JSON 应返回错误")
	}
}

// TestParseTraeQuotaShowAIModels 锁定 trae_show_ai_models 开关语义：
// 开启时保留 "AI/" 前缀模型，关闭时过滤，且用量仍按 config_name 正确匹配。
func TestParseTraeQuotaShowAIModels(t *testing.T) {
	shown, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(traeAIQuotaJSON), []byte(traeAIUsageJSON), true)
	if errParse != nil {
		t.Fatalf("开启开关时解析失败: %v", errParse)
	}
	if len(shown) != 3 {
		t.Fatalf("开启开关应返回 3 条模型，得到 %d", len(shown))
	}
	if shown[1].Label != "AI/GLM-5.3-Flash" {
		t.Errorf("第二条应为 AI/GLM-5.3-Flash，得到 %q", shown[1].Label)
	}
	if shown[1].UsedPercent == nil || *shown[1].UsedPercent != 50 {
		t.Errorf("AI/GLM-5.3-Flash 已用应为 50%%，得到 %v", shown[1].UsedPercent)
	}

	hidden, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(traeAIQuotaJSON), []byte(traeAIUsageJSON), false)
	if errParse != nil {
		t.Fatalf("关闭开关时解析失败: %v", errParse)
	}
	if len(hidden) != 1 || hidden[0].Label != "glm-5.1" {
		t.Fatalf("关闭开关应只保留非 AI/ 模型，得到 %+v", hidden)
	}
}

// TestParseTraeQuotaHideAIModelsAllFiltered 验证仅剩被隐藏模型时不报错，
// 返回空条目（区别于响应中本就没有在役模型的错误）。
func TestParseTraeQuotaHideAIModelsAllFiltered(t *testing.T) {
	quota := `{"code":0,"user_model_quota":{"has_user_quota":true,"custom_model_quota_list":[
		{"config_name":"AI/GLM-5.3-Flash","display_name":"11月AI/GLM-5.3-Flash","token_quota":8}
	]}}`
	entries, errParse := ParseTraeQuota([]byte(traeCoreJSON), []byte(quota), nil, false)
	if errParse != nil {
		t.Fatalf("全部模型被开关隐藏时不应报错: %v", errParse)
	}
	if len(entries) != 0 {
		t.Errorf("期望 0 条条目，得到 %+v", entries)
	}
}

// resetTraeCookieCacheForTest 清空会话 Cookie 缓存，让每个测试都从冷缓存
// 开始，支持 go test -count>1 在同进程内重复运行。
func resetTraeCookieCacheForTest() {
	traeCookieCache.mu.Lock()
	traeCookieCache.cookies = make(map[string]string)
	traeCookieCache.mu.Unlock()
}

func TestQueryTraeLoginAndQuota(t *testing.T) {
	resetTraeCookieCacheForTest()
	const base = "https://trae-login.example.com"
	var paths []string
	var usageBody string
	client := traeStubClient{base: base, onCall: func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
		paths = append(paths, path)
		switch path {
		case traeLoginPath:
			return []byte(`{"code":0}`), map[string][]string{
				"Set-Cookie": {"X-Cloudide-Tob-Session=session-token; Path=/; HttpOnly"},
			}, nil
		case traeCorePath:
			if got := headers["Cookie"][0]; got != "X-Cloudide-Tob-Session=session-token" {
				t.Errorf("额度请求应携带登录 Cookie，得到 %q", got)
			}
			if got := headers["Origin"][0]; got != base {
				t.Errorf("Origin 头不符: %q", got)
			}
			return []byte(traeCoreJSON), nil, nil
		case traeQuotaPath:
			return []byte(traeQuotaJSON), nil, nil
		case traeUsagePath:
			usageBody = string(body)
			return []byte(traeUsageJSON), nil, nil
		default:
			return nil, nil, fmt.Errorf("unexpected path %s", path)
		}
	}}
	entries, errQuery := QueryTrae(client, base+"/", "user@example.com", "secret", 5*time.Second, true)
	if errQuery != nil {
		t.Fatalf("QueryTrae 失败: %v", errQuery)
	}
	if len(entries) != 2 {
		t.Fatalf("期望 2 条额度，得到 %d", len(entries))
	}
	want := []string{traeLoginPath, traeCorePath, traeQuotaPath, traeUsagePath}
	if len(paths) != len(want) {
		t.Fatalf("请求次数不符: %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("第 %d 个请求应为 %s，得到 %s", i, want[i], paths[i])
		}
	}
	if !strings.Contains(usageBody, `"start_time":1793000000000`) || !strings.Contains(usageBody, `"end_time":1795592000000`) {
		t.Errorf("用量请求时间窗口不符: %s", usageBody)
	}
}

// TestQueryTraeConcurrentSharedLogin 锁定登录单飞：缓存冷启动时并发查询
// 只应发起一次登录，且全部复用同一条会话 Cookie。
func TestQueryTraeConcurrentSharedLogin(t *testing.T) {
	resetTraeCookieCacheForTest()
	const base = "https://trae-concurrent.example.com"
	var logins int32
	client := traeStubClient{base: base, onCall: func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
		switch path {
		case traeLoginPath:
			// 稍作延迟，确保并发调用都能撞上在途登录。
			time.Sleep(30 * time.Millisecond)
			atomic.AddInt32(&logins, 1)
			return []byte(`{"code":0}`), map[string][]string{
				"Set-Cookie": {"X-Cloudide-Tob-Session=concurrent-token; Path=/"},
			}, nil
		case traeCorePath:
			if got := headers["Cookie"][0]; got != "X-Cloudide-Tob-Session=concurrent-token" {
				t.Errorf("额度请求应携带登录 Cookie，得到 %q", got)
			}
			return []byte(traeCoreJSON), nil, nil
		case traeQuotaPath:
			return []byte(traeQuotaJSON), nil, nil
		case traeUsagePath:
			return []byte(traeUsageJSON), nil, nil
		default:
			return nil, nil, fmt.Errorf("unexpected path %s", path)
		}
	}}
	const concurrency = 8
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, errQuery := QueryTrae(client, base, "concurrent@example.com", "secret", 5*time.Second, true)
			if errQuery != nil {
				t.Errorf("并发查询失败: %v", errQuery)
				return
			}
			if len(entries) != 2 {
				t.Errorf("期望 2 条额度，得到 %d", len(entries))
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&logins); got != 1 {
		t.Errorf("并发查询应只登录 1 次（登录单飞），实际登录 %d 次", got)
	}
}

func TestQueryTraeReloginOnExpiredCookie(t *testing.T) {
	resetTraeCookieCacheForTest()
	const base = "https://trae-relogin.example.com"
	logins := 0
	client := traeStubClient{base: base, onCall: func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
		switch path {
		case traeLoginPath:
			logins++
			return []byte(`{"code":0}`), map[string][]string{
				"Set-Cookie": {fmt.Sprintf("X-Cloudide-Tob-Session=token-%d; Path=/", logins)},
			}, nil
		case traeCorePath:
			if logins < 2 {
				return []byte(`{"code":30010,"message":"session expired"}`), nil, nil
			}
			return []byte(traeCoreJSON), nil, nil
		case traeQuotaPath:
			return []byte(traeQuotaJSON), nil, nil
		case traeUsagePath:
			return []byte(traeUsageJSON), nil, nil
		default:
			return nil, nil, fmt.Errorf("unexpected path %s", path)
		}
	}}
	entries, errQuery := QueryTrae(client, base, "relogin@example.com", "secret", time.Second, true)
	if errQuery != nil {
		t.Fatalf("Cookie 失效后应自动重登，实际失败: %v", errQuery)
	}
	if logins != 2 {
		t.Errorf("应登录 2 次（首次 + 失效重登），得到 %d", logins)
	}
	if len(entries) != 2 {
		t.Errorf("重登后应返回 2 条额度，得到 %d", len(entries))
	}
}

func TestQueryTraeUsageFailureKeepsQuota(t *testing.T) {
	resetTraeCookieCacheForTest()
	const base = "https://trae-usage-fail.example.com"
	client := traeStubClient{base: base, onCall: func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
		switch path {
		case traeLoginPath:
			return []byte(`{"code":0}`), map[string][]string{"Set-Cookie": {"X-Cloudide-Tob-Session=token; Path=/"}}, nil
		case traeCorePath:
			return []byte(traeCoreJSON), nil, nil
		case traeQuotaPath:
			return []byte(traeQuotaJSON), nil, nil
		default:
			return nil, nil, &UpstreamError{StatusCode: 500, Message: "usage unavailable"}
		}
	}}
	entries, errQuery := QueryTrae(client, base, "usage-fail@example.com", "secret", time.Second, true)
	if errQuery != nil {
		t.Fatalf("用量失败不应影响额度查询: %v", errQuery)
	}
	if len(entries) != 2 || entries[0].UsedPercent != nil {
		t.Errorf("用量失败时应只展示周期限额，得到 %+v", entries)
	}
}

func TestQueryTraeMissingCredentials(t *testing.T) {
	if _, errQuery := QueryTrae(traeStubClient{}, "https://example.com", "", "secret", time.Second, true); errQuery == nil {
		t.Fatal("缺 trae_console_email 应返回错误")
	}
	if _, errQuery := QueryTrae(traeStubClient{}, "https://example.com", "user@example.com", "", time.Second, true); errQuery == nil {
		t.Fatal("缺 trae_console_password 应返回错误")
	}
}

func TestQueryTraeLoginWithoutSessionCookie(t *testing.T) {
	resetTraeCookieCacheForTest()
	const base = "https://trae-no-cookie.example.com"
	client := traeStubClient{base: base, onCall: func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
		return []byte(`{"code":0}`), nil, nil
	}}
	if _, errQuery := QueryTrae(client, base, "no-cookie@example.com", "secret", time.Second, true); errQuery == nil {
		t.Fatal("登录响应缺少会话 Cookie 应返回错误")
	}
}

func TestIsTraeAuthError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{traeEnvelopeError("x", 30010, ""), true},
		{traeEnvelopeError("x", 30011, ""), true},
		{traeEnvelopeError("x", 30017, ""), true},
		{traeEnvelopeError("x", 1002, ""), false},
		{&UpstreamError{StatusCode: 401}, true},
		{&UpstreamError{StatusCode: 403}, true},
		{&UpstreamError{StatusCode: 500}, false},
		{fmt.Errorf("network"), false},
	}
	for _, c := range cases {
		if got := isTraeAuthError(c.err); got != c.want {
			t.Errorf("isTraeAuthError(%v) = %v，期望 %v", c.err, got, c.want)
		}
	}
}

func TestFormatTokenCount(t *testing.T) {
	cases := map[uint64]string{
		999:       "999",
		12500:     "1.25万",
		250000000: "2.50亿",
	}
	for in, want := range cases {
		if got := formatTokenCount(in); got != want {
			t.Errorf("formatTokenCount(%d) = %q，期望 %q", in, got, want)
		}
	}
}

// traeStubClient 模拟控制台 POST 请求；base 用于从 URL 还原接口路径。
type traeStubClient struct {
	base   string
	onCall func(path string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error)
}

func (c traeStubClient) call(method, url string, headers map[string][]string, body []byte) ([]byte, map[string][]string, error) {
	if c.onCall == nil {
		return nil, nil, fmt.Errorf("unexpected %s %s", method, url)
	}
	if method != "POST" {
		return nil, nil, fmt.Errorf("unexpected method %s", method)
	}
	base := strings.TrimRight(c.base, "/")
	if base == "" {
		base = "https://console.enterprise.trae.cn"
	}
	return c.onCall(strings.TrimPrefix(url, base), headers, body)
}

func (c traeStubClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	body, _, errCall := c.call("POST", url, headers, nil)
	return body, errCall
}

func (c traeStubClient) DoHTTPRequest(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, error) {
	response, _, errCall := c.call(method, url, headers, body)
	return response, errCall
}

func (c traeStubClient) DoHTTPWithHeaders(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, map[string][]string, error) {
	return c.call(method, url, headers, body)
}
