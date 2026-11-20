package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/rca"
	"picus/internal/rcaeval"
)

func TestRCAScopeConflicts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		observed []RCAScope
		want     []RCAScope
	}{
		{"different environments", []RCAScope{{Environment: "staging"}, {Environment: "prod"}}, []RCAScope{{Environment: "prod"}, {Environment: "staging"}}},
		{"different namespaces", []RCAScope{{Namespace: "b"}, {Namespace: "a"}}, []RCAScope{{Namespace: "a"}, {Namespace: "b"}}},
		{"missing environment", []RCAScope{{Namespace: "a"}, {Namespace: "a", Environment: "prod"}}, nil},
		{"no comparable dimension", []RCAScope{{Namespace: "a"}, {Environment: "prod"}}, nil},
		{"deduplicate and keep partial scopes", []RCAScope{{Namespace: "b"}, {}, {Namespace: "a"}, {Environment: "prod"}, {Namespace: "a"}}, []RCAScope{{Environment: "prod"}, {Namespace: "a"}, {Namespace: "b"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []RCAScopeConflict
			if tc.want != nil {
				want = []RCAScopeConflict{{Service: "ledger", Scopes: tc.want}, {Service: "payments", Scopes: tc.want}}
			}
			got := rcaScopeConflicts(map[string][]RCAScope{"payments": tc.observed, "ledger": tc.observed})
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("conflicts = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRCAAnomaliesScopeConflict(t *testing.T) {
	prod := RCAScope{Namespace: "shop", Environment: "prod"}
	staging := RCAScope{Namespace: "shop", Environment: "staging"}
	for _, tc := range []struct {
		name         string
		scopes       []RCAScope
		baselineOnly bool
		rejectScopes bool
		want         []RCAScopeConflict
	}{
		{name: "two environments", scopes: []RCAScope{prod, staging}, want: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, staging}}}},
		{name: "staging in baseline only", scopes: []RCAScope{prod, staging}, baselineOnly: true, want: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, staging}}}},
		{name: "one environment", scopes: []RCAScope{prod}},
		{name: "no scope labels", scopes: []RCAScope{{}}},
		{name: "partial scope", scopes: []RCAScope{{Namespace: "shop"}, prod}},
		{name: "scope query failed", scopes: []RCAScope{prod, staging}, rejectScopes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := fixedNow
			start := end.Add(-10 * time.Minute)
			var times []time.Time
			var traffic, errors, surge []float64
			for at := start.Add(-time.Hour); !at.After(end); at = at.Add(15 * time.Second) {
				i := len(times)
				times = append(times, at)
				traffic = append(traffic, float64(i*300))
				errors = append(errors, float64(i))
				faultTicks := max(0, int(at.Sub(start)/(15*time.Second)))
				surge = append(surge, float64(i+faultTicks*150))
			}
			data := []rcaeval.Samples{
				{Labels: []string{"__name__", "node_cpu_seconds_total", "instance", "host-a", "mode", "idle"}, Times: times, Values: traffic},
				{Labels: []string{"__name__", "process_memory_usage_bytes", "service_name", "payments"}, Times: times, Values: traffic},
			}
			for _, scope := range tc.scopes {
				labels := []string{"__name__", "traces_spanmetrics_calls_total", "service", "payments", "span_kind", "SPAN_KIND_SERVER"}
				edge := []string{"__name__", "traces_service_graph_request_total", "client", "payments", "server", "ledger"}
				if scope.Namespace != "" {
					labels = append(labels, "service_namespace", scope.Namespace)
					edge = append(edge, "client_service_namespace", scope.Namespace, "server_service_namespace", scope.Namespace)
				}
				failures := errors
				if scope.Environment != "" {
					labels = append(labels, "deployment_environment", scope.Environment)
					edge = append(edge, "client_deployment_environment", scope.Environment, "server_deployment_environment", scope.Environment)
				}
				if scope == prod || len(tc.scopes) == 1 {
					failures = surge
				}
				n := len(times)
				if tc.baselineOnly && scope == staging {
					n = slices.Index(times, start.Add(-10*time.Minute))
				}
				data = append(data,
					rcaeval.Samples{Labels: append(slices.Clone(labels), "status_code", "STATUS_CODE_UNSET"), Times: times[:n], Values: traffic[:n]},
					rcaeval.Samples{Labels: append(slices.Clone(labels), "status_code", "STATUS_CODE_ERROR"), Times: times[:n], Values: failures[:n]},
					rcaeval.Samples{Labels: edge, Times: times[:n], Values: traffic[:n]},
				)
			}
			evaluator := rcaeval.PrometheusOf(data...)
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.rejectScopes && r.URL.Path == "/api/v1/query_range" && strings.Contains(r.FormValue("query"), "group by (service, service_namespace,") {
					http.Error(w, "scope query rejected", http.StatusServiceUnavailable)
					return
				}
				evaluator.ServeHTTP(w, r)
			}))
			defer prom.Close()
			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies,
				fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=payments&start=%d&end=%d", start.Unix(), end.Unix()))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var got RCAAnomaliesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if _, present := decode(t, rec)["ambiguous"]; present != (tc.want != nil) || !reflect.DeepEqual(got.Ambiguous, tc.want) {
				t.Errorf("ambiguous = %+v (present %v), want %+v", got.Ambiguous, present, tc.want)
			}
			if !slices.ContainsFunc(got.Services, func(obj RCAObject) bool { return obj.Name == "payments" }) {
				t.Errorf("payments missing from services: %+v", got.Services)
			}
			if got.Budget.Queries > rcaMaxMetricQueries || slices.Contains(got.Budget.Incomplete, "指标查询次数达到上限") {
				t.Errorf("scope query exceeded the shared budget: %+v", got.Budget)
			}
			if got.Budget.Queries != 26 {
				t.Errorf("the host fixture should exercise all 26 queries: %+v", got.Budget)
			}
			if slices.ContainsFunc(got.Missing, func(note string) bool { return strings.HasPrefix(note, "scopes：") }) {
				t.Errorf("optional scope query added a missing note: %v", got.Missing)
			}
		})
	}
}

func scopeTestBatch(attrs ...string) otlpResourceSpans {
	var batch otlpResourceSpans
	for i := 0; i < len(attrs); i += 2 {
		value := attrs[i+1]
		batch.Resource.Attributes = append(batch.Resource.Attributes, otlpAttr{Key: attrs[i], Value: otlpValue{StringValue: &value}})
	}
	return batch
}

func TestRCATraceScopes(t *testing.T) {
	batches := []otlpResourceSpans{
		scopeTestBatch("service.name", "payments", "service.namespace", "shop", "deployment.environment", "ignored", "deployment.environment.name", "prod"),
		scopeTestBatch("service.name", "payments", "service.namespace", "shop", "deployment.environment", "staging", "deployment.environment.name", ""),
	}
	want := map[string][]RCAScope{"payments": {{Namespace: "shop", Environment: "prod"}, {Namespace: "shop", Environment: "staging"}}}
	var raw otlpTrace
	raw.Trace.ResourceSpans = batches
	for _, legacy := range []bool{false, true} {
		if legacy {
			raw = otlpTrace{Batches: batches}
		}
		got := map[string][]RCAScope{}
		rcaTraceScopes(raw, activeServiceScope(), got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("legacy envelope %v: scopes = %+v, want %+v", legacy, got, want)
		}
	}
}

func TestRCATracesScopeConflict(t *testing.T) {
	end := fixedNow
	start := end.Add(-10 * time.Minute)
	options := rca.DefaultOnsetOptions()
	prod := start.Add(time.Minute)
	staging := start.Add(-options.Backtrack - options.Sustain - 2*time.Minute)
	type traceRef struct {
		ID       string `json:"traceID"`
		Start    string `json:"startTimeUnixNano"`
		Duration int    `json:"durationMs"`
	}
	type trace struct {
		id, env, status string
		at              time.Time
	}
	traces := []trace{
		{fmt.Sprintf("%032x", 1), "prod", "STATUS_CODE_ERROR", prod},
		{fmt.Sprintf("%032x", 2), "staging", "STATUS_CODE_OK", staging},
	}
	tempo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/search":
			q := r.URL.Query()
			from, _ := strconv.ParseInt(q.Get("start"), 10, 64)
			to, _ := strconv.ParseInt(q.Get("end"), 10, 64)
			var refs []traceRef
			for _, tr := range traces {
				if sec := tr.at.Unix(); sec >= from && sec < to {
					refs = append(refs, traceRef{tr.id, strconv.FormatInt(tr.at.UnixNano(), 10), 100})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string][]traceRef{"traces": refs})
		case strings.HasPrefix(r.URL.Path, "/api/v2/traces/"):
			for _, tr := range traces {
				if r.URL.Path != "/api/v2/traces/"+tr.id {
					continue
				}
				batch := scopeTestBatch("service.name", "payments", "service.namespace", "shop", "deployment.environment.name", tr.env)
				span := otlpSpan{TraceID: tr.id, SpanID: "0000000000000001", Kind: "SPAN_KIND_SERVER", Name: "POST /pay",
					StartTimeUnixNano: flexStr(strconv.FormatInt(tr.at.UnixNano(), 10)),
					EndTimeUnixNano:   flexStr(strconv.FormatInt(tr.at.Add(100*time.Millisecond).UnixNano(), 10))}
				span.Status.Code = flexStr(tr.status)
				batch.ScopeSpans = append(batch.ScopeSpans, struct {
					Spans []otlpSpan `json:"spans"`
				}{Spans: []otlpSpan{span}})
				var raw otlpTrace
				raw.Trace.ResourceSpans = []otlpResourceSpans{batch}
				_ = json.NewEncoder(w).Encode(raw)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tempo.Close()
	rec := call(newModule(closedServerURL(), closedServerURL(), tempo.URL).rcaTraces,
		fmt.Sprintf("/api/v1/telemetry/rca/traces?service=payments&start=%d&end=%d", start.Unix(), end.Unix()))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got RCATracesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{{Namespace: "shop", Environment: "prod"}, {Namespace: "shop", Environment: "staging"}}}}
	if !reflect.DeepEqual(got.Ambiguous, want) || got.Failed != 1 || got.Normal != 1 || got.Sampling.Fetched != 2 {
		t.Fatalf("want a conflict from one failed and one baseline trace: %s", rec.Body.String())
	}
}
