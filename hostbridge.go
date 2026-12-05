package main

// hostBridge 通过 C ABI 宿主回调执行 HTTP 请求（host.http.do）。
// 真实请求由宿主执行，代理、传输策略与请求日志沿用内核设置。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"model-quota-cliproxyapi/internal/balance"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

// hostHTTPRequest 是 host.http.do 的请求体。Headers 值为数组以匹配 http.Header。
// Body 为原始请求字节（JSON 中经 base64 编码）。
// OperationID 由 host.http.operation_open 申请，用于超时后经 host.http.cancel 中止在途请求。
type hostHTTPRequest struct {
	Method      string              `json:"method"`
	URL         string              `json:"url"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Body        []byte              `json:"body,omitempty"`
	OperationID string              `json:"operation_id,omitempty"`
}

// hostHTTPOperationOpenRequest 是 host.http.operation_open 的请求体。
// 共享库插件可省略 host_callback_id，宿主依据调用上下文归属发起插件。
type hostHTTPOperationOpenRequest struct {
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

// hostHTTPOperationOpenResponse 是 host.http.operation_open 的返回结果。
type hostHTTPOperationOpenResponse struct {
	OperationID string `json:"operation_id"`
}

// hostHTTPCancelRequest 是 host.http.cancel 的请求体。
type hostHTTPCancelRequest struct {
	HostCallbackID string `json:"host_callback_id,omitempty"`
	OperationID    string `json:"operation_id"`
}

// hostHTTPResponse 是 host.http.do 的返回体。Body 为原始字节，经 JSON base64。
type hostHTTPResponse struct {
	StatusCode int                 `json:"StatusCode"`
	Headers    map[string][]string `json:"Headers,omitempty"`
	Body       []byte              `json:"Body,omitempty"`
}

// hostHTTPDo 调用宿主执行一次 HTTP 请求并解析信封与响应体。
// timeout > 0 时先申请可取消操作，超时后经 host.http.cancel 中止在途请求；
// 宿主不支持 operation_open（旧版本）时退化为不可取消的普通请求。
// 返回的 body 已解码；非 2xx 状态返回携带状态码的错误，由上层归类。
func hostHTTPDo(callHost func(string, []byte) ([]byte, error), request hostHTTPRequest, timeout time.Duration) ([]byte, error) {
	body, _, errDo := hostHTTPDoWithHeaders(callHost, request, timeout)
	return body, errDo
}

// hostHTTPDoWithHeaders 与 hostHTTPDo 相同，但额外返回上游响应头
// （Trae 控制台登录需要从 Set-Cookie 提取会话 Cookie）。
func hostHTTPDoWithHeaders(callHost func(string, []byte) ([]byte, error), request hostHTTPRequest, timeout time.Duration) ([]byte, map[string][]string, error) {
	operationID := openHostHTTPOperation(callHost)
	if operationID != "" {
		request.OperationID = operationID
	}
	type httpResult struct {
		body    []byte
		headers map[string][]string
		err     error
	}
	resultCh := make(chan httpResult, 1)
	go func() {
		body, headers, errSend := sendHostHTTP(callHost, request)
		resultCh <- httpResult{body: body, headers: headers, err: errSend}
	}()
	if timeout <= 0 {
		result := <-resultCh
		return result.body, result.headers, result.err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-resultCh:
		return result.body, result.headers, result.err
	case <-timer.C:
		// 中止在途请求（若宿主尚未认领该操作，取消后请求也会被拒绝）。
		cancelHostHTTPOperation(callHost, operationID)
		return nil, nil, fmt.Errorf("上游请求超时（%s）", timeout)
	}
}

// sendHostHTTP 发送 host.http.do 请求并解析信封与响应。
func sendHostHTTP(callHost func(string, []byte) ([]byte, error), request hostHTTPRequest) ([]byte, map[string][]string, error) {
	requestBytes, errMarshal := json.Marshal(request)
	if errMarshal != nil {
		return nil, nil, fmt.Errorf("序列化 host.http.do 请求失败: %w", errMarshal)
	}
	resultBytes, errCall := callHost(pluginabi.MethodHostHTTPDo, requestBytes)
	if errCall != nil {
		return nil, nil, fmt.Errorf("宿主 HTTP 回调失败: %w", errCall)
	}
	var envelope pluginabi.Envelope
	if errUnmarshal := json.Unmarshal(resultBytes, &envelope); errUnmarshal != nil {
		return nil, nil, fmt.Errorf("解析宿主回调信封失败: %w", errUnmarshal)
	}
	if !envelope.OK || envelope.Error != nil {
		message := "宿主 HTTP 回调出错"
		if envelope.Error != nil {
			message = fmt.Sprintf("%s: %s", envelope.Error.Code, envelope.Error.Message)
		}
		return nil, nil, fmt.Errorf("%s", message)
	}
	var response hostHTTPResponse
	if errUnmarshal := json.Unmarshal(envelope.Result, &response); errUnmarshal != nil {
		return nil, nil, fmt.Errorf("解析宿主 HTTP 响应失败: %w", errUnmarshal)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// 响应体副本留长一些（512 字符），用于识别 403 + EntitlementError 这类业务语义；
		// 展示给用户的错误消息仍截断到 200 字符。
		return nil, nil, &balance.UpstreamError{
			StatusCode: response.StatusCode,
			Message:    fmt.Sprintf("上游返回 HTTP %d: %s", response.StatusCode, truncate(string(response.Body), 200)),
			Body:       truncate(string(response.Body), 512),
		}
	}
	return response.Body, response.Headers, nil
}

// openHostHTTPOperation 申请一个可取消的操作 ID。
// 宿主不支持该回调（旧版本内核）或申请失败时返回空串，退化为不可取消的普通请求。
func openHostHTTPOperation(callHost func(string, []byte) ([]byte, error)) string {
	requestBytes, errMarshal := json.Marshal(hostHTTPOperationOpenRequest{})
	if errMarshal != nil {
		return ""
	}
	resultBytes, errCall := callHost(pluginabi.MethodHostHTTPOperationOpen, requestBytes)
	if errCall != nil {
		return ""
	}
	var envelope pluginabi.Envelope
	if errUnmarshal := json.Unmarshal(resultBytes, &envelope); errUnmarshal != nil || !envelope.OK || len(envelope.Result) == 0 {
		return ""
	}
	var result hostHTTPOperationOpenResponse
	if errUnmarshal := json.Unmarshal(envelope.Result, &result); errUnmarshal != nil {
		return ""
	}
	return strings.TrimSpace(result.OperationID)
}

// cancelHostHTTPOperation 中止一个已申请的操作。失败时静默忽略（请求侧自有兜底）。
func cancelHostHTTPOperation(callHost func(string, []byte) ([]byte, error), operationID string) {
	if strings.TrimSpace(operationID) == "" {
		return
	}
	requestBytes, errMarshal := json.Marshal(hostHTTPCancelRequest{OperationID: operationID})
	if errMarshal != nil {
		return
	}
	_, _ = callHost(pluginabi.MethodHostHTTPCancel, requestBytes)
}

// truncate 截断过长文本用于错误消息。
func truncate(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// compactJSON 去除 JSON 无关空白（调试与日志用）。
func compactJSON(raw []byte) string {
	var buffer bytes.Buffer
	if errCompact := json.Compact(&buffer, raw); errCompact != nil {
		return string(raw)
	}
	return buffer.String()
}
