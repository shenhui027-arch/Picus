package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
)

// Loki 3.4.2 query_range replay for the same five synthetic records with and
// without categorize-labels, plus their count_over_time vector. Stats omitted.
func TestLokiLabelsAcrossLogTools(t *testing.T) {
	const merged = `{"status":"success","data":{"resultType":"streams","result":[
		{"stream":{"detected_level":"unknown","job":"fixture59478200","qa":"both","service_name":"stream-wins","service_name_extracted":"row-conflict","severity_text":"WARN","severity_text_extracted":"ERROR","trace_id":"55555555555555556666666666666666"},"values":[["1798536688963478200","line 4"]]},
		{"stream":{"detected_level":"unknown","job":"fixture59478200","qa":"none"},"values":[["1798536688964478200","line 5"]]},
		{"stream":{"detected_level":"unknown","job":"fixture59478200","qa":"row","service_name":"row-alpha","severity_text":"ERROR","trace_id":"11111111111111112222222222222222"},"values":[["1798536688961478200","line 2"]]},
		{"stream":{"detected_level":"unknown","job":"fixture59478200","qa":"row","service_name":"row-beta","severity_text":"INFO","trace_id":"33333333333333334444444444444444"},"values":[["1798536688962478200","line 3"]]},
		{"stream":{"detected_level":"unknown","job":"fixture59478200","qa":"stream","service_name":"stream-only"},"values":[["1798536688960478200","line 1"]]}
	]}}`
	const separate = `{"status":"success","data":{"resultType":"streams","encodingFlags":["categorize-labels"],"result":[
		{"stream":{"job":"fixture59478200","qa":"both","service_name":"stream-wins","severity_text":"WARN"},"values":[["1798536688963478200","line 4",{"structuredMetadata":{"detected_level":"unknown","service_name_extracted":"row-conflict","severity_text_extracted":"ERROR","trace_id":"55555555555555556666666666666666"}}]]},
		{"stream":{"job":"fixture59478200","qa":"none"},"values":[["1798536688964478200","line 5",{"structuredMetadata":{"detected_level":"unknown"}}]]},
		{"stream":{"job":"fixture59478200","qa":"row"},"values":[["1798536688961478200","line 2",{"structuredMetadata":{"detected_level":"unknown","service_name":"row-alpha","severity_text":"ERROR","trace_id":"11111111111111112222222222222222"}}],["1798536688962478200","line 3",{"structuredMetadata":{"detected_level":"unknown","service_name":"row-beta","severity_text":"INFO","trace_id":"33333333333333334444444444444444"}}]]},
		{"stream":{"job":"fixture59478200","qa":"stream","service_name":"stream-only"},"values":[["1798536688960478200","line 1",{"structuredMetadata":{"detected_level":"unknown"}}]]}
	]}}`
	const counts = `{"status":"success","data":{"resultType":"vector","result":[
		{"metric":{"detected_level":"unknown"},"value":[1798536689.959,"1"]},
		{"metric":{"detected_level":"unknown","service_name":"row-alpha","severity_text":"ERROR"},"value":[1798536689.959,"1"]},
		{"metric":{"detected_level":"unknown","service_name":"row-beta","severity_text":"INFO"},"value":[1798536689.959,"1"]},
		{"metric":{"detected_level":"unknown","service_name":"stream-only"},"value":[1798536689.959,"1"]},
		{"metric":{"detected_level":"unknown","service_name":"stream-wins","severity_text":"WARN"},"value":[1798536689.959,"1"]}
	]}}`
	const selector = `{job="fixture59478200"}`
	const ref = "S0123456789abcdef:T-0a1b2c"
	want := map[string]struct{ service, level, trace string }{
		"line 1": {"stream-only", "unknown", ""},
		"line 2": {"row-alpha", "error", "11111111111111112222222222222222"},
		"line 3": {"row-beta", "info", "33333333333333334444444444444444"},
		"line 4": {"stream-wins", "warn", "55555555555555556666666666666666"},
		"line 5": {"", "unknown", ""},
	}
	for name, body := range map[string]string{"default": merged, "categorize-labels": separate} {
		t.Run(name, func(t *testing.T) {
			loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/loki/api/v1/labels":
					io.WriteString(w, `{"status":"success","data":["job","qa","service_name","severity_text"]}`)
				case r.URL.Path == "/loki/api/v1/query":
					io.WriteString(w, counts)
				case r.URL.Query().Has("step"):
					io.WriteString(w, `{"data":{"resultType":"matrix","result":[]}}`)
				default:
					io.WriteString(w, body)
				}
			}))
			defer loki.Close()
			ts := testToolset()
			ts.now = func() time.Time { return time.Unix(1798536690, 0) }
			cfg := config.Config{Components: []config.Component{{Name: "Loki", URL: loki.URL}}}
			ts.api = httpapi.ReadOnly(telemetry.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))))
			ts.templates = newTemplateCache()
			ts.templates.put(templateKey{userID: viewer.ID, ref: ref}, templateEntry{
				query: selector, inserted: ts.now(), fault: window{ts.now().Add(-2 * time.Minute), ts.now()},
			})
			_, stats := callScopeTool(t, ts.logStats(), json.RawMessage(fmt.Sprintf(`{"selector":%q,"lookback_minutes":2}`, selector)))
			var services []logStatsService
			if err := json.Unmarshal(stats["services"], &services); err != nil || len(services) != len(want) {
				t.Fatalf("service counts: %s, %v", stats["services"], err)
			}
			byService := make(map[string]logStatsService)
			for _, s := range services {
				byService[s.Service] = s
			}
			_, query := callScopeTool(t, ts.queryLogQL(), json.RawMessage(fmt.Sprintf(`{"query":%q,"lookback_minutes":2}`, selector)))
			_, samples := callScopeTool(t, ts.logSamples(), json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
			for tool, raw := range map[string]json.RawMessage{"query_logql": query["lines"], "log_samples": samples["lines"]} {
				var lines []logSampleLine
				if err := json.Unmarshal(raw, &lines); err != nil || len(lines) != len(want) {
					t.Fatalf("%s lines: %s, %v", tool, raw, err)
				}
				seen := make(map[string]bool)
				for _, line := range lines {
					expected, ok := want[line.Line]
					if !ok || seen[line.Line] || line.Service != expected.service || line.Level != expected.level || line.TraceID != expected.trace {
						t.Errorf("%s attribution: %+v, want %+v", tool, line, expected)
					}
					seen[line.Line] = true
					service := line.Service
					if service == "" {
						service = "(无 service_name)"
					}
					if s := byService[service]; s.Count != 1 || s.Levels[line.Level] != 1 {
						t.Errorf("%s disagrees with log_stats: %+v vs %+v", tool, line, s)
					}
				}
			}
		})
	}
}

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

		_, err = toolNamed(t, tools, "query_promql").Run(ctx, viewer, json.RawMessage(`{"query":"up","lookback_minutes":50000}`))
		wantUserError(t, err, "时间范围不能超过 31 天")

		_, err = toolNamed(t, tools, "query_traces").Run(ctx, viewer, json.RawMessage(`{}`))
		wantUserError(t, err, "没有配置 Tempo 的地址")
	})
}
