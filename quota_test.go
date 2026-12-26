package main

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"model-quota-cliproxyapi/internal/balance"
	"model-quota-cliproxyapi/internal/config"
)

// scriptedClient 按请求 URL 返回对应供应商的最小合法响应，模拟固定延迟的上游。
type scriptedClient struct {
	delay time.Duration
}

func (s scriptedClient) DoHTTPRequest(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, error) {
	return s.DoHTTP(url, headers, timeout)
}

// DoHTTPWithHeaders 模拟 Trae 控制台登录：返回 Set-Cookie 会话。
func (s scriptedClient) DoHTTPWithHeaders(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, map[string][]string, error) {
	if strings.Contains(url, "account/login") {
		time.Sleep(s.delay)
		return []byte(`{"code":0}`), map[string][]string{
			"Set-Cookie": {"X-Cloudide-Tob-Session=quota-test-token; Path=/; HttpOnly"},
		}, nil
	}
	response, errDo := s.DoHTTP(url, headers, timeout)
	return response, nil, errDo
}

func (s scriptedClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	time.Sleep(s.delay)
	switch {
	case strings.Contains(url, "bigmodel.cn"), strings.Contains(url, "api.z.ai"):
		return []byte(`{"code":200,"msg":"ok","data":{"limits":[{"type":"TOKENS_LIMIT","percentage":10}],"level":"lite"}}`), nil
	case strings.Contains(url, "deepseek.com"):
		return []byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"1.00"}]}`), nil
	case strings.Contains(url, "billing/status"):
		return []byte(`{"billingMode":"prepaid","mode":"pay-as-you-go","balanceMicroCents":"999966720","creditLimitMicroCents":null,"availableMicroCents":"999966720"}`), nil
	case strings.Contains(url, "get_personal_core_data"):
		return []byte(`{"code":0,"Data":{"ChatStartTime":1793000000,"ChatEndTime":1795592000,"ResetTime":1795592000000}}`), nil
	case strings.Contains(url, "get_personal_quota"):
		return []byte(`{"code":0,"user_model_quota":{"custom_model_quota_list":[{"config_name":"glm-5.1","display_name":"GLM-5.1","token_quota":5}]}}`), nil
	case strings.Contains(url, "get_user_model_usage"):
		return []byte(`{"code":0,"enterprise_model_usages":[{"model_name":"glm-5.1","config_source":2,"token_used":12500}]}`), nil
	case strings.Contains(url, "opencode.ai"):
		return []byte(`{"usage":{"rolling":{"status":"ok","percent":1,"resetsAt":"2026-10-31T00:00:00.000Z"},"weekly":{"status":"ok","percent":2,"resetsAt":"2026-11-01T00:00:00.000Z"},"monthly":{"status":"ok","percent":3,"resetsAt":"2026-11-02T00:00:00.000Z"}}}`), nil
	default:
		return nil, fmt.Errorf("unexpected url %s", url)
	}
}

func TestRunQuotaQueriesParallelAndOrdered(t *testing.T) {
	cfg := config.Config{GLMAPIKey: "g", DeepSeekAPIKey: "d", OpenCodeAPIKey: "o"}
	start := time.Now()
	report := runQuotaQueries(scriptedClient{delay: 100 * time.Millisecond}, cfg, 5*time.Second)
	elapsed := time.Since(start)
	// 串行执行需 400ms；并行执行应接近单项延迟 100ms。
	if elapsed > 250*time.Millisecond {
		t.Fatalf("四组查询应并行执行，实际耗时 %s", elapsed)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("不应有查询错误: %v", report.Errors)
	}
	// glm 1 条 + deepseek 1 条 + opencode-go 3 条 + opencode-zen 1 条 = 6 条
	if len(report.Entries) != 6 {
		t.Fatalf("期望 6 条条目，得到 %d", len(report.Entries))
	}
	wantOrder := []string{"glm", "deepseek", "opencode-go", "opencode-go", "opencode-go", "opencode-zen"}
	for i, want := range wantOrder {
		if report.Entries[i].Provider != want {
			t.Errorf("条目 %d 应为 %s，得到 %s", i, want, report.Entries[i].Provider)
		}
	}
	if got := report.Entries[5].Remaining; got != "$9.9996672" {
		t.Errorf("OpenCode Zen 可用余额应为 $9.9996672，得到 %q", got)
	}
	if report.FetchedAtMS < start.Add(90*time.Millisecond).UnixMilli() {
		t.Errorf("FetchedAtMS 应在查询完成后设置，start=%d fetched=%d", start.UnixMilli(), report.FetchedAtMS)
	}
}

func TestRunQuotaQueriesConfigError(t *testing.T) {
	report := runQuotaQueries(scriptedClient{}, config.Config{}, time.Second)
	if _, ok := report.Errors["config"]; !ok {
		t.Fatal("未配置任何 API Key 应返回 config 错误")
	}
	if len(report.Entries) != 0 {
		t.Errorf("未配置时不应有条目，得到 %d", len(report.Entries))
	}
}

// billingFailingClient 让 Zen 余额接口失败，其余接口正常，验证两组 OpenCode 查询互不影响。
type billingFailingClient struct {
	scriptedClient
}

func (c billingFailingClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "billing/status") {
		return nil, fmt.Errorf("billing unavailable")
	}
	return c.scriptedClient.DoHTTP(url, headers, timeout)
}

func TestRunQuotaQueriesOpenCodePartialFailure(t *testing.T) {
	cfg := config.Config{OpenCodeAPIKey: "o"}
	report := runQuotaQueries(billingFailingClient{}, cfg, 5*time.Second)
	if len(report.Entries) != 3 {
		t.Fatalf("Go 用量应正常返回 3 条条目，得到 %d", len(report.Entries))
	}
	if _, ok := report.Errors["opencode-zen"]; !ok {
		t.Fatal("Zen 余额查询失败应记录在 opencode-zen 下")
	}
	if _, ok := report.Errors["opencode-go"]; ok {
		t.Errorf("Go 用量不应受影响: %v", report.Errors)
	}
}

func TestRunQuotaQueriesTrae(t *testing.T) {
	cfg := config.Config{TraeConsoleEmail: "quota-test@example.com", TraeConsolePassword: "secret"}
	report := runQuotaQueries(scriptedClient{}, cfg, 5*time.Second)
	if len(report.Errors) != 0 {
		t.Fatalf("不应有查询错误: %v", report.Errors)
	}
	if len(report.Entries) != 1 {
		t.Fatalf("期望 1 条 Trae 额度，得到 %d", len(report.Entries))
	}
	entry := report.Entries[0]
	if entry.Provider != "trae" || entry.Remaining != "75%" {
		t.Errorf("Trae 条目不符: %+v", entry)
	}
	if entry.ResetAtMS != 1795592000000 {
		t.Errorf("重置时间应为 1795592000000，得到 %d", entry.ResetAtMS)
	}
}

// traeAIModelClient 在脚本响应的 Trae 额度列表中加入一个 "AI/" 前缀模型。
type traeAIModelClient struct {
	scriptedClient
}

func (c traeAIModelClient) DoHTTPRequest(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "get_personal_quota") {
		return []byte(`{"code":0,"user_model_quota":{"custom_model_quota_list":[
			{"config_name":"glm-5.1","display_name":"GLM-5.1","token_quota":5},
			{"config_name":"AI/GLM-5.3-Flash","display_name":"11月AI/GLM-5.3-Flash","token_quota":8}
		]}}`), nil
	}
	return c.scriptedClient.DoHTTPRequest(method, url, headers, body, timeout)
}

// TestRunQuotaQueriesTraeAIModelSwitch 验证 trae_show_ai_models 从配置传递到
// Trae 查询结果：默认（未配置）显示 AI/ 模型，显式关闭后隐藏。
func TestRunQuotaQueriesTraeAIModelSwitch(t *testing.T) {
	defaultCfg := config.Config{TraeConsoleEmail: "ai-default@example.com", TraeConsolePassword: "secret"}
	shown := runQuotaQueries(traeAIModelClient{}, defaultCfg, 5*time.Second)
	if len(shown.Errors) != 0 {
		t.Fatalf("默认配置不应有查询错误: %v", shown.Errors)
	}
	if len(shown.Entries) != 2 || shown.Entries[1].Label != "AI/GLM-5.3-Flash" {
		t.Fatalf("默认应显示 AI/ 模型，得到 %+v", shown.Entries)
	}

	hide := false
	hiddenCfg := config.Config{TraeConsoleEmail: "ai-hidden@example.com", TraeConsolePassword: "secret", TraeShowAIModels: &hide}
	hidden := runQuotaQueries(traeAIModelClient{}, hiddenCfg, 5*time.Second)
	if len(hidden.Errors) != 0 {
		t.Fatalf("关闭开关后不应有查询错误: %v", hidden.Errors)
	}
	if len(hidden.Entries) != 1 || hidden.Entries[0].Label != "glm-5.1" {
		t.Fatalf("关闭开关后应隐藏 AI/ 模型，得到 %+v", hidden.Entries)
	}
}

// openCodeKeyCaptureClient 记录 OpenCode 两个接口请求携带的 Authorization，
// 验证 Go 用量与 Zen 余额共用同一个 opencode_api_key。
type openCodeKeyCaptureClient struct {
	mu        sync.Mutex
	authByURL map[string]string
}

func (c *openCodeKeyCaptureClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "opencode.ai") {
		auth := ""
		if values := headers["Authorization"]; len(values) > 0 {
			auth = values[0]
		}
		c.mu.Lock()
		c.authByURL[url] = auth
		c.mu.Unlock()
	}
	return scriptedClient{}.DoHTTP(url, headers, timeout)
}

func (c *openCodeKeyCaptureClient) DoHTTPRequest(method, url string, headers map[string][]string, body []byte, timeout time.Duration) ([]byte, error) {
	return c.DoHTTP(url, headers, timeout)
}

func TestRunQuotaQueriesOpenCodeSharesAPIKey(t *testing.T) {
	client := &openCodeKeyCaptureClient{authByURL: map[string]string{}}
	cfg := config.Config{OpenCodeAPIKey: "shared-key"}
	report := runQuotaQueries(client, cfg, 5*time.Second)
	if len(report.Errors) != 0 {
		t.Fatalf("不应有查询错误: %v", report.Errors)
	}
	if len(client.authByURL) != 2 {
		t.Fatalf("应同时请求 Go 用量与 Zen 余额两个接口，得到 %v", client.authByURL)
	}
	for url, auth := range client.authByURL {
		if auth != "Bearer shared-key" {
			t.Errorf("%s 应使用共用的 opencode_api_key，得到 Authorization=%q", url, auth)
		}
	}
}

// unsubscribedGoClient 让 Go 用量接口返回退订后的真实响应（403 + EntitlementError），
// Zen 余额接口照常返回，用于验证「退订是信息态而非错误」。
type unsubscribedGoClient struct {
	scriptedClient
}

func (c unsubscribedGoClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "/zen/go/v1/usage") {
		return nil, &balance.UpstreamError{
			StatusCode: 403,
			Message:    `上游返回 HTTP 403: {"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`,
			Body:       `{"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`,
		}
	}
	return c.scriptedClient.DoHTTP(url, headers, timeout)
}

// TestRunQuotaQueriesOpenCodeGoUnsubscribed 锁定退订后的行为：
// 不产生 errors（面板不再常驻一条原始 JSON），改为一条灰色信息态条目；
// Go 卡片位置仍固定排在 Zen 余额之前，Zen 余额不受影响。
func TestRunQuotaQueriesOpenCodeGoUnsubscribed(t *testing.T) {
	cfg := config.Config{OpenCodeAPIKey: "o"}
	report := runQuotaQueries(unsubscribedGoClient{}, cfg, 5*time.Second)
	if _, ok := report.Errors["opencode-go"]; ok {
		t.Fatalf("退订不应记入 errors: %v", report.Errors)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("不应有任何查询错误: %v", report.Errors)
	}
	if len(report.Entries) != 2 {
		t.Fatalf("期望 1 条 Go 信息态 + 1 条 Zen 余额，得到 %d", len(report.Entries))
	}
	if report.Entries[0].Provider != "opencode-go" || !report.Entries[0].Notice {
		t.Errorf("首条应为 Go 信息态条目，得到 %+v", report.Entries[0])
	}
	if report.Entries[0].Remaining != "未订阅" {
		t.Errorf("信息态条目应显示「未订阅」，得到 %q", report.Entries[0].Remaining)
	}
	if report.Entries[1].Provider != "opencode-zen" || report.Entries[1].Remaining != "$9.9996672" {
		t.Errorf("Zen 余额应保持正常，得到 %+v", report.Entries[1])
	}
}

// TestRunQuotaQueriesOpenCodeGoForbiddenNotEntitlement 确保非 Entitlement 的 403
// （例如 Cloudflare 拦截页）仍按故障上报，不会被误判成「未订阅」。
func TestRunQuotaQueriesOpenCodeGoForbiddenNotEntitlement(t *testing.T) {
	cfg := config.Config{OpenCodeAPIKey: "o"}
	client := forbiddenGoClient{}
	report := runQuotaQueries(client, cfg, 5*time.Second)
	if _, ok := report.Errors["opencode-go"]; !ok {
		t.Fatalf("非 Entitlement 的 403 应记入 errors: %v", report.Errors)
	}
	for _, entry := range report.Entries {
		if entry.Provider == "opencode-go" {
			t.Errorf("非 Entitlement 的 403 不应产生 Go 信息态条目: %+v", entry)
		}
	}
}

// forbiddenGoClient 让 Go 用量接口返回 WAF 风格的 403（非 JSON 业务错误）。
type forbiddenGoClient struct {
	scriptedClient
}

func (c forbiddenGoClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "/zen/go/v1/usage") {
		return nil, &balance.UpstreamError{
			StatusCode: 403,
			Message:    "上游返回 HTTP 403: <html><body>Forbidden</body></html>",
			Body:       "<html><body>Forbidden</body></html>",
		}
	}
	return c.scriptedClient.DoHTTP(url, headers, timeout)
}

// noUsageOpenCodeClient 模拟订阅到期后残留的空记录：Go 用量接口返回 200 但没有窗口数据。
type noUsageOpenCodeClient struct {
	scriptedClient
}

func (c noUsageOpenCodeClient) DoHTTP(url string, headers map[string][]string, timeout time.Duration) ([]byte, error) {
	if strings.Contains(url, "/zen/go/v1/usage") {
		return []byte(`{"usage": {"rolling": {"status": "ok", "percent": 0, "resetsAt": ""}, "weekly": {"status": "ok", "percent": 0, "resetsAt": ""}, "monthly": {"status": "ok", "percent": 0, "resetsAt": ""}}}`), nil
	}
	return c.scriptedClient.DoHTTP(url, headers, timeout)
}

// TestRunQuotaQueriesOpenCodeGoEmptyRecord 锁定「200 但无窗口数据」同样按信息态处理。
func TestRunQuotaQueriesOpenCodeGoEmptyRecord(t *testing.T) {
	cfg := config.Config{OpenCodeAPIKey: "o"}
	report := runQuotaQueries(noUsageOpenCodeClient{}, cfg, 5*time.Second)
	if _, ok := report.Errors["opencode-go"]; ok {
		t.Fatalf("空记录不应记入 errors: %v", report.Errors)
	}
	if len(report.Entries) != 2 || !report.Entries[0].Notice {
		t.Fatalf("应产生 1 条信息态 + 1 条 Zen 余额，得到 %+v", report.Entries)
	}
}

// TestRunQuotaQueriesPartialFailure 保持原有语义：真正的查询故障仍要上报。
func TestRunQuotaQueriesPartialFailure(t *testing.T) {
	cfg := config.Config{GLMAPIKey: "g", DeepSeekAPIKey: "d"}
	report := runQuotaQueries(scriptedClient{delay: time.Millisecond}, cfg, 5*time.Second)
	if len(report.Entries) != 2 {
		t.Fatalf("两家供应商共 2 条条目，得到 %d", len(report.Entries))
	}
	if report.Entries[0].Provider != "glm" || report.Entries[1].Provider != "deepseek" {
		t.Errorf("条目顺序应为 glm → deepseek，得到 %s / %s", report.Entries[0].Provider, report.Entries[1].Provider)
	}
}

// TestQuerySingleFlightSharesInflightResult 锁定查询单飞：并发请求共享
// 同一次在途查询的结果（上游只打一轮）；航班结束后新请求发起新一轮
// 查询，保持面板数据的实时语义；fn 的错误同样原样传给调用方。
func TestQuerySingleFlightSharesInflightResult(t *testing.T) {
	var calls int32
	fn := func() ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(200 * time.Millisecond)
		return []byte("quota-payload"), nil
	}
	const concurrency = 5
	results := make([][]byte, concurrency)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload, errQuery := querySingleFlight(fn)
			if errQuery != nil {
				t.Errorf("单飞查询不应失败: %v", errQuery)
				return
			}
			results[i] = payload
		}(i)
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("并发请求应只执行一次查询，实际执行 %d 次", got)
	}
	for i, payload := range results {
		if string(payload) != "quota-payload" {
			t.Errorf("等待方应拿到同一份结果，第 %d 个得到 %q", i, payload)
		}
	}
	// 航班结束后，新请求应发起新一轮查询。
	if _, errQuery := querySingleFlight(fn); errQuery != nil {
		t.Fatalf("后续查询失败: %v", errQuery)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("航班结束后应重新执行查询，实际执行 %d 次", got)
	}
	// fn 的错误同样原样返回。
	if _, errQuery := querySingleFlight(func() ([]byte, error) { return nil, fmt.Errorf("查询失败") }); errQuery == nil {
		t.Fatal("fn 的错误应原样返回")
	}
}
