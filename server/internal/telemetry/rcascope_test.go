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

func TestRCATracePropagatesFailureThroughUnsetBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		attributes   map[string]string
		want         rca.SpanStatus
	}{
		{"unset", "unset", nil, rca.SpanUnknown},
		{"explicit ok", "ok", nil, rca.SpanSucceeded},
		{"http completed", "unset", map[string]string{"http.response.status_code": "404"}, rca.SpanSucceeded},
		{"grpc ok", "unset", map[string]string{"rpc.grpc.status_code": "0"}, rca.SpanSucceeded},
		{"grpc not found", "unset", map[string]string{"rpc.grpc.status_code": "5"}, rca.SpanSucceeded},
		{"grpc unavailable", "unset", map[string]string{"rpc.grpc.status_code": "14"}, rca.SpanFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := traceView{Spans: []spanView{
				{SpanID: "1", Service: "gateway", Kind: "server", Status: "unset", Attributes: map[string]string{"http.response.status_code": "500"}},
				{SpanID: "2", ParentID: "1", Service: "checkout", Kind: "server", Status: tc.status, Attributes: tc.attributes},
				{SpanID: "3", ParentID: "2", Service: "checkout", Kind: "client", Status: "error", Attributes: map[string]string{"db.system": "mysql", "db.name": "orders"}},
			}}
			trace := rcaTraceFromView(view)
			if trace.Spans[1].Status != tc.want || classifyRCATrace(view) != rca.SpanFailed {
				t.Fatalf("span statuses = %+v", trace.Spans)
			}
			got := rca.TerminalErrors(trace)
			if tc.want == rca.SpanSucceeded {
				if len(got) != 2 || got[0].Object() != "gateway" || got[0].Side || got[1].Object() != "orders" || !got[1].Side {
					t.Fatalf("successful boundary did not handle the child error: %+v", got)
				}
			} else if len(got) != 1 || got[0].Object() != "orders" || got[0].Side {
				t.Fatalf("database failure did not reach the gateway: %+v", got)
			}
		})
	}
}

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
		environment  string
		baselineOnly bool
		rejectScopes bool
		want         []RCAScopeConflict
		resolved     []RCAScopeConflict
	}{
		{name: "two environments", scopes: []RCAScope{prod, staging}, want: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, staging}}}},
		{name: "two environments resolved", scopes: []RCAScope{prod, staging}, environment: "prod",
			resolved: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, staging}}}},
		{name: "staging in baseline only", scopes: []RCAScope{prod, staging}, baselineOnly: true, want: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, staging}}}},
		{name: "one environment", scopes: []RCAScope{prod}},
		{name: "one environment requested", scopes: []RCAScope{prod}, environment: "prod"},
		{name: "namespace conflict remains", scopes: []RCAScope{prod, {Namespace: "store", Environment: "prod"}, staging}, environment: "prod",
			want: []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{prod, {Namespace: "store", Environment: "prod"}}}}},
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
			path := fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=payments&start=%d&end=%d", start.Unix(), end.Unix())
			if tc.environment != "" {
				path += "&environment=" + tc.environment
			}
			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies, path)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var got RCAAnomaliesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			body := decode(t, rec)
			if _, present := body["ambiguous"]; present != (tc.want != nil) || !reflect.DeepEqual(got.Ambiguous, tc.want) {
				t.Errorf("ambiguous = %+v (present %v), want %+v", got.Ambiguous, present, tc.want)
			}
			if _, present := body["resolved"]; present != (tc.resolved != nil) || !reflect.DeepEqual(got.Resolved, tc.resolved) {
				t.Errorf("resolved = %+v (present %v), want %+v", got.Resolved, present, tc.resolved)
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

func TestRCATracesCountOnlyInScopeFaultOutcomes(t *testing.T) {
	end := fixedNow
	start := end.Add(-10 * time.Minute)
	options := rca.DefaultOnsetOptions()
	faultAt := start.Add(time.Minute)
	baselineAt := start.Add(-options.Backtrack - options.Sustain - time.Minute)
	const faultID, baselineID = "00000000000000000000000000000001", "00000000000000000000000000000002"
	for _, tc := range []struct {
		name, targetEnv, dependencyEnv, status string
		known, unknown, failed, slow, controls int
		excluded, unverified                   bool
	}{
		{"another environment", "staging", "staging", "STATUS_CODE_ERROR", 0, 0, 0, 0, 0, true, true},
		{"conflicting downstream", "prod", "staging", "STATUS_CODE_ERROR", 0, 0, 0, 0, 0, true, true},
		{"untagged resources", "", "", "STATUS_CODE_ERROR", 1, 0, 1, 0, 1, false, true},
		{"untagged dependency", "prod", "", "STATUS_CODE_ERROR", 1, 0, 1, 0, 1, false, true},
		{"successful root", "prod", "prod", "STATUS_CODE_OK", 1, 0, 0, 0, 1, false, false},
		{"unknown root", "prod", "prod", "STATUS_CODE_UNSET", 0, 1, 0, 0, 1, false, false},
		{"failed read", "prod", "prod", "timeout", 0, 1, 0, 0, 1, false, false},
		{"slow root counted once", "prod", "prod", "slow", 1, 0, 0, 1, 1, false, false},
		{"failed root", "prod", "prod", "STATUS_CODE_ERROR", 1, 0, 1, 0, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			faultDuration := 100 * time.Millisecond
			if tc.status == "slow" {
				faultDuration *= 3
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/api/v2/search/tag/"):
					// An index may miss a value or know it only for another service.
					_, _ = w.Write([]byte(`{"tagValues":[{"value":"staging"}]}`))
				case r.URL.Path == "/api/search":
					from, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
					to, _ := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
					var refs []map[string]any
					for id, at := range map[string]time.Time{faultID: faultAt, baselineID: baselineAt} {
						if at.Unix() >= from && at.Unix() < to {
							duration := 100 * time.Millisecond
							if id == faultID {
								duration = faultDuration
							}
							refs = append(refs, map[string]any{"traceID": id, "startTimeUnixNano": strconv.FormatInt(at.UnixNano(), 10), "durationMs": duration.Milliseconds()})
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"traces": refs})
				case strings.HasPrefix(r.URL.Path, "/api/v2/traces/"):
					// Failed pre-fault controls must never count as fault failures or successes.
					at, status, duration := baselineAt, "STATUS_CODE_ERROR", 100*time.Millisecond
					if strings.HasSuffix(r.URL.Path, faultID) {
						at, status, duration = faultAt, tc.status, faultDuration
						if status == "timeout" {
							http.Error(w, "read timed out", http.StatusGatewayTimeout)
							return
						}
						if status == "slow" {
							status = "STATUS_CODE_OK"
						}
					}
					batch := func(name, env, id, parent string) otlpResourceSpans {
						resource := scopeTestBatch("service.name", name, "deployment.environment.name", env)
						span := rcaTraceTestSpan(at, id, parent, "SPAN_KIND_SERVER", 0, duration)
						span.Status.Code = flexStr(status)
						resource.ScopeSpans = []otlpScopeSpans{{Spans: []otlpSpan{span}}}
						return resource
					}
					_ = json.NewEncoder(w).Encode(otlpTrace{Batches: []otlpResourceSpans{
						batch("api", tc.targetEnv, "0000000000000001", ""),
						batch("store", tc.dependencyEnv, "0000000000000002", "0000000000000001"),
					}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			path := fmt.Sprintf("/api/v1/telemetry/rca/traces?service=api&environment=prod&start=%d&end=%d", start.Unix(), end.Unix())
			rec := call(newModule(closedServerURL(), closedServerURL(), upstream.URL).rcaTraces, path)
			var got RCATracesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("response: %v %s", err, rec.Body)
			}
			if got.FaultKnown != tc.known || got.FaultUnknown != tc.unknown || got.Failed != tc.failed || got.Slow != tc.slow ||
				got.Normal != tc.controls || got.FaultSamples != tc.failed+tc.slow || got.Sampling.Fetched != 2 ||
				got.ScopeExcluded != tc.excluded || got.ScopeUnverified != tc.unverified || got.RequestedScope == nil || got.RequestedScope.Environment != "prod" {
				t.Fatalf("unexpected sampling or scope: %s", rec.Body)
			}
			if tc.excluded {
				if got.Sampling.SlowThresholdMS != nil || got.Scoped != nil || len(got.Services)+len(got.Calls)+len(got.FaultObjects)+len(got.Errors)+len(got.Slows)+len(got.Sides) != 0 {
					t.Errorf("out-of-scope trace leaked into evidence: %s", rec.Body)
				}
			} else if len(got.Calls) != 1 || got.Calls[0].Server != "store" || len(got.Errors) != tc.failed {
				t.Errorf("lost compatible trace: %s", rec.Body)
			}
		})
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
	const preferred = "deployment.environment.name"
	const legacy = "deployment.environment"
	environmentCondition := func(attribute, value string) string { return "resource." + attribute + " = " + strconv.Quote(value) }
	serveTraces := func(w http.ResponseWriter, r *http.Request, aliased bool) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/search":
			q := r.URL.Query()
			from, _ := strconv.ParseInt(q.Get("start"), 10, 64)
			to, _ := strconv.ParseInt(q.Get("end"), 10, 64)
			query := q.Get("q")
			var refs []traceRef
			for _, tr := range traces {
				if strings.Contains(query, "resource.deployment.environment") &&
					!strings.Contains(query, environmentCondition(preferred, tr.env)) &&
					!strings.Contains(query, environmentCondition(legacy, tr.env)) {
					continue
				}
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
				preferredEnv := tr.env
				if aliased {
					preferredEnv = "prod"
				}
				batch := scopeTestBatch("service.name", "payments", "service.namespace", "shop", preferred, preferredEnv, legacy, tr.env)
				span := otlpSpan{TraceID: tr.id, SpanID: "0000000000000001", Kind: "SPAN_KIND_SERVER", Name: "POST /pay",
					StartTimeUnixNano: flexStr(strconv.FormatInt(tr.at.UnixNano(), 10)),
					EndTimeUnixNano:   flexStr(strconv.FormatInt(tr.at.Add(100*time.Millisecond).UnixNano(), 10))}
				span.Status.Code = flexStr(tr.status)
				batch.ScopeSpans = append(batch.ScopeSpans, struct {
					Spans []otlpSpan `json:"spans"`
				}{Spans: []otlpSpan{span}})
				var raw otlpTrace
				raw.Trace.ResourceSpans = []otlpResourceSpans{batch}
				if aliased && tr.env == "staging" {
					other := scopeTestBatch("service.name", "payments", "service.namespace", "store", preferred, preferredEnv, legacy, tr.env)
					child := span
					child.SpanID, child.ParentSpanID, child.Kind = "0000000000000002", span.SpanID, "SPAN_KIND_INTERNAL"
					other.ScopeSpans = append(other.ScopeSpans, struct {
						Spans []otlpSpan `json:"spans"`
					}{Spans: []otlpSpan{child}})
					raw.Trace.ResourceSpans = append(raw.Trace.ResourceSpans, other)
				}
				_ = json.NewEncoder(w).Encode(raw)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}
	const tagPath = "/api/v2/search/tag/resource."
	tagValues := canned{200, `{"tagValues":[{"type":"string","value":"prod"},{"type":"string","value":"staging"}]}`}
	prodOnly := canned{200, `{"tagValues":[{"type":"string","value":"prod"}]}`}
	for _, tc := range []struct {
		name, attribute string
		probes          []canned
		aliased         bool
	}{
		{name: "no scope requested"},
		{name: "preferred attribute", attribute: preferred, probes: []canned{tagValues}},
		{name: "legacy attribute", attribute: legacy, probes: []canned{prodOnly, tagValues}},
		{name: "namespace conflict remains with legacy environment", attribute: legacy, probes: []canned{prodOnly, tagValues}, aliased: true},
		{name: "requested value absent", probes: []canned{prodOnly, prodOnly}},
		{name: "empty tag values", probes: []canned{{200, `{"tagValues":[]}`}, {200, `{}`}}},
		{name: "tag endpoints not found", probes: []canned{{404, "not found"}, {404, "not found"}}},
		{name: "tag endpoint errors", probes: []canned{{503, "unavailable"}, {200, `broken JSON`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &fakeStore{}
			upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstream.mu.Lock()
				upstream.requests = append(upstream.requests, recordedRequest{r.URL.Path, r.URL.Query()})
				upstream.mu.Unlock()
				for i, attr := range []string{preferred, legacy} {
					if r.URL.Path == tagPath+attr+"/values" && i < len(tc.probes) {
						w.WriteHeader(tc.probes[i].status)
						_, _ = w.Write([]byte(tc.probes[i].body))
						return
					}
				}
				serveTraces(w, r, tc.aliased)
			}))
			defer upstream.Close()
			path := fmt.Sprintf("/api/v1/telemetry/rca/traces?service=payments&start=%d&end=%d", start.Unix(), end.Unix())
			if len(tc.probes) > 0 {
				path += "&environment=%20staging%20"
			}
			rec := call(newModule(closedServerURL(), closedServerURL(), upstream.URL).rcaTraces, path)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var got RCATracesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			body := decode(t, rec)
			_, scopedPresent := body["scoped"]
			_, ambiguousPresent := body["ambiguous"]
			if len(tc.probes) == 0 {
				want := []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{{Namespace: "shop", Environment: "prod"}, {Namespace: "shop", Environment: "staging"}}}}
				if !reflect.DeepEqual(got.Ambiguous, want) || got.Failed != 1 || got.FaultKnown != 1 || got.Normal != 1 || got.Sampling.Fetched != 2 || got.Scoped != nil || scopedPresent {
					t.Fatalf("want unfiltered evidence and the scope conflict: %s", rec.Body.String())
				}
			} else {
				fetched := 1
				if tc.attribute == "" {
					fetched = 2 // fallback reads both, but the prod trace never enters the summary
				}
				if got.Scoped == nil || *got.Scoped != (RCAScope{Environment: "staging"}) || !reflect.DeepEqual(got.RequestedScope, got.Scoped) ||
					got.ScopeUnverified || got.Failed != 0 || got.FaultKnown != 0 || got.Normal != 1 || got.Sampling.Fetched != fetched || len(got.Errors) != 0 {
					t.Fatalf("want only the staging trace: %s", rec.Body.String())
				}
				var want []RCAScopeConflict
				if tc.aliased {
					want = []RCAScopeConflict{{Service: "payments", Scopes: []RCAScope{{Namespace: "shop", Environment: "staging"}, {Namespace: "store", Environment: "staging"}}}}
				}
				if !reflect.DeepEqual(got.Ambiguous, want) || ambiguousPresent != tc.aliased {
					t.Errorf("ambiguous = %+v, want %+v", got.Ambiguous, want)
				}
			}
			const note = "调用链：没能确认环境查询属性，已逐条核对资源属性"
			var probeNotes int
			for _, entry := range got.Incomplete {
				if entry == note {
					probeNotes++
				}
			}
			failed := strings.Contains(tc.name, "not found") || strings.Contains(tc.name, "errors")
			if probeNotes > 1 || (probeNotes == 1) != (failed && tc.attribute == "") {
				t.Errorf("unexpected probe notes: %v", got.Incomplete)
			}
			upstream.mu.Lock()
			defer upstream.mu.Unlock()
			var probePaths []string
			for _, req := range upstream.requests {
				switch {
				case strings.HasPrefix(req.path, tagPath):
					probePaths = append(probePaths, req.path)
					if req.query.Get("start") != strconv.FormatInt(got.Baseline.Start.Unix(), 10) || req.query.Get("end") != strconv.FormatInt(end.Unix(), 10) {
						t.Errorf("probe window = %v, baseline = %+v, fault end = %v", req.query, got.Baseline, end)
					}
				case req.path == "/api/search":
					query := req.query.Get("q")
					if tc.attribute == "" && strings.Contains(query, "resource.deployment.environment") ||
						tc.attribute != "" && !strings.Contains(query, environmentCondition(tc.attribute, "staging")) {
						t.Errorf("unexpected TraceQL = %s", query)
					}
				case tc.attribute != "" && req.path == "/api/v2/traces/"+traces[0].id:
					t.Error("fetched the prod trace for a staging request")
				}
			}
			wantPaths := []string{tagPath + preferred + "/values", tagPath + legacy + "/values"}[:len(tc.probes)]
			if !slices.Equal(probePaths, wantPaths) {
				t.Errorf("probe paths = %v, want %v", probePaths, wantPaths)
			}
		})
	}
}
