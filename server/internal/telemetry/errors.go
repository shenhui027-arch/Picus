package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/textutil"
)

// source names one of the stores, for messages and logs.
type source struct{ name string }

var (
	prometheusSource    = source{"Prometheus"}
	lokiSource          = source{"Loki"}
	tempoSource         = source{"Tempo"}
	elasticsearchSource = source{"Elasticsearch"}
	opensearchSource    = source{"OpenSearch"}
)

// userError is a failure whose status and text are already decided.
type userError struct {
	status  int
	code    string
	message string
	params  map[string]any // the values in message, when it has any
}

func (e *userError) Error() string { return e.message }

func badRequest(code, message string) error {
	return &userError{status: http.StatusBadRequest, code: code, message: message}
}

// statusError is a non-2xx answer from a store's GET API.
type statusError struct {
	status int
	body   string
}

func (e *statusError) Error() string { return fmt.Sprintf("status %d: %s", e.status, e.body) }

// badResponseError means the store answered 2xx with something we cannot read.
type badResponseError struct{ err error }

func (e *badResponseError) Error() string { return e.err.Error() }
func (e *badResponseError) Unwrap() error { return e.err }

// errResponseTooLarge means an upstream answer exceeded Module.maxBody.
var errResponseTooLarge = errors.New("upstream response too large")

// baseURL returns the store's setting or a 503 userError when it has no address.
func (m *Module) baseURL(s source) (config.Component, error) {
	base := m.source(s.name)
	if base.URL == "" {
		return config.Component{}, &userError{status: http.StatusServiceUnavailable, code: "telemetry." + strings.ToLower(s.name) + "_not_configured", message: fmt.Sprintf("没有配置 %s 的地址，请到「设置 → 数据源」填写", s.name)}
	}
	return base, nil
}

// classify turns any failure of a store call into the status, error code and Chinese text the console
// shows, plus the values that text was built from (the store's name, its own wording, a number), so
// the console can say the same thing in the user's language.
func (m *Module) classify(s source, err error) (int, string, string, map[string]any) {
	var user *userError
	if errors.As(err, &user) {
		return user.status, user.code, user.message, user.params
	}
	if errors.Is(err, errResponseTooLarge) {
		return http.StatusBadRequest, "telemetry.response_too_large", "结果太大（超过 32 MB），请缩小时间范围或加筛选条件", nil
	}
	var netTimeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netTimeout) && netTimeout.Timeout()) {
		return http.StatusGatewayTimeout, "telemetry.query_timeout", fmt.Sprintf("%s 在 %s 秒内没有返回结果，可以缩短时间范围后重试", s.name, secondsText(m.timeout)), map[string]any{"source": s.name}
	}
	var prom *v1.Error
	if errors.As(err, &prom) {
		return classifyPrometheus(s, prom)
	}
	var status *statusError
	if errors.As(err, &status) {
		return classifyStatus(s, status.status, status.body)
	}
	var bad *badResponseError
	if errors.As(err, &bad) {
		detail := textutil.ClipRunes(bad.Error(), 200)
		return http.StatusBadGateway, "telemetry.bad_response", fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, detail), map[string]any{"source": s.name, "detail": detail}
	}
	reason := ConnectionCause(err)
	return http.StatusBadGateway, "telemetry.source_unreachable", fmt.Sprintf("连接 %s 异常：%s", s.name, ConnectionPhrase(reason)), map[string]any{"source": s.name, "reason": reason}
}

func classifyStatus(s source, code int, body string) (int, string, string, map[string]any) {
	body = strings.TrimSpace(body)
	if code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		errCode, text, params := rejectedQuery(s, body)
		return http.StatusBadRequest, errCode, text, params
	}
	return upstreamError(s, code, body)
}

func upstreamError(s source, code int, detail string) (int, string, string, map[string]any) {
	detail = textutil.ClipRunes(strings.TrimSpace(detail), 300)
	return http.StatusBadGateway, "telemetry.upstream_error", fmt.Sprintf("%s 返回 %d：%s", s.name, code, detail), map[string]any{"source": s.name, "upstream_status": code, "detail": detail}
}

// rejectedQuery words a 4xx the store gave to a query. Only real syntax problems are blamed on
// the user's query text; limits such as a too-long time range are the store's own policy.
func rejectedQuery(s source, text string) (string, string, map[string]any) {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(text)
	text = textutil.ClipRunes(text, 300)
	if strings.Contains(lower, "parse error") || strings.Contains(lower, "syntax error") {
		return "telemetry.query_invalid", "查询语句有误：" + text, map[string]any{"detail": text}
	}
	return "telemetry.query_rejected", s.name + " 拒绝了这次查询：" + text, map[string]any{"source": s.name, "detail": text}
}

func classifyPrometheus(s source, e *v1.Error) (int, string, string, map[string]any) {
	switch e.Type {
	case v1.ErrBadData, v1.ErrExec:
		errCode, text, params := rejectedQuery(s, e.Msg)
		return http.StatusBadRequest, errCode, text, params
	case v1.ErrTimeout:
		return http.StatusGatewayTimeout, "telemetry.query_timeout", fmt.Sprintf("%s 在查询超时时间内没有返回结果，可以缩短时间范围后重试", s.name), map[string]any{"source": s.name}
	case v1.ErrServer, v1.ErrClient:
		// Msg is "server error: 503"; Detail is the raw body, usually JSON with an "error" field.
		code, _ := strconv.Atoi(strings.TrimSpace(e.Msg[strings.LastIndex(e.Msg, ":")+1:]))
		detail := e.Detail
		var body struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(detail), &body) == nil && body.Error != "" {
			detail = body.Error
		}
		return upstreamError(s, code, detail)
	}
	detail := textutil.ClipRunes(e.Msg, 200)
	return http.StatusBadGateway, "telemetry.bad_response", fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, detail), map[string]any{"source": s.name, "detail": detail}
}

// connectionPhrases words each connection cause in Chinese.
var connectionPhrases = map[string]string{
	"refused": "连接被拒绝", "dns": "域名解析失败", "timeout": "连接超时", "reset": "连接被重置", "unreachable": "网络不可达", "network": "网络错误",
}

// ConnectionCauses lists the transport error codes used by the console.
func ConnectionCauses() []string {
	return []string{"refused", "dns", "timeout", "reset", "unreachable", "network"}
}

// ConnectionPhrase words a connection cause in Chinese, with a fallback for unknown causes.
func ConnectionPhrase(cause string) string {
	if phrase, ok := connectionPhrases[cause]; ok {
		return phrase
	}
	return connectionPhrases["network"]
}

// ConnectionCause boils a transport error down to one of a few fixed causes. The raw text can carry
// internal addresses (dial tcp 172.x.x.x:3100) and is logged server-side.
func ConnectionCause(err error) string {
	var dns *net.DNSError
	var netErr net.Error
	text := strings.ToLower(err.Error())
	switch {
	// Winsock returns WSAECONNREFUSED, distinct from Go's synthetic Windows ECONNREFUSED.
	case errors.Is(err, syscall.ECONNREFUSED) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061))) || strings.Contains(text, "connection refused"):
		return "refused"
	case errors.As(err, &dns):
		return "dns"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return "timeout"
	case errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(text, "connection reset"):
		return "reset"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		strings.Contains(text, "unreachable") || strings.Contains(text, "no route to host"):
		return "unreachable"
	}
	return "network"
}

// fail answers a failed store call. It stays silent when the browser has already gone away.
func (m *Module) fail(w http.ResponseWriter, r *http.Request, s source, err error) {
	if r.Context().Err() != nil {
		return
	}
	status, code, message, params := m.classify(s, err)
	var user *userError
	if !errors.As(err, &user) {
		m.log.Warn("telemetry upstream failed", "source", s.name, "error", err)
	}
	if params == nil {
		httpapi.WriteErrorCode(w, status, code, message)
		return
	}
	httpapi.WriteErrorParams(w, status, code, message, params)
}

func secondsText(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}
