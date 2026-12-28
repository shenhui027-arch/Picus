package telemetry

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/rcaeval"
)

func TestAPMSpanSourceFollowsServiceAndScope(t *testing.T) {
	const (
		tempo        = "traces_spanmetrics_calls_total"
		otel         = "traces_span_metrics_calls_total"
		otelDuration = "traces_span_metrics_duration_milliseconds_bucket"
		window       = "&start=1790003300&end=1790003600"
	)
	var samples []rcaeval.Samples
	add := func(alt bool, name, namespace, env, endpoint string, rps float64) {
		calls, duration, service, status, bound := tempo, "traces_spanmetrics_latency_bucket", "service", "status_code", "0.25"
		if alt {
			calls, duration, service, status, bound = otel, otelDuration, "service_name", "otel_status_code", "500"
		}
		labels := []string{service, name, "service_namespace", namespace, "deployment_environment", env, "span_kind", "Server"}
		if endpoint != "" {
			labels = append(labels, "span_name", endpoint, "service_instance_id", endpoint+"-1", status, "Error")
		}
		emit := func(metric string, extra ...string) {
			s := rcaeval.Samples{Labels: append(append([]string{"__name__", metric}, labels...), extra...)}
			for i := 0; i <= 20; i++ {
				s.Times = append(s.Times, fixedNow.Add(time.Duration(i-20)*15*time.Second))
				s.Values = append(s.Values, float64(i*15)*rps)
			}
			samples = append(samples, s)
		}
		emit(calls)
		if endpoint != "" {
			emit(duration, "le", bound)
			emit(duration, "le", "+Inf")
		}
	}
	add(false, "api", "shop", "prod", "primary", 10)
	add(true, "api", "shop", "prod", "duplicate", 90)
	add(true, "api", "shop", "test", "secondary", 20)
	add(true, "api", "ops", "prod", "another", 30)
	add(true, "api", "", "", "unlabelled", 40)
	add(false, "sparse", "shop", "prod", "", 5)
	add(true, "sparse", "shop", "prod", "secondary", 90)
	add(false, "idle", "shop", "prod", "primary", 0)
	add(true, "idle", "shop", "prod", "duplicate", 90)
	store := rcaeval.PrometheusOf(samples...)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.FormValue("query")
		if !strings.HasPrefix(query, "label_replace(") {
			store.ServeHTTP(w, r)
			return
		}
		// The repository evaluator lacks label_replace and present_over_time.
		// Parse these requests and only serve data matching the scoped collector.
		w.Header().Set("Content-Type", "application/json")
		expr, err := parser.ParseExpr(query)
		if err != nil {
			t.Errorf("invalid APM query: %v", err)
			fmt.Fprint(w, promVector())
			return
		}
		if strings.Contains(query, `"alternate/requests"`) {
			capability := func(name, environment string) string {
				return promSample(1, "capability", name, "service_namespace", "shop", "deployment_environment", environment)
			}
			fmt.Fprint(w, promVector(capability("primary/requests", "prod"), capability("alternate/endpoints", "test"),
				capability("alternate/latency", "prod"), capability("primary/instances", "test")))
			return
		}
		var scoped bool
		for _, selectors := range parser.ExtractSelectors(expr) {
			labels := map[string]string{}
			for _, matcher := range selectors {
				labels[matcher.Name] = matcher.Value
			}
			if labels["__name__"] != otel && labels["__name__"] != otelDuration {
				continue
			}
			if labels["service_name"] != "api" || labels["deployment_environment"] != "test" || labels["service_namespace"] != "shop" {
				t.Errorf("wrong scope in %v", labels)
				continue
			}
			scoped = true
		}
		switch {
		case !scoped:
			fmt.Fprint(w, promVector())
		case strings.Contains(query, "present_over_time"):
			fmt.Fprint(w, promVector(promSample(1, "capability", "requests"), promSample(1, "capability", "latency")))
		case strings.Contains(query, "histogram_quantile"):
			fmt.Fprint(w, promVector(promSample(475, "day", "0"), promSample(380, "day", "1")))
		default:
			fmt.Fprint(w, promVector(promSample(20, "day", "0"), promSample(10, "day", "1")))
		}
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	read := func(h handlerFunc, path string, target any) {
		t.Helper()
		rec := call(h, apiPrefix+path+window)
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), target) != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	type row struct {
		serviceItem
		Trend [][2]float64 `json:"trend"`
	}
	var list struct {
		Items []row
		Query string `json:"requests_query"`
	}
	read(m.services, "/services?sort=name&page=1", &list)
	expr, err := parser.ParseExpr(list.Query)
	if err != nil || len(parser.ExtractSelectors(expr)) != 2 {
		t.Fatalf("invalid mixed-service Explore query %q: %v", list.Query, err)
	}
	byID := make(map[serviceIdentity]row)
	for _, item := range list.Items {
		byID[serviceIdentity{item.Namespace, item.Environment, item.Name}] = item
	}
	for _, tc := range []struct {
		ns, env, endpoint string
		rps, p99          float64
	}{
		{"shop", "prod", "primary", 10, 247.5},
		{"shop", "test", "secondary", 20, 495},
		{"ops", "prod", "another", 30, 495},
		{"", "", "unlabelled", 40, 495},
	} {
		item := byID[serviceIdentity{tc.ns, tc.env, "api"}]
		if item.RPS == nil || *item.RPS != tc.rps || item.P99Seconds == nil || math.Abs(*item.P99Seconds*1000-tc.p99) > 1e-6 ||
			(item.TraceMetrics["span_requests"] == otel) != (tc.endpoint != "primary") {
			t.Fatalf("list %s: %+v", tc.endpoint, item)
		}
		scope := "?service=api&namespace=" + tc.ns + "&environment=" + tc.env
		for _, mode := range []string{"endpoints", "instances"} {
			var out struct{ Items []apmRow }
			read(m.apmBreakdown, "/apm/"+mode+scope, &out)
			if len(out.Items) != 1 || out.Items[0].RPS == nil || *out.Items[0].RPS != tc.rps ||
				out.Items[0].P99 == nil || math.Abs(*out.Items[0].P99-tc.p99) > 1e-6 ||
				out.Items[0].ErrorRate == nil || *out.Items[0].ErrorRate != 1 {
				t.Fatalf("%s / %s: %+v", tc.endpoint, mode, out)
			}
		}
		var latency struct {
			Series  map[string][][2]float64
			Heatmap []struct {
				Upper *float64 `json:"upper_ms"`
			}
		}
		read(m.apmLatency, "/apm/latency"+scope+"&endpoint="+tc.endpoint+"&summary=1", &latency)
		if got := latency.Series["p99_ms"]; len(got) != 1 || math.Abs(got[0][1]-tc.p99) > 1e-6 ||
			len(latency.Heatmap) != 2 || latency.Heatmap[0].Upper == nil || math.Abs(*latency.Heatmap[0].Upper*0.99-tc.p99) > 1e-6 {
			t.Fatalf("latency %s: %+v", tc.endpoint, latency)
		}
	}
	if sparse := byID[serviceIdentity{"shop", "prod", "sparse"}]; sparse.RPS == nil || *sparse.RPS != 5 ||
		sparse.ErrorRate != nil || sparse.P99Seconds != nil || sparse.Instances != nil || len(sparse.Trend) != 0 {
		t.Fatalf("alternate supplied missing primary evidence: %+v", sparse)
	}
	if idle := byID[serviceIdentity{"shop", "prod", "idle"}]; idle.Status != statusIdle || idle.RPS == nil || *idle.RPS != 0 {
		t.Fatalf("flat primary lost to duplicate counter: %+v", idle)
	}
	var missing struct{ Items []apmRow }
	read(m.apmBreakdown, "/apm/endpoints?service=api&namespace=shop&environment=prod&endpoint=duplicate", &missing)
	if len(missing.Items) != 0 {
		t.Fatalf("endpoint filter changed source: %+v", missing.Items)
	}
	read(m.apmBreakdown, "/apm/endpoints?service=api&environment=test", &missing)
	if len(missing.Items) != 1 || missing.Items[0].Labels["span_name"] != "secondary" {
		t.Fatalf("omitted namespace was treated as empty: %+v", missing.Items)
	}
	const shop = "?service=api&namespace=shop"
	for _, mode := range []string{"endpoints", "instances"} {
		var result struct {
			Items     []apmRow
			Matched   int
			Truncated bool
		}
		read(m.apmBreakdown, "/apm/"+mode+shop, &result)
		if result.Matched != 2 || len(result.Items) != 2 || result.Truncated {
			t.Fatalf("%s mixed scope: %+v", mode, result)
		}
		for i, want := range []struct {
			env, endpoint string
			rps, p99      float64
		}{
			{"test", "secondary", 20, 495}, {"prod", "primary", 10, 247.5},
		} {
			item := result.Items[i]
			if item.Labels["service_namespace"] != "shop" || item.Labels["deployment_environment"] != want.env ||
				(mode == "endpoints" && item.Labels["span_name"] != want.endpoint) ||
				(mode == "instances" && item.Labels["service_instance_id"] != want.endpoint+"-1") ||
				item.RPS == nil || *item.RPS != want.rps || item.P99 == nil || math.Abs(*item.P99-want.p99) > 1e-6 {
				t.Fatalf("%s scope %s: %+v", mode, want.env, item)
			}
		}
		read(m.apmBreakdown, "/apm/"+mode+shop+"&limit=1", &result)
		if result.Matched != 2 || len(result.Items) != 1 || !result.Truncated || result.Items[0].Labels["deployment_environment"] != "test" {
			t.Fatalf("%s ranked before deduplication: %+v", mode, result)
		}
	}
	read(m.apmBreakdown, "/apm/endpoints?service=api&environment=", &missing)
	if len(missing.Items) != 1 || missing.Items[0].Labels["span_name"] != "unlabelled" {
		t.Fatalf("explicit empty scope was treated as omitted: %+v", missing.Items)
	}
	for mode, handler := range map[string]handlerFunc{"latency": m.apmLatency, "baseline": m.apmBaseline, "alert-templates": m.apmAlertTemplates} {
		rec := call(handler, apiPrefix+"/apm/"+mode+shop+window)
		if rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.apm_scope_required" {
			t.Fatalf("%s silently narrowed the mixed scope: %d %s", mode, rec.Code, rec.Body)
		}
	}
	const target = "?service=api&namespace=shop&environment=test"
	var caps struct {
		Status  string            `json:"metrics_status"`
		Trace   map[string]string `json:"trace_metrics"`
		Metrics map[string]bool
	}
	read(m.apmCapabilities, "/apm/capabilities"+shop, &caps)
	if caps.Status != "ok" || !caps.Metrics["requests"] || !caps.Metrics["endpoints"] || caps.Metrics["latency"] || caps.Metrics["instances"] || caps.Trace != nil {
		t.Fatalf("capabilities combined duplicate or unselected sources: %+v", caps)
	}
	read(m.apmCapabilities, "/apm/capabilities"+target, &caps)
	if caps.Status != "ok" || !caps.Metrics["requests"] || !caps.Metrics["latency"] || caps.Trace["span_requests"] != otel || caps.Trace["duration_unit"] != "ms" {
		t.Fatalf("capabilities = %+v", caps)
	}
	var standalone struct{ Items []apmBaselineRow }
	var summary struct{ Baseline []apmBaselineRow }
	read(m.apmBaseline, "/apm/baseline"+target, &standalone)
	read(m.apmLatency, "/apm/latency"+target+"&summary=1&baseline=1", &summary)
	for _, rows := range [][]apmBaselineRow{standalone.Items, summary.Baseline} {
		if len(rows) != 3 || rows[0].Current == nil || *rows[0].Current != 20 || rows[2].Current == nil || *rows[2].Current != 475 ||
			rows[2].Mean == nil || *rows[2].Mean != 380 || rows[2].Samples != 1 {
			t.Fatalf("baseline = %+v", rows)
		}
	}
}

func TestAPMProbeFailureIsNotIdle(t *testing.T) {
	for _, failure := range []string{"catalog", "labels", "scope", "partial scope", "empty"} {
		t.Run(failure, func(t *testing.T) {
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				query := r.FormValue("query")
				switch {
				case strings.HasPrefix(query, traceProbePrefix):
					if failure == "catalog" {
						http.Error(w, "probe unavailable", http.StatusServiceUnavailable)
						return
					}
					fmt.Fprint(w, promVector(promSample(1, "__name__", "traces_spanmetrics_calls_total"),
						promSample(1, "__name__", "traces_span_metrics_calls_total")))
				case r.URL.Path == "/api/v1/labels":
					if failure == "labels" {
						http.Error(w, "label probe unavailable", http.StatusServiceUnavailable)
						return
					}
					fmt.Fprint(w, `{"status":"success","data":["service","status_code"]}`)
				case strings.Contains(query, "last_over_time") && failure == "scope":
					http.Error(w, "service probe unavailable", http.StatusServiceUnavailable)
				case strings.Contains(query, "last_over_time") && failure == "partial scope":
					fmt.Fprint(w, strings.TrimSuffix(promVector(), "}")+`,"warnings":["partial"]}`)
				case r.URL.Path == "/api/v1/query_range":
					fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
				default:
					fmt.Fprint(w, promVector())
				}
			}))
			defer prom.Close()
			m := newModule(prom.URL, "", "")
			for mode, handler := range map[string]handlerFunc{
				"endpoints": m.apmBreakdown, "latency": m.apmLatency, "baseline": m.apmBaseline, "capabilities": m.apmCapabilities,
			} {
				rec := call(handler, apiPrefix+"/apm/"+mode+"?service=api")
				body := decode(t, rec)
				if failure != "empty" {
					if rec.Code != http.StatusBadGateway || body["code"] == nil || body["metrics_status"] == "ok" {
						t.Fatalf("%s reported a probe failure as data: %d %s", mode, rec.Code, rec.Body)
					}
				} else if rec.Code != http.StatusOK || (mode == "endpoints" && body["total"] != float64(0)) ||
					(mode == "capabilities" && body["metrics_status"] != "ok") {
					t.Fatalf("%s empty result: %d %s", mode, rec.Code, rec.Body)
				}
			}
		})
	}
}
