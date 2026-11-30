package telemetry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/rcaeval"
)

func TestServiceDiscoveryAcrossTraceDialects(t *testing.T) {
	tests := []struct {
		name, calls, duration, graph, serviceLabel, statusLabel string
		milliseconds                                            bool
	}{
		{"Tempo", "traces_spanmetrics_calls_total", "traces_spanmetrics_latency_bucket", "traces_service_graph_request_total", "service", "status_code", false},
		{"Collector", "traces_span_metrics_calls_total", "traces_span_metrics_duration_milliseconds_bucket", "service_graph_request_total", "service_name", "otel_status_code", true},
		{"Legacy duration", "calls_total", "duration_milliseconds_bucket", "otel_traces_service_graph_request_total", "service_name", "status_code", true},
		{"Legacy latency", "calls_total", "latency_bucket", "traces_service_graph_request_total", "service", "status_code", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var probes atomic.Int32
			failed := strings.TrimSuffix(tc.graph, "_total") + "_failed_total"
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = r.ParseForm()
				q := r.Form.Get("query")
				switch r.URL.Path {
				case "/api/v1/labels":
					if !slices.Contains(r.Form["match[]"], tc.calls) {
						t.Errorf("counter label probe = %v", r.Form["match[]"])
					}
					fmt.Fprintf(w, `{"status":"success","data":[%q,%q,"span_kind"]}`, tc.serviceLabel, tc.statusLabel)
				case "/api/v1/query_range":
					fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
				case "/api/v1/query":
					result := promVector()
					api := func(value float64) string { return promSample(value, tc.serviceLabel, "api") }
					worker := func(value float64) string { return promSample(value, tc.serviceLabel, "worker") }
					switch {
					case strings.HasPrefix(q, traceProbePrefix):
						probes.Add(1)
						result = promVector(promSample(1, "__name__", tc.calls), promSample(1, "__name__", tc.duration),
							promSample(1, "__name__", tc.graph), promSample(1, "__name__", failed))
					case strings.Contains(q, tc.graph+"["):
						result = promVector(promSample(2, "client", "api", "server", "worker"))
					case strings.HasPrefix(q, "histogram_quantile") && strings.Contains(q, tc.duration+"{"):
						latency := 0.25
						if tc.milliseconds {
							latency *= 1000
						}
						if strings.HasSuffix(q, " / 1000") {
							latency /= 1000
						}
						result = promVector(api(latency))
					case strings.Contains(q, "("+tc.calls+"{") && strings.Contains(q, "by ("+tc.serviceLabel+","):
						switch {
						case strings.HasPrefix(q, "group by"):
							result = promVector(api(1), worker(1))
						case strings.Contains(q, "timestamp("):
							result = promVector(api(fresh.lastSample), worker(fresh.lastSample))
						case strings.HasPrefix(q, "sum by"):
							result = promVector(api(10))
							if strings.Contains(q, tc.statusLabel+`=~"`) && strings.Contains(q, "|Error|") {
								result = promVector(api(0.2))
							}
						}
					}
					fmt.Fprint(w, result)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(prom.Close)
			m := newModule(prom.URL, "", "")
			items := getServices(t, m).Items
			if len(items) != 2 || items[0].Name != "api" || items[0].Status != statusDegraded || items[1].Name != "worker" || items[1].Status != statusIdle {
				t.Fatalf("services = %+v", items)
			}
			api := items[0]
			if api.RPS == nil || *api.RPS != 10 || api.ErrorRate == nil || *api.ErrorRate != 0.02 || api.P99 == nil || *api.P99 != 0.25 {
				t.Fatalf("API metrics = %+v", api)
			}
			if len(api.Dependencies) != 1 || api.Dependencies[0].Name != "worker" {
				t.Fatalf("dependencies = %+v", api.Dependencies)
			}
			edges, err := m.ServiceGraph(t.Context(), time.Minute)
			if err != nil || len(edges) != 1 || edges[0].Client != "api" || edges[0].Server != "worker" || !edges[0].Traffic {
				t.Fatalf("edges = %+v, %v", edges, err)
			}
			if n := probes.Load(); n != 1 {
				t.Fatalf("metric probes = %d, want 1", n)
			}
		})
	}
}

func TestTraceDialectSwitchesWhenTempoLeavesTheRecentWindow(t *testing.T) {
	const tempo = "traces_spanmetrics_calls_total"
	const collector = "traces_span_metrics_calls_total"
	evaluator := rcaeval.PrometheusOf(
		rcaeval.Samples{Labels: []string{"__name__", tempo, "service", "app"}, Times: []time.Time{fixedNow.Add(-65 * time.Minute)}, Values: []float64{1}},
		rcaeval.Samples{Labels: []string{"__name__", collector, "service_name", "app"}, Times: []time.Time{fixedNow.Add(-15 * time.Minute)}, Values: []float64{1}},
	)
	prom := httptest.NewServer(evaluator)
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	now := fixedNow.Add(-50 * time.Minute)
	m.now = func() time.Time { return now }
	client, source, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	out := m.traceMetricProbe(t.Context(), client, source)
	if out.span.requests != tempo || time.Until(m.traceProbe.expires) < 9*time.Minute || time.Until(m.traceProbe.expires) > 10*time.Minute {
		t.Fatalf("initial dialect = %+v, expiry = %v", out, m.traceProbe.expires)
	}
	now = fixedNow.Add(-10 * time.Minute)
	m.traceProbe.expires = time.Time{}
	if got := m.traceMetricProbe(t.Context(), client, source); got.span.requests != tempo {
		t.Fatalf("both dialects have samples: %+v", got)
	}
	now = fixedNow
	if got := m.traceMetricProbe(t.Context(), client, source); got.span.requests != tempo {
		t.Fatalf("ten-minute cache was bypassed: %+v", got)
	}
	m.traceProbe.expires = time.Time{}
	if got := m.traceMetricProbe(t.Context(), client, source); got.span.requests != collector || got.service != "service_name" {
		t.Fatalf("after Tempo samples age out: %+v", got)
	}
}

func TestRCAQueriesUseCollectorLabelsAndSeconds(t *testing.T) {
	const calls = "traces_span_metrics_calls_total"
	const duration = "traces_span_metrics_duration_milliseconds_bucket"
	const graph = "service_graph_request_total"
	const graphClient = "service_graph_request_client_bucket"
	var times []time.Time
	var counts []float64
	for i := 0; i < 25; i++ {
		times = append(times, fixedNow.Add(time.Duration(i-24)*15*time.Second))
		counts = append(counts, float64(30*i))
	}
	counter := func(metric string, dims ...string) rcaeval.Samples {
		return rcaeval.Samples{Labels: append([]string{"__name__", metric}, dims...), Times: times, Values: counts}
	}
	span := []string{"service_name", "checkout", "span_kind", "Server", "status_code", "Error", "deployment_environment", "prod"}
	prom := httptest.NewServer(rcaeval.PrometheusOf(
		counter(calls, span...), counter(duration, append(slices.Clone(span), "le", "500")...),
		counter(duration, append(slices.Clone(span), "le", "+Inf")...),
		counter(graph, "client", "checkout", "server", "payments"),
		counter(graphClient, "client", "checkout", "server", "payments", "le", "+Inf"),
	))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	client, source, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	trace := m.traceMetricProbe(t.Context(), client, source)
	for _, q := range activeDialects.Load().rcaQueries(nil, nil, trace) {
		switch q.id {
		case "p99", "failures":
			v, _, err := m.instantVector(t.Context(), client, q.query, fixedNow)
			if err != nil || len(v) != 1 || v[0].Metric["service_name"] != "checkout" {
				t.Fatalf("%s: samples = %v, err = %v; query %s", q.id, v, err, q.query)
			}
			want := 2.0
			if q.id == "p99" {
				want = 0.495
			}
			if got := float64(v[0].Value); got < want-0.0001 || got > want+0.0001 {
				t.Fatalf("%s = %v, want %v", q.id, got, want)
			}
		case "edge_requests":
			if !strings.Contains(q.query, "rate("+graph+"[") {
				t.Errorf("graph request query = %s", q.query)
			}
		case "incoming_p99", "client_p99":
			if !strings.Contains(q.query, "rate("+graphClient+"[") {
				t.Errorf("%s query = %s", q.id, q.query)
			}
		}
	}
}

func TestLokiServiceLabelDrivesDiscoveryAndLogResults(t *testing.T) {
	var probes atomic.Int32
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/loki/api/v1/labels":
			probes.Add(1)
			fmt.Fprint(w, `{"status":"success","data":["job","app","pod"]}`)
		case "/loki/api/v1/label/app/values":
			result := `["checkout"]`
			if r.URL.Query().Has("query") {
				result = "[]"
			}
			fmt.Fprintf(w, `{"status":"success","data":%s}`, result)
		case "/loki/api/v1/series":
			if match := r.URL.Query().Get("match[]"); match != `{app=~".+"}` {
				t.Errorf("stream selector = %q", match)
			}
			fmt.Fprint(w, `{"status":"success","data":[{"app":"checkout","job":"ingest","pod":"checkout-a"}]}`)
		case "/loki/api/v1/query_range":
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"app":"checkout","job":"ingest"},"values":[["1790003599000000000","ready"]]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(loki.Close)
	prom := httptest.NewServer(upOnly())
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, loki.URL, "")
	out := getServices(t, m)
	if len(out.Components) != 1 || out.Components[0].Name != "checkout" || out.Components[0].Runtime != "pod" {
		t.Fatalf("log components = %+v", out.Components)
	}
	now := m.now()
	items, _, err := m.readLogItems(t.Context(), `{app="checkout"}`, timeRange{now.Add(-time.Minute), now}, 10)
	if err != nil || len(items) != 1 || items[0].Service != "checkout" {
		t.Fatalf("log results = %+v, %v", items, err)
	}
	if n := probes.Load(); n != 1 {
		t.Fatalf("Loki label probes = %d, want 1", n)
	}
}
