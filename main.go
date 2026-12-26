// model-quota-cliproxyapi 是 CLIProxyAPI 的原生动态库插件：
// 实时查询智谱 GLM Coding Plan 用量、DeepSeek 账户余额、OpenCode（Go 套餐用量
// 与 Zen 账户余额）与 Trae 企业模型额度，并通过插件自带 Management API 资源页面
// 展示。请求统一经 host.http.do 宿主回调发出。
package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);

static const cliproxy_host_api* stored_host;

static void store_host_api(const cliproxy_host_api* host) {
	stored_host = host;
}

static int call_host_api(const char* method, const uint8_t* request, size_t request_len, cliproxy_buffer* response) {
	if (stored_host == NULL || stored_host->call == NULL) {
		return 1;
	}
	return stored_host->call(stored_host->host_ctx, method, request, request_len, response);
}

static void free_host_buffer(void* ptr, size_t len) {
	if (stored_host != NULL && stored_host->free_buffer != NULL && ptr != NULL) {
		stored_host->free_buffer(ptr, len);
	}
}
*/
import "C"

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"model-quota-cliproxyapi/internal/balance"
	"model-quota-cliproxyapi/internal/config"
	"model-quota-cliproxyapi/internal/logo"
)

//go:embed resources/index.html
var resourceFS embed.FS

const (
	pluginID      = "model-quota-cliproxyapi"
	pluginVersion = "0.6.9"
	// panelPath 作为静态资源路由注册 (/v0/resource/plugins/model-quota-cliproxyapi/panel)：仅提供无状态静态 UI。
	// queryPath 作为受保护的管理路由注册 (/v0/management/plugins/model-quota-cliproxyapi/query)：强制要求管理密钥鉴权。
	queryPath = "/plugins/" + pluginID + "/query"
	panelPath = "/panel"
	// pluginSchemaVersion 声明插件所需的 RPC schema 语义：仅需 6（管理响应保留原始 JSON，
	// 不做 HTML 转义）。刻意不跟随最新 SchemaVersion，避免启用本插件未使用的能力门控。
	pluginSchemaVersion = pluginabi.SchemaVersionRawManagementResponse
)

// store 保存最近一次配置与缓存结果，management.handle 间共享。
type store struct {
	mu       sync.RWMutex
	cfg      config.Config
	lastHost func(string, []byte) ([]byte, error)
}

var pluginStore = &store{}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	C.store_host_api(host)
	plugin.abi_version = C.uint32_t(pluginabi.ABIVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required"))
		return 1
	}
	var requestBytes []byte
	if request != nil && requestLen > 0 {
		requestBytes = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	raw, errHandle := handleMethod(C.GoString(method), requestBytes)
	if errHandle != nil {
		writeResponse(response, errorEnvelope("plugin_error", errHandle.Error()))
		return 1
	}
	writeResponse(response, raw)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, len C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
	_ = len
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		return handleRegister(request)
	case pluginabi.MethodManagementRegister:
		return okEnvelope(map[string]any{
			"routes": []map[string]any{
				{
					"Method":      "GET",
					"Path":        queryPath,
					"Description": "查询各模型额度与余额（受管理密钥保护）",
				},
			},
			"resources": []map[string]any{
				{
					"Path":        panelPath,
					"Menu":        "额度查询",
					"Description": "大模型额度与余额监控面板（静态UI）",
				},
			},
		})
	case pluginabi.MethodManagementHandle:
		return handleManagement(request)
	case pluginabi.MethodPluginQuiesce:
		// 宿主重载/卸载前的优雅停机探测：插件无在途请求需要等待，直接确认即可。
		return okEnvelope(struct{}{})
	case pluginabi.MethodPluginShutdown:
		// ABI 已定义该通知方法（宿主当前只调用原生 shutdown 符号），空实现做前向兼容。
		return okEnvelope(struct{}{})
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func handleRegister(request []byte) ([]byte, error) {
	var lifecycle struct {
		ConfigYAML []byte `json:"config_yaml"`
	}
	if len(request) > 0 {
		if errUnmarshal := json.Unmarshal(request, &lifecycle); errUnmarshal != nil {
			return errorEnvelope("invalid_request", "无法解析注册请求: "+errUnmarshal.Error()), nil
		}
	}
	cfg, errParse := config.Parse(lifecycle.ConfigYAML)
	if errParse != nil {
		return errorEnvelope("invalid_config", "插件配置解析失败: "+errParse.Error()), nil
	}
	pluginStore.mu.Lock()
	pluginStore.cfg = cfg
	pluginStore.mu.Unlock()
	return okEnvelope(registrationPayload())
}

func registrationPayload() map[string]any {
	return map[string]any{
		"schema_version": pluginSchemaVersion,
		// metadata.Logo 是内嵌 data URL（见 AGENTS.md「图标内嵌规范」）：面板把它原样写入 <img src>，
		// 外链在离线或托管站点不可达时会裂图；且宿主会转义 metadata，不能内联 SVG 原文。
		"metadata": map[string]any{
			"Name":             "Model Quota (大模型额度与余额查询)",
			"Version":          pluginVersion,
			"Author":           "ZRZ-0805",
			"GitHubRepository": "https://github.com/sicoolqs/model-quota-cliproxyapi",
			"Logo":             logo.URL,
			"Description":      "实时查询智谱 GLM Coding Plan 用量、DeepSeek 账户余额、OpenCode（Go 套餐用量与 Zen 账户余额）、Trae 企业模型额度，支持同供应商聚合展示、重置倒计时与官方 LOGO。 / Real-time quota and balance tracking for GLM Coding Plan, DeepSeek, OpenCode (Go subscription usage and Zen balance) and Trae Enterprise.",
			"ConfigFields": []map[string]any{
				{
					"Name":        "glm_api_key",
					"Type":        "string",
					"Description": "智谱开放平台 API Key（Coding Plan 套餐用户）",
				},
				{
					"Name":        "glm_region",
					"Type":        "enum",
					"EnumValues":  []string{"cn", "intl"},
					"Default":     "cn",
					"Description": "智谱站点：cn=国内 open.bigmodel.cn，intl=国际 api.z.ai",
				},
				{
					"Name":        "deepseek_api_key",
					"Type":        "string",
					"Description": "DeepSeek 开放平台 API Key",
				},
				{
					"Name":        "opencode_api_key",
					"Type":        "string",
					"Description": "OpenCode API Key（Go 套餐与 Zen 账户余额共用）",
				},
				{
					"Name":        "trae_console_email",
					"Type":        "string",
					"Description": "Trae 企业控制台登录邮箱",
				},
				{
					"Name":        "trae_console_password",
					"Type":        "string",
					"Description": "Trae 企业控制台登录密码（支持 enc:v1: 密文，密钥由环境变量 CPA_PLUGIN_SECRET_KEY 提供）",
				},
				{
					"Name":        "trae_base_url",
					"Type":        "string",
					"Default":     "https://console.enterprise.trae.cn",
					"Description": "Trae 企业控制台地址",
				},
				{
					"Name":        "trae_show_ai_models",
					"Type":        "boolean",
					"Default":     true,
					"Description": "Trae 额度卡片是否显示名称以 \"AI/\" 开头的模型（默认显示）",
				},
				{
					"Name":        "timeout_seconds",
					"Type":        "integer",
					"Default":     15,
					"Description": "单次上游查询超时秒数",
				},
			},
		},
		"capabilities": map[string]any{
			"management_api": true,
		},
	}
}

func handleManagement(request []byte) ([]byte, error) {
	var managementRequest struct {
		Method string `json:"Method"`
		Path   string `json:"Path"`
	}
	if errUnmarshal := json.Unmarshal(request, &managementRequest); errUnmarshal != nil {
		return errorEnvelope("invalid_request", "无法解析管理请求: "+errUnmarshal.Error()), nil
	}

	path := matchPath(managementRequest.Path)
	switch {
	case path == queryPath:
		return handleQuery()
	case path == panelPath:
		return handleResourcePage()
	default:
		return managementJSON(http.StatusNotFound, map[string]any{
			"error": fmt.Sprintf("未知路径: %s", managementRequest.Path),
		}), nil
	}
}

// matchPath 把完整管理/资源路径或已归一化后缀统一为注册后缀。
func matchPath(path string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(path), "/")
	for _, prefix := range []string{
		"/v0/resource/plugins/" + pluginID,
		"/v0/management",
	} {
		if strings.HasPrefix(trimmed, prefix+"/") {
			return strings.TrimPrefix(trimmed, prefix)
		}
	}
	return trimmed
}

// queryFlight 让并发的额度查询共享同一次在途结果：面板多开、连点或
// 监控轮询与在途查询撞车时，上游请求只发一轮，等待方直接复用刚完成的
// 结果。串行到达的请求不受影响，各自发起新一轮查询，面板数据保持实时。
var queryFlight struct {
	mu      sync.Mutex
	running *queryFlightRun
}

// queryFlightRun 是一次在途查询的共享句柄：发起方完成时写入结果并
// close(done)；等待方从 done 返回后读取同一份结果。结果写入发生在
// close 之前，close 的接收构成 happens-before，读取无数据竞争。
type queryFlightRun struct {
	done    chan struct{}
	payload []byte
	err     error
}

// handleQuery 并发去重后执行一轮额度查询（见 querySingleFlight）。
func handleQuery() ([]byte, error) {
	return querySingleFlight(executeQuery)
}

// querySingleFlight 至多执行一次 fn：已有在途查询时等待并复用其结果。
// fn 无论正常返回、出错还是 panic（defer 兜底发布），本次航班都会结束，
// 之后的请求发起新一轮查询，不会留下永久等待者。
func querySingleFlight(fn func() ([]byte, error)) (payload []byte, err error) {
	queryFlight.mu.Lock()
	if run := queryFlight.running; run != nil {
		queryFlight.mu.Unlock()
		<-run.done
		return run.payload, run.err
	}
	run := &queryFlightRun{done: make(chan struct{})}
	queryFlight.running = run
	queryFlight.mu.Unlock()
	defer func() {
		run.payload, run.err = payload, err
		close(run.done)
		queryFlight.mu.Lock()
		if queryFlight.running == run {
			queryFlight.running = nil
		}
		queryFlight.mu.Unlock()
	}()
	return fn()
}

// executeQuery 执行一轮完整查询并封包为 management.handle 响应。
func executeQuery() ([]byte, error) {
	pluginStore.mu.RLock()
	cfg := pluginStore.cfg
	pluginStore.mu.RUnlock()
	report := runQuotaQueries(hostClient{}, cfg, time.Duration(cfg.Timeout())*time.Second)
	body, errMarshal := balance.MarshalResult(report)
	if errMarshal != nil {
		return errorEnvelope("marshal_error", errMarshal.Error()), nil
	}
	return managementJSON(http.StatusOK, json.RawMessage(body)), nil
}

// providerResult 保存单个供应商的并行查询结果。
type providerResult struct {
	key     string
	entries []balance.Entry
	err     error
}

// runQuotaQueries 并行查询全部已配置的供应商并聚合为 Report。
// 各供应商互相独立，并行执行使单项上游延迟不互相叠加；
// 条目按 glm → deepseek → opencode-go → opencode-zen → trae 固定顺序排列。
func runQuotaQueries(client balance.HostClient, cfg config.Config, timeout time.Duration) balance.Report {
	report := balance.Report{Entries: []balance.Entry{}, Errors: map[string]string{}}
	if cfg.GLMAPIKey == "" && cfg.DeepSeekAPIKey == "" && cfg.OpenCodeAPIKey == "" && cfg.TraeConsoleEmail == "" && cfg.TraeConsolePassword == "" {
		report.Errors["config"] = "尚未配置凭据：请在管理控制台的「插件」->「配置」中填写 glm_api_key、deepseek_api_key、opencode_api_key 或 trae_console_email/trae_console_password / Please configure credentials in plugin settings."
		report.FetchedAtMS = time.Now().UnixMilli()
		return report
	}
	var glmRes, deepseekRes, opencodeRes, opencodeZenRes, traeRes providerResult
	var wg sync.WaitGroup
	if cfg.GLMAPIKey != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, errQuery := balance.QueryGLM(client, cfg.GLMEndpoint(), cfg.GLMAPIKey, timeout)
			glmRes = providerResult{key: "glm", entries: entries, err: errQuery}
		}()
	}
	if cfg.DeepSeekAPIKey != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, errQuery := balance.QueryDeepSeek(client, cfg.DeepSeekEndpoint(), cfg.DeepSeekAPIKey, timeout)
			deepseekRes = providerResult{key: "deepseek", entries: entries, err: errQuery}
		}()
	}
	if cfg.OpenCodeAPIKey != "" {
		wg.Add(2)
		go func() {
			defer wg.Done()
			entries, errQuery := balance.QueryOpenCode(client, cfg.OpenCodeEndpoint(), cfg.OpenCodeAPIKey, timeout)
			opencodeRes = providerResult{key: "opencode-go", entries: entries, err: errQuery}
		}()
		go func() {
			defer wg.Done()
			entries, errQuery := balance.QueryOpenCodeZen(client, cfg.OpenCodeZenEndpoint(), cfg.OpenCodeAPIKey, timeout)
			opencodeZenRes = providerResult{key: "opencode-zen", entries: entries, err: errQuery}
		}()
	}
	if cfg.TraeConsoleEmail != "" || cfg.TraeConsolePassword != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			password, errResolve := cfg.ResolveTraeConsolePassword()
			if errResolve != nil {
				traeRes = providerResult{key: "trae", err: errResolve}
				return
			}
			entries, errQuery := balance.QueryTrae(client, cfg.TraeEndpoint(), cfg.TraeConsoleEmail, password, timeout, cfg.ShowTraeAIModels())
			traeRes = providerResult{key: "trae", entries: entries, err: errQuery}
		}()
	}
	wg.Wait()
	// 时间戳在全部查询完成后取值，面板的「更新于」反映实际完成时刻。
	report.FetchedAtMS = time.Now().UnixMilli()
	for _, res := range []providerResult{glmRes, deepseekRes, opencodeRes, opencodeZenRes, traeRes} {
		if res.key == "" {
			continue // 该供应商未配置 API Key
		}
		if res.err != nil {
			// OpenCode Go 退订后 /zen/go/v1/usage 会返回 403 + EntitlementError，
			// 订阅到期后也可能残留一条全零的空记录（200 但无窗口数据）。
			// 这两种都是正常的业务状态而非查询故障：改为信息态条目，不写进 errors，
			// 避免每次刷新都在错误区常驻一条原始 JSON。
			if res.key == "opencode-go" &&
				(balance.IsOpenCodeGoEntitlement(res.err) || errors.Is(res.err, balance.ErrOpenCodeNoUsageData)) {
				report.Entries = append(report.Entries, balance.OpenCodeGoNotSubscribedEntries()...)
				continue
			}
			report.Errors[res.key] = res.err.Error()
		} else {
			report.Entries = append(report.Entries, res.entries...)
		}
	}
	return report
}

func handleResourcePage() ([]byte, error) {
	pageBytes, errRead := resourceFS.ReadFile("resources/index.html")
	if errRead != nil {
		return errorEnvelope("resource_error", "读取页面资源失败: "+errRead.Error()), nil
	}
	raw, errMarshal := okEnvelope(map[string]any{
		"StatusCode": http.StatusOK,
		"Headers":    map[string][]string{"Content-Type": {"text/html; charset=utf-8"}},
		"Body":       pageBytes,
	})
	if errMarshal != nil {
		return errorEnvelope("marshal_error", errMarshal.Error()), nil
	}
	return raw, nil
}

// managementJSON 构造 management.handle 的响应信封结果。
func managementJSON(statusCode int, body any) []byte {
	raw, errMarshal := json.Marshal(body)
	if errMarshal != nil {
		raw = []byte(`{"error":"marshal failed"}`)
	}
	result, _ := json.Marshal(map[string]any{
		"StatusCode": statusCode,
		"Headers":    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
		"Body":       raw,
	})
	return mustEnvelope(result)
}

func mustEnvelope(result json.RawMessage) []byte {
	raw, errMarshal := json.Marshal(pluginabi.Envelope{OK: true, Result: result})
	if errMarshal != nil {
		return []byte(`{"ok":false,"error":{"code":"marshal_error","message":"marshal failed"}}`)
	}
	return raw
}

func okEnvelope(result any) ([]byte, error) {
	raw, errMarshal := json.Marshal(result)
	if errMarshal != nil {
		return nil, errMarshal
	}
	return json.Marshal(pluginabi.Envelope{OK: true, Result: json.RawMessage(raw)})
}

func errorEnvelope(code, message string) []byte {
	raw, errMarshal := pluginabi.NewErrorEnvelope(code, message)
	if errMarshal != nil {
		return []byte(`{"ok":false,"error":{"code":"marshal_error","message":"marshal failed"}}`)
	}
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}

// callHostMethod 是 C ABI 宿主回调的 Go 侧入口：发送请求并解析返回信封。
func callHostMethod(method string, payload []byte) ([]byte, error) {
	cMethod := C.CString(method)
	defer C.free(unsafe.Pointer(cMethod))
	var requestPtr *C.uint8_t
	if len(payload) > 0 {
		requestPtr = (*C.uint8_t)(C.CBytes(payload))
		defer C.free(unsafe.Pointer(requestPtr))
	}
	var response C.cliproxy_buffer
	if code := C.call_host_api(cMethod, requestPtr, C.size_t(len(payload)), &response); code != 0 {
		return nil, fmt.Errorf("宿主回调返回错误码 %d", code)
	}
	if response.ptr == nil || response.len == 0 {
		return nil, fmt.Errorf("宿主回调返回空响应")
	}
	defer C.free_host_buffer(response.ptr, response.len)
	return C.GoBytes(response.ptr, C.int(response.len)), nil
}
