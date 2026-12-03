package telemetry

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/rca"
	"picus/internal/rcaeval"
)

func TestRCAMetricSeriesBudgetCompleteness(t *testing.T) {
	start, end := fixedNow.Add(-10*time.Minute), fixedNow
	var request, failure, latency []model.SamplePair
	for at := start.Add(-time.Hour); !at.After(end); at = at.Add(15 * time.Second) {
		errors, p99 := 0.1, 0.05
		if !at.Before(start) {
			errors, p99 = 8, 0.5
		}
		stamp := model.TimeFromUnix(at.Unix())
		request = append(request, model.SamplePair{Timestamp: stamp, Value: 20})
		failure = append(failure, model.SamplePair{Timestamp: stamp, Value: model.SampleValue(errors)})
		latency = append(latency, model.SamplePair{Timestamp: stamp, Value: model.SampleValue(p99)})
	}
	var baseline []RCAMetric
	for _, tc := range []struct {
		name, extraService string
		warnings           []string
	}{
		{name: "baseline"},
		{name: "unrelated trim", extraService: "noise"},
		{name: "store warning", warnings: []string{"partial response"}},
		{name: "alert trim", extraService: "payments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := func() model.Matrix {
				var matrix model.Matrix
				if tc.extraService != "" {
					for i := 0; i < rcaMaxMetricSeries; i++ {
						matrix = append(matrix, &model.SampleStream{
							Metric: model.Metric{"service": model.LabelValue(tc.extraService), "service_namespace": model.LabelValue(fmt.Sprint(i))},
							Values: request[:1],
						})
					}
				}
				return matrix
			}
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				q := r.FormValue("query")
				if r.URL.Path != "/api/v1/query_range" {
					fmt.Fprint(w, promVector())
					return
				}
				matrix := model.Matrix{}
				var warnings []string
				if strings.Contains(q, "rate(traces_spanmetrics_") {
					values := request
					switch {
					case strings.HasPrefix(q, "histogram_quantile"):
						values = latency
					case strings.Contains(q, traceErrors):
						values = failure
					default:
						matrix, warnings = extra(), tc.warnings
					}
					matrix = append(matrix, &model.SampleStream{Metric: model.Metric{"service": "payments"}, Values: values})
				}
				writeRCATestMatrix(w, matrix, warnings)
			}))
			defer prom.Close()
			body := fetchRCATestAnomalies(t, prom.URL, start, end)
			payments := slices.IndexFunc(body.Services, func(o RCAObject) bool { return o.Name == "payments" })
			if payments < 0 {
				t.Fatal("alert service missing")
			}
			metrics := body.Services[payments].Metrics[1:]
			switch tc.name {
			case "baseline":
				baseline = metrics
				for _, metric := range metrics {
					if metric.Onset.Status != rca.StatusAnomalous {
						t.Fatalf("baseline fixture did not produce an anomaly: %+v", metric)
					}
				}
			case "unrelated trim":
				if !body.RequestsComplete || !reflect.DeepEqual(metrics, baseline) || body.Budget.Series != rcaMaxMetricSeries {
					t.Fatalf("unrelated series changed the alert verdict: %+v, budget = %+v", metrics, body.Budget)
				}
			default:
				if body.RequestsComplete || metrics[0].Onset.Status != rca.StatusMissing || metrics[1].Onset.Status != rca.StatusMissing {
					t.Fatalf("incomplete requests yielded a verdict: %+v", metrics)
				}
			}

			query := rcaMetricQuery{id: "requests", matrix: extra(), upstream: len(tc.warnings) > 0}
			query.matrix = append(query.matrix, &model.SampleStream{Metric: model.Metric{"service": "payments"}})
			queries := []rcaMetricQuery{query}
			rcaTrimMetrics(&RCABudget{}, queries, "payments", nil)
			q := &queries[0]
			if (q.trimmed["payments"] > 0) != (tc.name == "alert trim") ||
				q.incompleteFor("payments") != (tc.name == "alert trim" || tc.name == "store warning") ||
				q.incompleteFor("unknown") != (tc.name == "store warning") {
				t.Fatalf("trimmed = %v, upstream = %v", q.trimmed, q.upstream)
			}
		})
	}
}

func TestRCAFocusLimitsHeavyQueries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		services   int
		graphFails bool
		focus      bool
	}{
		{name: "at threshold", services: rcaFocusAbove},
		{name: "above threshold", services: rcaFocusAbove + 1, focus: true},
		{name: "failed graph", services: rcaFocusAbove + 1, graphFails: true},
		{name: "empty graph"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var checked atomic.Int32
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				q := r.FormValue("query")
				if r.URL.Path != "/api/v1/query_range" {
					fmt.Fprint(w, promVector())
					return
				}
				matrix := model.Matrix{}
				switch {
				case strings.Contains(q, "rate(traces_service_graph_request_total[") && strings.HasPrefix(q, "sum by (client, server,"):
					if tc.graphFails {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					edge := func(client, server string) {
						matrix = append(matrix, &model.SampleStream{Metric: model.Metric{
							"client": model.LabelValue(client), "server": model.LabelValue(server),
						}})
					}
					if tc.services > 0 {
						edge("gateway", "payments")
						edge("payments", "db.v2")
						edge("external", "gateway")
						for i := 0; i < tc.services-4; i++ {
							edge("external", fmt.Sprintf("noise-%d", i))
						}
					}
				case strings.HasPrefix(q, "sum by (service,") && strings.Contains(q, "rate(traces_spanmetrics_calls_total{") && !strings.Contains(q, traceErrors):
					checked.Add(1)
					matcher := ""
					if tc.focus {
						matcher = `,service=~"db\\.v2|gateway|payments"`
					}
					want := "rate(traces_spanmetrics_calls_total{" + traceInboundKinds + matcher + "}[60s])"
					if !strings.Contains(q, want) {
						t.Errorf("request query = %s, want %s", q, want)
					}
				}
				writeRCATestMatrix(w, matrix, nil)
			}))
			defer prom.Close()
			body := fetchRCATestAnomalies(t, prom.URL, fixedNow.Add(-10*time.Minute), fixedNow)
			if checked.Load() != 1 || body.Budget.Queries > rcaMaxMetricQueries {
				t.Fatalf("query count = %d, budget = %+v", checked.Load(), body.Budget)
			}
			if tc.focus {
				want := fmt.Sprintf("已分析 3 个相关对象，其余 %d 个未取数", tc.services-3)
				if !slices.Contains(body.Budget.Incomplete, want) {
					t.Fatalf("missing %q in %v", want, body.Budget.Incomplete)
				}
				i := slices.IndexFunc(body.Services, func(o RCAObject) bool { return o.Name == "external" })
				if i < 0 || slices.ContainsFunc(body.Services[i].Metrics, func(m RCAMetric) bool { return m.Onset.Status != rca.StatusMissing }) {
					t.Fatalf("omitted upstream object did not stay unknown: %+v", body.Services)
				}
			}
		})
	}
}

func TestRCAAlternateSpanDialectRespectsQueryBudget(t *testing.T) {
	const tempo = "traces_spanmetrics_calls_total"
	const collector = "traces_span_metrics_calls_total"
	start, end := fixedNow.Add(-10*time.Minute), fixedNow
	var times []time.Time
	var steady, fast, slow []float64
	for at := start.Add(-time.Hour); !at.After(end); at = at.Add(15 * time.Second) {
		i := float64(len(times))
		times = append(times, at)
		steady, fast, slow = append(steady, i*300), append(fast, i*900), append(slow, i*150)
	}
	span := func(metric, label, name string, values []float64) rcaeval.Samples {
		return rcaeval.Samples{Labels: []string{"__name__", metric, label, name, "span_kind", "SPAN_KIND_SERVER",
			"service_namespace", "shop", "deployment_environment", "prod"}, Times: times, Values: values}
	}
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("host=%v", full), func(t *testing.T) {
			input := []rcaeval.Samples{
				span(tempo, "service", "payments", steady),
				span(collector, "service_name", "payments", fast),
				span(collector, "service_name", "ledger", slow),
				{Labels: []string{"__name__", "traces_service_graph_request_total", "client", "payments", "server", "ledger"},
					Times: times, Values: steady},
			}
			if full {
				input = append(input, rcaeval.Samples{Labels: []string{"__name__", "node_cpu_seconds_total", "instance", "host-a", "mode", "idle"},
					Times: times, Values: steady})
			}
			evaluator := rcaeval.PrometheusOf(input...)
			var issued, altIssued atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/query_range" {
					issued.Add(1)
					if strings.Contains(r.FormValue("query"), collector) {
						altIssued.Add(1)
					}
				}
				evaluator.ServeHTTP(w, r)
			}))
			defer server.Close()
			result := fetchRCATestAnomalies(t, server.URL, start, end)
			if int(issued.Load())+4 != result.Budget.Queries || result.Budget.Queries > rcaMaxMetricQueries {
				t.Fatalf("issued %d range queries, budget = %+v", issued.Load(), result.Budget)
			}
			skipped := slices.ContainsFunc(result.Budget.Incomplete, func(note string) bool {
				return strings.Contains(note, "已跳过备用 Span 方言")
			})
			if (altIssued.Load() == 0) != full || skipped != full {
				t.Fatalf("issued %d alt queries, full budget = %v, notes = %v", altIssued.Load(), full, result.Budget.Incomplete)
			}
			for _, service := range result.Services {
				rps := service.Metrics[0]
				wantRPS, wantCounter := 20.0, tempo
				if service.Name == "ledger" {
					wantCounter = "traces_service_graph_request_total"
					if !full {
						wantRPS, wantCounter = 10, collector
					}
				}
				if rps.Onset.Baseline == nil || !strings.Contains(rps.Query, wantCounter) {
					t.Errorf("%s missing baseline or counter %s: %+v", service.Name, wantCounter, rps)
				} else if rate := *rps.Onset.Baseline; math.Abs(rate-wantRPS) > 1e-9 {
					t.Errorf("%s baseline = %v, want %v", service.Name, rate, wantRPS)
				}
			}
			if len(result.Services) != 2 {
				t.Fatalf("services = %+v", result.Services)
			}
		})
	}
}

func writeRCATestMatrix(w http.ResponseWriter, matrix model.Matrix, warnings []string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success", "warnings": warnings,
		"data": map[string]any{"resultType": "matrix", "result": matrix},
	})
}

func fetchRCATestAnomalies(t *testing.T, source string, start, end time.Time) RCAAnomaliesResponse {
	t.Helper()
	rec := call(newModule(source, "", "").rcaAnomalies,
		fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=payments&start=%d&end=%d", start.Unix(), end.Unix()))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var body RCAAnomaliesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}
