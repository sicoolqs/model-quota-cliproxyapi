package balance

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Trae 企业控制台的登录与额度接口。登录换取会话 Cookie 后，额度接口均使用
// Cookie 鉴权（POST + JSON）。
const (
	traeLoginPath = "/trae/gtm/tob/api/v1/account/login"
	traeCorePath  = "/trae/gtm/tob/api/v1/config/get_personal_core_data"
	traeQuotaPath = "/trae/gtm/tob/api/v1/config/get_personal_quota"
	traeUsagePath = "/trae/gtm/tob/api/v1/config/get_user_model_usage"
	// traeQuotaUnitTokens 是控制台 token_quota 的换算单位（1 = 10,000 tokens）。
	traeQuotaUnitTokens = uint64(10000)
	// traeMinActiveQuotaUnits 是在役模型的最小额度单位。控制台用 1 个单位
	// 作为停用/历史轮换模型的占位值，实际配置了额度的模型都大于 1。
	traeMinActiveQuotaUnits = traeCount(2)
	// traeAIModelPrefix 是 Trae 控制台平台预置别名模型的前缀（如 "AI/GLM-5.3-Flash"）。
	// 是否在额度卡片中展示这类模型由配置 trae_show_ai_models 控制。
	traeAIModelPrefix = "AI/"
)

// traeCookieCache 缓存各控制台账号的会话 Cookie（仅进程内存），
// 键为 base URL + 邮箱，Cookie 失效时由重登流程刷新。
var traeCookieCache = struct {
	mu      sync.Mutex
	cookies map[string]string
}{cookies: make(map[string]string)}

// traeLoginGates 为每个会话键提供登录互斥（string → *sync.Mutex）。
// 并发查询在缓存缺失时串行化登录并共享同一次登录结果，对齐
// trae-cliproxyapi ensureConsoleCookie 的单飞语义，避免重复登录请求。
// 条目与 Cookie 缓存同生命周期（键空间来自插件配置，实际有界）。
var traeLoginGates sync.Map

func traeSessionKey(base, email string) string {
	return base + "\x00" + strings.ToLower(strings.TrimSpace(email))
}

func cachedTraeCookie(key string) string {
	traeCookieCache.mu.Lock()
	defer traeCookieCache.mu.Unlock()
	return traeCookieCache.cookies[key]
}

func storeTraeCookie(key, cookie string) {
	traeCookieCache.mu.Lock()
	defer traeCookieCache.mu.Unlock()
	traeCookieCache.cookies[key] = cookie
}

func clearTraeCookie(key string) {
	traeCookieCache.mu.Lock()
	defer traeCookieCache.mu.Unlock()
	delete(traeCookieCache.cookies, key)
}

// QueryTrae 登录 Trae 企业控制台并查询当前周期的企业模型额度。
// 会话 Cookie 缓存在进程内，登录经单飞去重（并发查询共享同一次登录）；
// 接口返回鉴权错误时自动重新登录并重试一次。
// showAIModels 控制是否保留名称以 "AI/" 开头的模型。
func QueryTrae(client HostClient, baseURL, email, password string, timeout time.Duration, showAIModels bool) ([]Entry, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return nil, fmt.Errorf("未配置 trae_console_email / trae_console_password")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	key := traeSessionKey(base, email)
	for attempt := 0; attempt < 2; attempt++ {
		cookie, errEnsure := ensureTraeCookie(client, base, email, password, timeout)
		if errEnsure != nil {
			return nil, errEnsure
		}
		entries, errQuery := queryTraeOnce(client, base, cookie, timeout, showAIModels)
		if errQuery == nil {
			return entries, nil
		}
		if attempt == 0 && isTraeAuthError(errQuery) {
			clearTraeCookie(key)
			continue
		}
		return nil, errQuery
	}
	return nil, fmt.Errorf("Trae 会话认证失败")
}

// ensureTraeCookie 返回该键可用的会话 Cookie：命中缓存直接复用；
// 缓存缺失时在登录互斥保护下登录一次并写入缓存。等待锁期间若已有
// 并发调用完成登录（或鉴权失败后的重登刷新），直接复用其结果。
func ensureTraeCookie(client HostClient, base, email, password string, timeout time.Duration) (string, error) {
	key := traeSessionKey(base, email)
	if cookie := cachedTraeCookie(key); cookie != "" {
		return cookie, nil
	}
	gate, _ := traeLoginGates.LoadOrStore(key, &sync.Mutex{})
	loginMu := gate.(*sync.Mutex)
	loginMu.Lock()
	defer loginMu.Unlock()
	if cookie := cachedTraeCookie(key); cookie != "" {
		return cookie, nil
	}
	cookie, errLogin := traeLogin(client, base, email, password, timeout)
	if errLogin != nil {
		return "", errLogin
	}
	storeTraeCookie(key, cookie)
	return cookie, nil
}

// queryTraeOnce 使用已登录的 Cookie 查询周期、额度与当前周期用量。
func queryTraeOnce(client HostClient, base, cookie string, timeout time.Duration, showAIModels bool) ([]Entry, error) {
	coreBody, errCore := traePost(client, base, cookie, traeCorePath, []byte(`{}`), timeout)
	if errCore != nil {
		return nil, fmt.Errorf("Trae 周期信息查询失败: %w", errCore)
	}
	var core TraeCoreResponse
	if errUnmarshal := json.Unmarshal(coreBody, &core); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 Trae 周期信息失败: %w", errUnmarshal)
	}
	if core.Code != 0 {
		return nil, traeEnvelopeError("周期信息", core.Code, core.Message)
	}

	quotaBody, errQuota := traePost(client, base, cookie, traeQuotaPath, []byte(`{}`), timeout)
	if errQuota != nil {
		return nil, fmt.Errorf("Trae 额度查询失败: %w", errQuota)
	}

	var usageBody []byte
	start, end := normalizeResetMS(core.Data.ChatStartTime), normalizeResetMS(core.Data.ChatEndTime)
	if start > 0 && end > start {
		payload, _ := json.Marshal(map[string]int64{"start_time": start, "end_time": end})
		body, errUsage := traePost(client, base, cookie, traeUsagePath, payload, timeout)
		if errUsage != nil {
			// 会话失效需要上层重登；其他失败退化为只展示周期限额。
			if isTraeAuthError(errUsage) {
				return nil, errUsage
			}
		} else {
			var usage TraeUsageResponse
			if errUnmarshal := json.Unmarshal(body, &usage); errUnmarshal == nil && usage.Code != 0 {
				apiErr := traeEnvelopeError("用量", usage.Code, usage.Message)
				if isTraeAuthError(apiErr) {
					return nil, apiErr
				}
			} else if errUnmarshal == nil {
				usageBody = body
			}
		}
	}
	return ParseTraeQuota(coreBody, quotaBody, usageBody, showAIModels)
}

// traeLogin 用邮箱/密码登录控制台，返回 X-Cloudide-Tob-Session Cookie。
func traeLogin(client HostClient, base, email, password string, timeout time.Duration) (string, error) {
	headerClient, ok := client.(ResponseHeaderClient)
	if !ok {
		return "", fmt.Errorf("宿主客户端不支持读取响应头，无法登录 Trae 控制台")
	}
	payload, _ := json.Marshal(struct {
		Email    string `json:"Email"`
		Password string `json:"Password"`
	}{Email: email, Password: password})
	body, responseHeaders, errDo := headerClient.DoHTTPWithHeaders("POST", base+traeLoginPath, traeBaseHeaders(base), payload, timeout)
	if errDo != nil {
		return "", fmt.Errorf("Trae 控制台登录失败: %w", errDo)
	}
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if errUnmarshal := json.Unmarshal(body, &envelope); errUnmarshal != nil {
		return "", fmt.Errorf("Trae 控制台登录响应不是 JSON")
	}
	if envelope.Code != 0 {
		return "", traeEnvelopeError("登录", envelope.Code, envelope.Message)
	}
	cookie := traeSessionCookie(responseHeaders)
	if cookie == "" {
		return "", fmt.Errorf("Trae 控制台登录响应未返回 X-Cloudide-Tob-Session")
	}
	return cookie, nil
}

// traeSessionCookie 从响应头中提取控制台会话 Cookie（不含其他 Cookie）。
func traeSessionCookie(headers map[string][]string) string {
	const prefix = "X-Cloudide-Tob-Session="
	for key, values := range headers {
		if !strings.EqualFold(key, "Set-Cookie") {
			continue
		}
		for _, raw := range values {
			pair := strings.TrimSpace(strings.SplitN(raw, ";", 2)[0])
			if strings.HasPrefix(pair, prefix) && len(pair) > len(prefix) {
				return pair
			}
		}
	}
	return ""
}

// traeBaseHeaders 返回控制台接口的通用请求头（不含 Cookie）。
func traeBaseHeaders(base string) map[string][]string {
	return map[string][]string{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
		"Origin":       {base},
		"Referer":      {base + "/"},
	}
}

// traePost 发送一次控制台 POST 请求（Cookie 鉴权）并检查 HTTP 状态。
func traePost(client HostClient, base, cookie, path string, body []byte, timeout time.Duration) ([]byte, error) {
	headers := traeBaseHeaders(base)
	headers["Cookie"] = []string{cookie}
	return client.DoHTTPRequest("POST", base+path, headers, body, timeout)
}

// ParseTraeQuota 把周期、额度与用量响应解析为每个企业模型的额度条目。
// usageBody 为空或解析失败时只输出周期限额，不输出已用比例。
// showAIModels 为 false 时跳过名称以 "AI/" 开头的模型；若因此过滤掉全部
// 在役模型，返回空条目且不报错（由调用方决定是否展示空卡片）。
func ParseTraeQuota(coreBody, quotaBody, usageBody []byte, showAIModels bool) ([]Entry, error) {
	var core TraeCoreResponse
	if errUnmarshal := json.Unmarshal(coreBody, &core); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 Trae 周期信息失败: %w", errUnmarshal)
	}
	if core.Code != 0 {
		return nil, traeEnvelopeError("周期信息", core.Code, core.Message)
	}
	var quota TraeQuotaResponse
	if errUnmarshal := json.Unmarshal(quotaBody, &quota); errUnmarshal != nil {
		return nil, fmt.Errorf("解析 Trae 额度失败: %w", errUnmarshal)
	}
	if quota.Code != 0 {
		return nil, traeEnvelopeError("额度", quota.Code, quota.Message)
	}

	usedByModel, usageKnown := traeUsageByName(usageBody)
	resetAtMS := normalizeResetMS(core.Data.ResetTime)
	if resetAtMS == 0 {
		resetAtMS = normalizeResetMS(core.Data.ChatEndTime)
	}

	activeModels := 0
	entries := make([]Entry, 0, len(quota.UserModelQuota.CustomModelQuotaList))
	for _, model := range quota.UserModelQuota.CustomModelQuotaList {
		rawLimit := traeModelLimit(model)
		// 控制台对停用/历史轮换模型返回 1 个单位（10,000 tokens）的占位额度；
		// 仅保留配置了实际额度的在役模型，与 trae-cliproxyapi 的已发布模型集合一致。
		if rawLimit < traeMinActiveQuotaUnits {
			continue
		}
		limit := uint64(rawLimit) * traeQuotaUnitTokens
		// 控制台 display_name 会带“11月”等轮换前缀；卡片统一展示 config_name，
		// 与 trae-cliproxyapi 的已发布模型名保持一致。
		name := strings.TrimSpace(model.ConfigName)
		label := name
		if label == "" {
			label = strings.TrimSpace(model.DisplayName)
		}
		if label == "" || label == "-" {
			continue
		}
		activeModels++
		if !showAIModels && strings.HasPrefix(label, traeAIModelPrefix) {
			continue
		}
		entry := Entry{
			Provider:  "trae",
			Label:     label,
			ResetAtMS: resetAtMS,
		}
		if usageKnown {
			used := usedByModel[name]
			if used == 0 {
				used = usedByModel[label]
			}
			percent := traeUsedPercent(used, limit)
			entry.UsedPercent = &percent
			entry.Remaining = percentRemaining(percent)
			entry.Detail = fmt.Sprintf("已用 %s / %s tokens（%s%%）", formatTokenCount(used), formatTokenCount(limit), trimFloat(percent))
		} else {
			entry.Remaining = formatTokenCount(limit) + " tokens"
			entry.Detail = "周期限额 · 已用量未知"
		}
		entries = append(entries, entry)
	}
	if activeModels == 0 {
		return nil, fmt.Errorf("Trae 响应中没有企业模型额度")
	}
	return entries, nil
}

// traeUsageByName 汇总当前周期各模型的已用量。第二个返回值表示用量数据是否可用。
func traeUsageByName(body []byte) (map[string]uint64, bool) {
	if len(body) == 0 {
		return nil, false
	}
	var usage TraeUsageResponse
	if errUnmarshal := json.Unmarshal(body, &usage); errUnmarshal != nil || usage.Code != 0 {
		return nil, false
	}
	var models []TraeModelUsage
	if len(usage.EnterpriseModelUsages) > 0 {
		models = usage.EnterpriseModelUsages
	} else {
		// 成员账号的企业用量只在 user_usage_list[].model_usage_detail_list 中返回。
		for _, user := range usage.UserUsageList {
			models = append(models, user.Models...)
		}
	}
	models = selectTraeEnterpriseModels(models)
	byName := make(map[string]uint64, len(models)*3)
	for _, model := range models {
		used := traeModelUsed(model)
		seen := make(map[string]struct{}, 3)
		for _, name := range []string{model.ModelName, model.ConfigName, model.DisplayName} {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			byName[name] += used
		}
	}
	return byName, true
}

// traeModelUsed 按可用字段依次回退读取模型已用 token。
func traeModelUsed(model TraeModelUsage) uint64 {
	for _, used := range []traeCount{
		model.TokenUsed,
		model.TotalTokens,
		model.InputTokenUsed + model.OutputTokenUsed,
		model.InputTokenUsage + model.OutputTokenUsage,
	} {
		if used != 0 {
			return uint64(used)
		}
	}
	return 0
}

// selectTraeEnterpriseModels 在接口返回 config_source 时只保留企业自定义模型。
func selectTraeEnterpriseModels(models []TraeModelUsage) []TraeModelUsage {
	hasSource := false
	for _, model := range models {
		if model.ConfigSource != 0 {
			hasSource = true
			break
		}
	}
	if !hasSource {
		return models
	}
	out := make([]TraeModelUsage, 0, len(models))
	for _, model := range models {
		if model.ConfigSource == 2 {
			out = append(out, model)
		}
	}
	return out
}

// traeModelLimit 按控制台优先级选择模型额度（原始单位：10,000 tokens）。
func traeModelLimit(model TraeModelQuota) traeCount {
	for _, limit := range []traeCount{model.TokenQuota, model.PerUserTokenQuota, model.TotalTokenQuota} {
		if limit != 0 {
			return limit
		}
	}
	return 0
}

// traeUsedPercent 计算已用百分比（保留两位小数，限定在 0-100）。
func traeUsedPercent(used, limit uint64) float64 {
	if limit == 0 {
		return 0
	}
	percent := math.Round(float64(used)*10000/float64(limit)) / 100
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

// formatTokenCount 以万/亿为单位格式化 token 数，便于卡片展示。
func formatTokenCount(value uint64) string {
	switch {
	case value >= 100_000_000:
		return fmt.Sprintf("%.2f亿", float64(value)/100_000_000)
	case value >= 10_000:
		return fmt.Sprintf("%.2f万", float64(value)/10_000)
	default:
		return fmt.Sprintf("%d", value)
	}
}

// traeAPIError 是控制台业务错误（HTTP 200 + 非 0 code）。
type traeAPIError struct {
	Label   string
	Code    int
	Message string
}

func (e *traeAPIError) Error() string {
	message := strings.TrimSpace(e.Message)
	if message == "" {
		return fmt.Sprintf("Trae %s接口返回错误 %d", e.Label, e.Code)
	}
	return fmt.Sprintf("Trae %s接口返回错误 %d: %s", e.Label, e.Code, truncateRunes(message, 200))
}

// traeEnvelopeError 把控制台业务错误码转换为错误信息。
func traeEnvelopeError(label string, code int, message string) error {
	return &traeAPIError{Label: label, Code: code, Message: message}
}

// isTraeAuthError 判断错误是否属于会话失效（HTTP 401/403 或控制台鉴权码）。
func isTraeAuthError(err error) bool {
	var apiErr *traeAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 30010, 30011, 30017, 401, 403:
			return true
		}
	}
	var upstream *UpstreamError
	if errors.As(err, &upstream) {
		return upstream.StatusCode == 401 || upstream.StatusCode == 403
	}
	return false
}

// truncateRunes 截断过长文本用于错误消息。
func truncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}
