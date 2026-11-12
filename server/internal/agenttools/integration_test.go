package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
)

// upstreams are fake Prometheus and Loki servers; they record what the real telemetry module sent.
type upstreams struct {
	prom, loki *httptest.Server
	mu         sync.Mutex
	promQuery  string
	lokiQuery  string
}

func newUpstreams(t *testing.T) *upstreams {
	t.Helper()
	u := &upstreams{}
	startSec := testNow.Add(-30 * time.Minute).Unix()
	u.prom = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		u.mu.Lock()
		u.promQuery = r.Form.Get("query")
		u.mu.Unlock()
		if strings.Contains(r.Form.Get("query"), "broken(") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"status":"error","errorType":"bad_data","error":"parse error: unexpected end of input"}`)
			return
		}
		var values []string
		for i := 0; i < 5; i++ {
			values = append(values, fmt.Sprintf(`[%d,"%d"]`, startSec+int64(i)*60, i*10))
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"service":"checkout"},"values":[`+strings.Join(values, ",")+`]}]}}`)
	}))
	u.loki = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.lokiQuery = r.URL.Query().Get("query")
		u.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"streams","result":[
		 {"stream":{"service_name":"checkout","detected_level":"error","host_name":"h1"},"values":[["%d","payment failed <timeout> & retry"]]},
		 {"stream":{"service_name":"checkout","detected_level":"info"},"values":[["%d","charge started"]]}]}}`,
			testNow.Add(-time.Minute).UnixNano(), testNow.Add(-2*time.Minute).UnixNano())
	}))
	t.Cleanup(func() { u.prom.Close(); u.loki.Close() })
	return u
}

// The tools reach the real telemetry module through httpapi.ReadOnly: the route table, the role
// check, the parameter limits and the error wording are the module's own.
func TestTelemetryModuleIsReachableInProcess(t *testing.T) {
	up := newUpstreams(t)
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: up.prom.URL}, {Name: "Loki", URL: up.loki.URL}}}
	api := httpapi.ReadOnly(telemetry.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))))
	tools := Builtin(api, nil, func() time.Time { return testNow })
	ctx := context.Background()

	t.Run("promql as viewer", func(t *testing.T) {
		res, err := toolNamed(t, tools, "query_promql").Run(ctx, viewer, json.RawMessage(`{"query":"sum(rate(x[$__rate_interval]))","lookback_minutes":30}`))
		if err != nil {
			t.Fatal(err)
		}
		out := content(t, res)
		s := asMap(t, asList(t, out["series"])[0])
		if s["points"] != float64(5) || s["last"] != float64(40) || s["max"] != float64(40) {
			t.Errorf("series = %v", s)
		}
		if w := asMap(t, out["window"]); w["start"] != "2026-11-13T09:30:00+08:00" || w["end"] != "2026-11-13T10:00:00+08:00" {
			t.Errorf("window = %v", w)
		}
		up.mu.Lock()
		defer up.mu.Unlock()
		if strings.Contains(up.promQuery, "$__") {
			t.Errorf("the module should have expanded its interval variables, got %q", up.promQuery)
		}
	})

	t.Run("logql as viewer", func(t *testing.T) {
		res, err := toolNamed(t, tools, "query_logql").Run(ctx, viewer, json.RawMessage(`{"query":"{service_name=\"checkout\"} |= \"payment\""}`))
		if err != nil {
			t.Fatal(err)
		}
		out := content(t, res)
		lines := asList(t, out["lines"])
		if len(lines) != 2 {
			t.Fatalf("lines = %v", lines)
		}
		first := asMap(t, lines[0])
		if first["line"] != "payment failed <timeout> & retry" || first["level"] != "error" || first["service"] != "checkout" ||
			first["time"] != "2026-11-13T09:59:00+08:00" {
			t.Errorf("first = %v", first)
		}
		if !strings.Contains(res.Content, "<timeout> &") {
			t.Error("the content should not HTML-escape log text")
		}
		if res.Summary != "2 行日志，其中 error 1 行" {
			t.Errorf("summary = %q", res.Summary)
		}
	})

	t.Run("the module's own message comes through", func(t *testing.T) {
		_, err := toolNamed(t, tools, "query_promql").Run(ctx, viewer, json.RawMessage(`{"query":"broken("}`))
		wantUserError(t, err, "查询语句有误：parse error")

		_, err = toolNamed(t, tools, "query_promql").Run(ctx, viewer, json.RawMessage(`{"query":"up","lookback_minutes":44640,"step_seconds":1}`))
		wantUserError(t, err, "step 太小")

		_, err = toolNamed(t, tools, "query_traces").Run(ctx, viewer, json.RawMessage(`{}`))
		wantUserError(t, err, "没有配置 Tempo 的地址")
	})

	t.Run("a caller without a role is refused", func(t *testing.T) {
		_, err := toolNamed(t, tools, "query_promql").Run(ctx, auth.User{}, json.RawMessage(`{"query":"up"}`))
		wantUserError(t, err, "没有权限")
	})

	t.Run("a route that is not there is not an empty success", func(t *testing.T) {
		tools := Builtin(httpapi.ReadOnly(), nil, func() time.Time { return testNow })
		_, err := toolNamed(t, tools, "query_logql").Run(ctx, viewer, json.RawMessage(`{"query":"{a=\"b\"}"}`))
		var user *agent.UserError
		if err == nil || errors.As(err, &user) {
			t.Errorf("err = %v, want a plain internal error", err)
		}
	})
}

// The handler a caller outside this package may hand over can be any http.Handler; a non-GET never
// gets past ReadOnly, and the tools never send one in the first place.
func TestReadOnlyHandlerTurnsAwayWrites(t *testing.T) {
	f := newFake(map[string]reply{promRange: ok(`{}`)})
	rec := httptest.NewRecorder()
	f.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/metrics/query_range", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST answered %d", rec.Code)
	}
}
