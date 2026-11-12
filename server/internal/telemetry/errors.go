package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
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
	message string
}

func (e *userError) Error() string { return e.message }

func badRequest(message string) error { return &userError{http.StatusBadRequest, message} }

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

// baseURL returns the store's address or a 503 userError when it is not configured.
func (m *Module) baseURL(s source) (string, error) {
	base := m.cfg.ComponentURL(s.name)
	if base == "" {
		return "", &userError{http.StatusServiceUnavailable, fmt.Sprintf("没有配置 %s 的地址（%s）", s.name, s.env)}
	}
	return base, nil
}

// classify turns any failure of a store call into the status and Chinese text the console shows.
func (m *Module) classify(s source, err error) (int, string) {
	var user *userError
	if errors.As(err, &user) {
		return user.status, user.message
	}
	var netTimeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netTimeout) && netTimeout.Timeout()) {
		return http.StatusGatewayTimeout, fmt.Sprintf("%s 在 %s 秒内没有返回结果，可以缩短时间范围后重试", s.name, secondsText(m.timeout))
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
		return http.StatusBadGateway, fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, truncate(bad.Error(), 200))
	}
	return http.StatusBadGateway, fmt.Sprintf("连不上 %s：%s", s.name, connectionReason(err))
}

func classifyStatus(s source, code int, body string) (int, string) {
	body = strings.TrimSpace(body)
	if code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		return http.StatusBadRequest, "查询语句有误：" + body
	}
	return http.StatusBadGateway, fmt.Sprintf("%s 返回 %d：%s", s.name, code, truncate(body, 300))
}

func classifyPrometheus(s source, e *v1.Error) (int, string) {
	switch e.Type {
	case v1.ErrBadData, v1.ErrExec:
		return http.StatusBadRequest, "查询语句有误：" + e.Msg
	case v1.ErrTimeout:
		return http.StatusGatewayTimeout, fmt.Sprintf("%s 在查询超时时间内没有返回结果，可以缩短时间范围后重试", s.name)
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
		return http.StatusBadGateway, fmt.Sprintf("%s 返回 %d：%s", s.name, code, truncate(strings.TrimSpace(detail), 300))
	}
	return http.StatusBadGateway, fmt.Sprintf("%s 返回了无法解析的内容：%s", s.name, truncate(e.Msg, 200))
}

// connectionReason boils a transport error down to something an operator can act on.
func connectionReason(err error) string {
	var dns *net.DNSError
	switch {
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(err.Error(), "connection refused"):
		return "连接被拒绝"
	case errors.As(err, &dns):
		return "域名解析失败"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return truncate(err.Error(), 120)
}

// fail answers a failed store call. It stays silent when the browser has already gone away.
func (m *Module) fail(w http.ResponseWriter, r *http.Request, s source, err error) {
	if r.Context().Err() != nil {
		return
	}
	status, message := m.classify(s, err)
	var user *userError
	if !errors.As(err, &user) {
		m.log.Warn("telemetry upstream failed", "source", s.name, "error", err)
	}
	httpapi.WriteError(w, status, message)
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
