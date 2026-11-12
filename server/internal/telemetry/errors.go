package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/httpapi"
)

// source names one of the stores, for messages and logs.
type source struct{ name, env string }

var (
	prometheusSource = source{"Prometheus", "PICUS_PROMETHEUS_URL"}
	lokiSource       = source{"Loki", "PICUS_LOKI_URL"}
	tempoSource      = source{"Tempo", "PICUS_TEMPO_URL"}
)

// userError is a failure whose status and text are already decided.
type userError struct {
	status  int
	code    string
	message string
}

func (e *userError) Error() string { return e.message }

func badRequest(code, message string) error { return &userError{http.StatusBadRequest, code, message} }

// statusError is a non-2xx answer from Loki or Tempo; their error bodies are plain text.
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

// baseURL returns the store's address or a 503 userError when it is not configured.
func (m *Module) baseURL(s source) (string, error) {
	base := m.cfg.ComponentURL(s.name)
	if base == "" {
		// One code per store: the console text names the store and its setting, and the response carries no variables.
		return "", &userError{http.StatusServiceUnavailable, "telemetry." + strings.ToLower(s.name) + "_not_configured", fmt.Sprintf("没有配置 %s 的地址（%s）", s.name, s.env)}
	}
	return base, nil
}

// classify turns any failure of a store call into the status, error code and Chinese text the console shows.
// Codes whose text embeds the store's own wording (query_invalid, query_rejected, upstream_error,
// bad_response) have no console translation on purpose: the store's message is the useful part.
func (m *Module) classify(s source, err error) (int, string, string) {
	var user *userError
	if errors.As(err, &user) {
		return user.status, user.code, user.message
	}
	if errors.Is(err, errResponseTooLarge) {
		return http.StatusBadRequest, "telemetry.response_too_large", "结果太大（超过 32 MB），请缩小时间范围或加筛选条件"
	}
	var netTimeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netTimeout) && netTimeout.Timeout()) {
		return http.StatusGatewayTimeout, "telemetry.query_timeout", fmt.Sprintf("%s 在 %s 秒内没有返回结果，可以缩短时间范围后重试", s.name, secondsText(m.timeout))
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
		return http.StatusBadGateway, "telemetry.bad_response", fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, truncate(bad.Error(), 200))
	}
	return http.StatusBadGateway, "telemetry.source_unreachable", fmt.Sprintf("连不上 %s：%s", s.name, connectionReason(err))
}

func classifyStatus(s source, code int, body string) (int, string, string) {
	body = strings.TrimSpace(body)
	if code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		errCode, text := rejectedQuery(s, body)
		return http.StatusBadRequest, errCode, text
	}
	return http.StatusBadGateway, "telemetry.upstream_error", fmt.Sprintf("%s 返回 %d：%s", s.name, code, truncate(body, 300))
}

// rejectedQuery words a 4xx the store gave to a query. Only real syntax problems are blamed on
// the user's query text; limits such as a too-long time range are the store's own policy.
func rejectedQuery(s source, text string) (string, string) {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(text)
	text = truncate(text, 300)
	if strings.Contains(lower, "parse error") || strings.Contains(lower, "syntax error") {
		return "telemetry.query_invalid", "查询语句有误：" + text
	}
	return "telemetry.query_rejected", s.name + " 拒绝了这次查询：" + text
}

func classifyPrometheus(s source, e *v1.Error) (int, string, string) {
	switch e.Type {
	case v1.ErrBadData, v1.ErrExec:
		errCode, text := rejectedQuery(s, e.Msg)
		return http.StatusBadRequest, errCode, text
	case v1.ErrTimeout:
		return http.StatusGatewayTimeout, "telemetry.query_timeout", fmt.Sprintf("%s 在查询超时时间内没有返回结果，可以缩短时间范围后重试", s.name)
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
		return http.StatusBadGateway, "telemetry.upstream_error", fmt.Sprintf("%s 返回 %d：%s", s.name, code, truncate(strings.TrimSpace(detail), 300))
	}
	return http.StatusBadGateway, "telemetry.bad_response", fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, truncate(e.Msg, 200))
}

// connectionReason boils a transport error down to a fixed phrase. The raw text carries internal
// addresses (dial tcp 172.x.x.x:3100), so it is never shown; fail logs it server-side instead.
func connectionReason(err error) string {
	var dns *net.DNSError
	var netErr net.Error
	text := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(text, "connection refused"):
		return "连接被拒绝"
	case errors.As(err, &dns):
		return "域名解析失败"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return "连接超时"
	case errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(text, "connection reset"):
		return "连接被重置"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		strings.Contains(text, "unreachable") || strings.Contains(text, "no route to host"):
		return "网络不可达"
	}
	return "网络错误"
}

// fail answers a failed store call. It stays silent when the browser has already gone away.
func (m *Module) fail(w http.ResponseWriter, r *http.Request, s source, err error) {
	if r.Context().Err() != nil {
		return
	}
	status, code, message := m.classify(s, err)
	var user *userError
	if !errors.As(err, &user) {
		m.log.Warn("telemetry upstream failed", "source", s.name, "error", err)
	}
	httpapi.WriteErrorCode(w, status, code, message)
}

func secondsText(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
