package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logeval"
	"picus/internal/rca"
	"picus/internal/rcaeval"
	"picus/internal/telemetry"
)

func scopeTools(t *testing.T, environments ...string) (map[string]agent.Tool, json.RawMessage, func() []scopeLokiRequest) {
	t.Helper()
	return scopeToolsWith(t, false, false, environments...)
}

// scopeToolsWith serves the fixture; rejectScopes makes Prometheus fail the scope detection query only.
func scopeToolsWith(t *testing.T, rejectScopes, lokiEnvironment bool, environments ...string) (map[string]agent.Tool, json.RawMessage, func() []scopeLokiRequest) {
	t.Helper()
	now := time.Unix(1790003600, 0)
	start := now.Add(-10 * time.Minute)
	var times []time.Time
	var traffic, errors, surge []float64
	for at := start.Add(-time.Hour); !at.After(now); at = at.Add(15 * time.Second) {
		i := len(times)
		times = append(times, at)
		traffic = append(traffic, float64(i*300))
		errors = append(errors, float64(i))
		faultTicks := max(0, int(at.Sub(start)/(15*time.Second)))
		surge = append(surge, float64(i+faultTicks*150))
	}
	var data []rcaeval.Samples
	for _, env := range environments {
		labels := []string{"__name__", "traces_spanmetrics_calls_total", "service", "payments", "span_kind", "SPAN_KIND_SERVER"}
		edge := []string{"__name__", "traces_service_graph_request_total", "client", "payments", "server", "ledger"}
		if env != "" {
			labels = append(labels, "service_namespace", "shop", "deployment_environment", env)
			edge = append(edge, "client_deployment_environment", env, "server_deployment_environment", env)
		}
		failures := errors
		if env != "staging" {
			failures = surge
		}
		data = append(data,
			rcaeval.Samples{Labels: append(slices.Clone(labels), "status_code", "STATUS_CODE_UNSET"), Times: times, Values: traffic},
			rcaeval.Samples{Labels: append(slices.Clone(labels), "status_code", "STATUS_CODE_ERROR"), Times: times, Values: failures},
			rcaeval.Samples{Labels: edge, Times: times, Values: traffic},
		)
	}
	evaluator := rcaeval.PrometheusOf(data...)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rejectScopes && r.URL.Path == "/api/v1/query_range" && strings.Contains(r.FormValue("query"), "group by (service, service_namespace,") {
			http.Error(w, "scope query rejected", http.StatusServiceUnavailable)
			return
		}
		evaluator.ServeHTTP(w, r)
	}))
	t.Cleanup(prom.Close)
	tempo := httptest.NewServer(scopeTempoFixture(start, environments))
	t.Cleanup(tempo.Close)
	var logEnvironments []string
	if lokiEnvironment {
		logEnvironments = environments
	}
	lokiURL, logCalls := scopeLokiFixture(t, logEnvironments, []logeval.Line{
		{NS: start.Add(time.Minute).UnixNano(), Service: "payments", Level: "info", Text: "payment request completed"},
	})
	tm := telemetry.New(config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: prom.URL}, {Name: "Tempo", URL: tempo.URL}, {Name: "Loki", URL: lokiURL},
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	api := httpapi.ReadOnly(tm, evalIncidents{service: "payments"})
	tools := map[string]agent.Tool{}
	for _, tool := range Builtin(api, nil, func() time.Time { return now }) {
		tools[tool.Name] = tool
	}
	raw, err := json.Marshal(map[string]string{"service": "payments", "start": start.Format(time.RFC3339), "end": now.Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	return tools, raw, logCalls
}

func scopeTempoFixture(start time.Time, environments []string) http.Handler {
	const attribute = "deployment.environment.name"
	const duration = 100 * time.Millisecond
	type sample struct {
		id, environment, status string
		at                      time.Time
	}
	var samples []sample
	options := rca.DefaultOnsetOptions()
	for _, env := range environments {
		baseline := start.Add(-options.Backtrack - options.Sustain - 5*time.Minute)
		samples = append(samples, sample{fmt.Sprintf("%032x", len(samples)+1), env, "STATUS_CODE_OK", baseline})
		status := "STATUS_CODE_OK"
		if env != "staging" {
			status = "STATUS_CODE_ERROR"
		}
		samples = append(samples, sample{fmt.Sprintf("%032x", len(samples)+1), env, status, start.Add(time.Minute)})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/search/tag/resource." + attribute + "/values", "/api/v2/search/tag/resource.service.namespace/values":
			values := environments
			if strings.Contains(r.URL.Path, "service.namespace") {
				values = []string{"shop"}
			}
			tags := []map[string]string{}
			for _, value := range values {
				if value != "" {
					tags = append(tags, map[string]string{"type": "string", "value": value})
				}
			}
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"tagValues": tags})
		case "/api/search":
			q := r.URL.Query()
			from, _ := strconv.ParseInt(q.Get("start"), 10, 64)
			to, _ := strconv.ParseInt(q.Get("end"), 10, 64)
			query := q.Get("q")
			refs := []map[string]any{}
			for _, s := range samples {
				if s.at.Unix() < from || s.at.Unix() >= to ||
					strings.Contains(query, "resource."+attribute) && !strings.Contains(query, "resource."+attribute+" = "+strconv.Quote(s.environment)) ||
					strings.Contains(query, "status = error") && s.status != "STATUS_CODE_ERROR" ||
					strings.Contains(query, "duration > 100ms") {
					continue
				}
				refs = append(refs, map[string]any{"traceID": s.id, "startTimeUnixNano": strconv.FormatInt(s.at.UnixNano(), 10), "durationMs": duration.Milliseconds()})
			}
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"traces": refs})
		default:
			for _, s := range samples {
				if r.URL.Path != "/api/v2/traces/"+s.id {
					continue
				}
				attrs := []map[string]any{{"key": "service.name", "value": map[string]string{"stringValue": "payments"}}}
				if s.environment != "" {
					attrs = append(attrs,
						map[string]any{"key": attribute, "value": map[string]string{"stringValue": s.environment}},
						map[string]any{"key": "service.namespace", "value": map[string]string{"stringValue": "shop"}},
					)
				}
				span := map[string]any{
					"traceId": s.id, "spanId": "0000000000000001", "kind": "SPAN_KIND_SERVER", "name": "POST /pay-" + s.environment,
					"startTimeUnixNano": strconv.FormatInt(s.at.UnixNano(), 10), "endTimeUnixNano": strconv.FormatInt(s.at.Add(duration).UnixNano(), 10),
					"status": map[string]string{"code": s.status},
				}
				batch := map[string]any{"resource": map[string]any{"attributes": attrs}, "scopeSpans": []map[string]any{{"spans": []any{span}}}}
				httpapi.WriteJSON(w, http.StatusOK, map[string]any{"trace": map[string]any{"resourceSpans": []any{batch}}})
				return
			}
			http.NotFound(w, r)
		}
	})
}

type scopeLokiRequest struct{ path, query string }

func scopeLokiFixture(t *testing.T, environments []string, lines []logeval.Line) (string, func() []scopeLokiRequest) {
	t.Helper()
	var mu sync.Mutex
	var calls []scopeLokiRequest
	labels := map[string]string{}
	if slices.Contains(environments, "prod") {
		labels["deployment_environment"] = "prod"
	}
	logs := logeval.NewLoki(lines, labels)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, scopeLokiRequest{r.URL.Path, r.URL.Query().Get("query")})
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/loki/api/v1/label/") {
			values := []string{}
			if r.URL.Path == "/loki/api/v1/label/deployment_environment/values" {
				values = append(values, environments...)
			}
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"status": "success", "data": values})
			return
		}
		logs.ServeHTTP(w, r)
	}))
	t.Cleanup(loki.Close)
	return loki.URL, func() []scopeLokiRequest {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

func callScopeTool(t *testing.T, tool agent.Tool, raw json.RawMessage) (agent.ToolResult, map[string]json.RawMessage) {
	t.Helper()
	result, err := tool.Run(context.Background(), viewer, raw)
	if err != nil {
		t.Fatalf("%s: %v", tool.Name, err)
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content), &values); err != nil {
		t.Fatalf("%s: invalid output: %v", tool.Name, err)
	}
	return result, values
}

func scopeEnvironmentArgs(t *testing.T, raw json.RawMessage, env string) json.RawMessage {
	t.Helper()
	var args map[string]string
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	args["environment"] = env
	scoped, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return scoped
}

func TestRCAToolsReportAmbiguousScope(t *testing.T) {
	// A staging alert reaches these tools as the same service name as the failing prod service.
	tools, raw, logCalls := scopeTools(t, "prod", "staging")
	want := []telemetry.RCAScopeConflict{{Service: "payments", Scopes: []telemetry.RCAScope{
		{Namespace: "shop", Environment: "prod"}, {Namespace: "shop", Environment: "staging"},
	}}}
	for _, tc := range []struct {
		name, summary string
		empty         []string
	}{
		{"get_rca_candidates", "证据不足：同名服务落在多个作用域，未给出根因候选", []string{"candidates", "affected", "excluded", "blind_spots"}},
		{"service_anomalies", "证据不足：同名服务落在多个作用域", []string{"services", "edges", "resources", "changes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, values := callScopeTool(t, tools[tc.name], raw)
			if result.Summary != tc.summary || result.Conclusion != "" {
				t.Errorf("unexpected summary or conclusion: %+v", result)
			}
			if result.Observation != agent.ObservationAmbiguousScope {
				t.Errorf("observation = %q, want %q", result.Observation, agent.ObservationAmbiguousScope)
			}
			var conflicts []telemetry.RCAScopeConflict
			if err := json.Unmarshal(values["ambiguous_scope"], &conflicts); err != nil || !reflect.DeepEqual(conflicts, want) {
				t.Errorf("ambiguous_scope = %s, want %+v (%v)", values["ambiguous_scope"], want, err)
			}
			for _, key := range tc.empty {
				if string(values[key]) != "[]" {
					t.Errorf("%s = %s, want []", key, values[key])
				}
			}
			if tc.name == "get_rca_candidates" && string(values["verdict"]) != `"ambiguous_scope"` {
				t.Errorf("verdict = %s, want ambiguous_scope", values["verdict"])
			}
			note := string(values["note"])
			if !strings.Contains(note, "环境=prod") || !strings.Contains(note, "环境=staging") ||
				!strings.Contains(note, "deployment_environment") || !strings.Contains(note, "deployment.environment.name") {
				t.Errorf("scope details or query guidance missing from note: %s", note)
			}
			if strings.Contains(result.Content, "onset_start") || tc.name == "get_rca_candidates" && strings.Contains(result.Content, "ledger") {
				t.Errorf("mixed evidence appears in output: %s", result.Content)
			}
		})
	}
	if n := len(logCalls()); n != 0 {
		t.Errorf("ambiguous tools queried Loki %d times", n)
	}
}

func TestRCAToolsSingleScopeUnchanged(t *testing.T) {
	for _, tc := range []struct{ name, env string }{{"one environment", "prod"}, {"no scope labels", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			tools, raw, _ := scopeTools(t, tc.env)
			for _, name := range []string{"get_rca_candidates", "service_anomalies", "trace_error_summary"} {
				result, values := callScopeTool(t, tools[name], raw)
				// A single scope is never ambiguous; an empty fixture may still be no_data.
				if result.Observation == agent.ObservationAmbiguousScope {
					t.Errorf("%s observation = %q, want no ambiguous scope", name, result.Observation)
				}
				if _, present := values["ambiguous_scope"]; present {
					t.Errorf("%s unexpectedly included ambiguous_scope: %s", name, values["ambiguous_scope"])
				}
				if string(values["verdict"]) == `"ambiguous_scope"` {
					t.Errorf("%s unexpectedly returned ambiguous_scope", name)
				}
				// The one payments that exists fails in the window: its evidence is still given as before.
				switch name {
				case "get_rca_candidates":
					if string(values["verdict"]) != `"candidates"` || !strings.Contains(string(values["candidates"]), "payments") {
						t.Errorf("candidates lost for a single scope: verdict %s, candidates %s", values["verdict"], values["candidates"])
					}
				case "service_anomalies":
					if !strings.Contains(string(values["services"]), `"payments"`) || !strings.Contains(string(values["services"]), "anomalous") {
						t.Errorf("anomalies lost for a single scope: %s", values["services"])
					}
				}
			}
		})
	}
}

func TestRCAToolsUseRequestedEnvironment(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			tools, raw, logCalls := scopeToolsWith(t, false, true, "prod", "staging")
			scoped := scopeEnvironmentArgs(t, raw, " "+env+" ")
			result, values := callScopeTool(t, tools["service_anomalies"], scoped)
			if _, present := values["ambiguous_scope"]; present || result.Observation == agent.ObservationAmbiguousScope {
				t.Fatalf("unexpected ambiguity: %s", result.Content)
			}
			var services []rcaServiceOutput
			if err := json.Unmarshal(values["services"], &services); err != nil {
				t.Fatal(err)
			}
			anomalous := slices.ContainsFunc(services, func(row rcaServiceOutput) bool {
				return row.Service == "payments" && row.Status == rca.StatusAnomalous
			})
			if anomalous != (env == "prod") {
				t.Errorf("payments anomalous = %v in %s: %s", anomalous, env, values["services"])
			}
			// Staging has measured requests and errors, but no latency histogram.
			if env == "staging" && (result.Observation != agent.ObservationPartialScan || result.Conclusion != "") {
				t.Errorf("partly measured staging service treated as empty or fully measured: %+v", result)
			}
			want := map[string]string{"service_name": "payments", "deployment_environment": env}
			if !slices.ContainsFunc(result.Targets, func(target agent.Target) bool { return reflect.DeepEqual(target.Labels, want) }) {
				t.Errorf("targets = %+v, want a payments target with %v", result.Targets, want)
			}
			result, values = callScopeTool(t, tools["get_rca_candidates"], scoped)
			if _, present := values["ambiguous_scope"]; present || result.Observation == agent.ObservationAmbiguousScope {
				t.Fatalf("unexpected ambiguity: %s", result.Content)
			}
			if env == "staging" {
				if string(values["verdict"]) != `"no_anomaly"` || string(values["candidates"]) != "[]" || strings.Contains(result.Content, "POST /pay-prod") {
					t.Errorf("expected healthy staging without prod evidence: %s", result.Content)
				}
			} else {
				checkProdCandidate(t, values)
			}
			queries := scopeLogQueries(logCalls(), "/loki/api/v1/query", "/loki/api/v1/query_range")
			if len(queries) == 0 {
				t.Fatal("Loki received no log queries")
			}
			for _, query := range queries {
				if !strings.Contains(query, "deployment_environment="+strconv.Quote(env)) {
					t.Errorf("Loki query %q is missing environment %s", query, env)
				}
			}
		})
	}
}

func TestRCAToolsRequestedScopeFallback(t *testing.T) {
	for _, tc := range []struct {
		name, requested, observed string
	}{
		{"other environment only", "prod", "staging"},
		{"other environment failing", "staging", "prod"},
		{"untagged single site", "prod", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools, raw, logCalls := scopeToolsWith(t, false, true, tc.observed)
			args := scopeEnvironmentArgs(t, raw, tc.requested)
			for _, name := range []string{"trace_error_summary", "service_anomalies", "get_rca_candidates"} {
				res, out := callScopeTool(t, tools[name], args)
				var requested telemetry.RCAScope
				if err := json.Unmarshal(out["requested_scope"], &requested); err != nil || requested.Environment != tc.requested ||
					string(out["scope_unverified"]) != "true" || out["scoped"] != nil || res.Conclusion != "" && res.Observation != agent.ObservationNoData {
					t.Fatalf("%s did not preserve the unverified request: %+v", name, res)
				}
				for _, target := range res.Targets {
					if target.Labels["deployment_environment"] != "" {
						t.Errorf("%s assigned an unverified environment: %+v", name, target)
					}
				}
				if tc.observed == "" {
					if name == "trace_error_summary" && string(out["locations"]) == "[]" ||
						name == "get_rca_candidates" && string(out["verdict"]) != `"candidates"` {
						t.Errorf("lost untagged evidence in %s: %s", name, res.Content)
					}
					continue
				}
				if name == "trace_error_summary" && (res.Observation != agent.ObservationNoData || string(out["locations"]) != "[]") ||
					name == "service_anomalies" && (res.Observation != agent.ObservationNoData || len(res.Targets) != 0) ||
					name == "get_rca_candidates" && (string(out["candidates"]) != "[]" || string(out["verdict"]) == `"no_anomaly"`) ||
					strings.Contains(res.Content, "POST /pay-") || strings.Contains(res.Content, "ledger") {
					t.Errorf("%s exposed another environment's evidence: %s", name, res.Content)
				}
			}
			if tc.observed != "" && len(scopeLogQueries(logCalls(), "/loki/api/v1/query", "/loki/api/v1/query_range")) > 0 {
				t.Error("queried logs without a matching environment")
			}
		})
	}
}

func TestRCAAnomalyBriefKeepsOnsetUnderBudget(t *testing.T) {
	const start = "2026-11-13T08:54:00+08:00"
	metric := rcaMetricOutput{Metric: "rps", Status: rca.StatusAnomalous, OnsetStart: start}
	out := rcaAnomaliesOutput{
		alert: "api",
		Services: []rcaServiceOutput{
			{Service: "api", Status: rca.StatusNormal},
			{Service: "storage", Status: rca.StatusAnomalous, Metrics: []rcaMetricOutput{metric}},
		},
	}
	for i := range 64 {
		out.Edges = append(out.Edges, rcaEdgeOutput{Object: fmt.Sprintf("api→service-%d", i), Metrics: []rcaMetricOutput{metric}})
	}
	if err := out.fit(); err != nil {
		t.Fatal(err)
	}
	if size, err := logJSONSize(out); err != nil || size > rcaAnomaliesLimit || len(out.Edges) >= 64 || len(out.Services) != 2 ||
		len(out.Services[1].Metrics) != 1 || out.Services[1].Metrics[0].OnsetStart != start {
		t.Fatalf("anomalous service lost its start under the byte limit: %d bytes, %v, %+v", size, err, out.Services)
	}
}

func checkProdCandidate(t *testing.T, values map[string]json.RawMessage) {
	t.Helper()
	var candidates []rcaCandidateOutput
	if err := json.Unmarshal(values["candidates"], &candidates); err != nil {
		t.Fatal(err)
	}
	if string(values["verdict"]) != `"candidates"` {
		t.Fatalf("verdict = %s, candidates = %s", values["verdict"], values["candidates"])
	}
	for _, row := range candidates {
		if row.Object != "payments" {
			continue
		}
		if row.Onset == nil || row.FirstFailure == nil || row.FirstFailure.Operation != "POST /pay-prod" ||
			!slices.ContainsFunc(row.Supports, func(e rcaEvidenceOutput) bool { return e.Signal == "trace" && len(e.TraceIDs) > 0 }) {
			t.Errorf("payments should retain metric onset and prod trace evidence: %+v", row)
		}
		return
	}
	t.Errorf("payments missing from candidates: %s", values["candidates"])
}

func scopeLogQueries(calls []scopeLokiRequest, paths ...string) []string {
	var queries []string
	for _, call := range calls {
		if slices.Contains(paths, call.path) {
			queries = append(queries, call.query)
		}
	}
	slices.Sort(queries)
	return queries
}

func TestRCACandidatesWithoutLokiEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name         string
		environments []string
		mixed        bool
	}{
		{"resolved conflict", []string{"prod", "staging"}, true},
		{"single environment", []string{"prod"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools, raw, logCalls := scopeTools(t, tc.environments...)
			tool := tools["get_rca_candidates"]
			var plainQueries []string
			if !tc.mixed {
				callScopeTool(t, tool, raw)
				plainQueries = scopeLogQueries(logCalls(), "/loki/api/v1/query_range")
			}
			before := len(logCalls())
			_, values := callScopeTool(t, tool, scopeEnvironmentArgs(t, raw, "prod"))
			checkProdCandidate(t, values)
			calls := logCalls()[before:]
			var probes []string
			for _, call := range calls {
				if strings.HasPrefix(call.path, "/loki/api/v1/label/") {
					probes = append(probes, call.path)
				}
			}
			wantProbes := []string{"/loki/api/v1/label/deployment_environment/values", "/loki/api/v1/label/deployment_environment_name/values"}
			if !slices.Equal(probes, wantProbes) {
				t.Errorf("Loki label probes = %v, want %v", probes, wantProbes)
			}
			blind := string(values["blind_spots"])
			if tc.mixed {
				if len(calls) != len(probes) {
					t.Errorf("Loki should receive only label probes: %+v", calls)
				}
				if !strings.Contains(blind, "同名服务的日志会混在一起，未计入") ||
					!strings.Contains(blind, "日志数据缺失或不足：payments、ledger") {
					t.Errorf("missing log evidence and exclusion explanation: %s", blind)
				}
			} else {
				if queries := scopeLogQueries(calls, "/loki/api/v1/query_range"); len(queries) == 0 || !slices.Equal(queries, plainQueries) {
					t.Errorf("Loki range queries = %q, want unscoped queries %q", queries, plainQueries)
				}
				if string(values["scope_unverified"]) != "true" || !strings.Contains(blind, "日志作用域未确认") {
					t.Errorf("untagged logs were not marked unverified: %s", blind)
				}
			}
		})
	}
}

func TestRCACandidatesLogScopeWhenMetricsUnavailable(t *testing.T) {
	lines := []logeval.Line{{NS: testNow.Add(-time.Minute).UnixNano(), Service: "payments", Level: "info", Text: "payment request completed"}}
	for _, tc := range []struct {
		name         string
		environments []string
		selector     string
	}{
		{"environment available", []string{"prod"}, `{service_name=~"payments|prod-ledger", deployment_environment="prod"}`},
		{"environment unavailable", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lokiURL, logCalls := scopeLokiFixture(t, tc.environments, lines)
			tools := Builtin(logScopeServicesFixture(lokiURL), nil, func() time.Time { return testNow })
			tool := toolNamed(t, tools, "get_rca_candidates")
			_, values := callScopeTool(t, tool, json.RawMessage(`{"service":"payments","environment":"prod","lookback_minutes":10}`))
			if notes := string(values["blind_spots"]); !strings.Contains(notes, "指标不可用") || strings.Contains(notes, "同名服务的日志会混在一起") != (tc.environments == nil) {
				t.Errorf("unexpected fallback blind spots: %s", notes)
			}
			queries := scopeLogQueries(logCalls(), "/loki/api/v1/query_range")
			if tc.selector == "" {
				if len(queries) != 0 {
					t.Errorf("read logs without a label despite multiple environments: %q", queries)
				}
				return
			}
			if len(queries) == 0 {
				t.Fatal("fallback did not read logs")
			}
			for _, query := range queries {
				if !strings.HasPrefix(query, tc.selector) {
					t.Errorf("fallback query = %q, want selector %s", query, tc.selector)
				}
			}
		})
	}
}

func TestTraceErrorSummaryUsesRequestedScope(t *testing.T) {
	tools, _, _ := scopeTools(t, "prod", "staging")
	result, values := callScopeTool(t, tools["trace_error_summary"], json.RawMessage(`{"service":"payments","environment":"prod","namespace":"shop","lookback_minutes":10}`))
	want := map[string]string{"service_name": "payments", "service_namespace": "shop", "deployment_environment": "prod"}
	if !slices.ContainsFunc(result.Targets, func(target agent.Target) bool { return reflect.DeepEqual(target.Labels, want) }) {
		t.Errorf("targets = %+v, want payments with %v; locations: %s", result.Targets, want, values["locations"])
	}
}

func TestTraceErrorSummaryReportsAmbiguousScope(t *testing.T) {
	conflicts := []telemetry.RCAScopeConflict{{Service: "payments", Scopes: []telemetry.RCAScope{
		{Environment: "prod"}, {Environment: "staging"},
	}}}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/telemetry/rca/traces" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("service") != "payments" || q.Get("environment") != "prod" || q.Get("namespace") != "shop" {
			t.Errorf("trace query = %v, want payments in prod/shop", q)
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"ambiguous": conflicts, "failed": 2,
			"errors": []map[string]any{{"operation": "mixed error"}},
			"sides":  []map[string]any{{"operation": "mixed side branch"}},
			"slows":  []map[string]any{{"operation": "mixed slow span"}},
		})
	})
	for _, tool := range Builtin(api, nil, func() time.Time { return time.Unix(1790003600, 0) }) {
		if tool.Name != "trace_error_summary" {
			continue
		}
		result, values := callScopeTool(t, tool, json.RawMessage(`{"service":"payments","environment":"prod","namespace":"shop"}`))
		if result.Observation != agent.ObservationAmbiguousScope {
			t.Errorf("observation = %q, want %q", result.Observation, agent.ObservationAmbiguousScope)
		}
		for _, key := range []string{"locations", "side_branches", "slow"} {
			if string(values[key]) != "[]" {
				t.Errorf("%s = %s, want []", key, values[key])
			}
		}
		var got []telemetry.RCAScopeConflict
		if err := json.Unmarshal(values["ambiguous_scope"], &got); err != nil || !reflect.DeepEqual(got, conflicts) ||
			result.Conclusion != "" || result.Summary != "证据不足：同名服务落在多个作用域" {
			t.Fatalf("unexpected trace summary: %+v", result)
		}
		return
	}
	t.Fatal("trace_error_summary not registered")
}

func TestRCAAmbiguityMergesInScope(t *testing.T) {
	prod := telemetry.RCAScope{Namespace: "shop", Environment: "prod"}
	staging := telemetry.RCAScope{Namespace: "shop", Environment: "staging"}
	test := telemetry.RCAScope{Namespace: "shop", Environment: "test"}
	metrics := []telemetry.RCAScopeConflict{
		{Service: "payments", Scopes: []telemetry.RCAScope{staging, prod}},
		{Service: "unrelated", Scopes: []telemetry.RCAScope{prod, staging}},
	}
	traces := []telemetry.RCAScopeConflict{
		{Service: "payments", Scopes: []telemetry.RCAScope{test, prod}},
		{Service: "ledger", Scopes: []telemetry.RCAScope{test, prod}},
	}
	want := []telemetry.RCAScopeConflict{
		{Service: "ledger", Scopes: []telemetry.RCAScope{prod, test}},
		{Service: "payments", Scopes: []telemetry.RCAScope{prod, staging, test}},
	}
	if got := rcaAmbiguity("payments", []string{"ledger"}, metrics, traces); !reflect.DeepEqual(got, want) {
		t.Fatalf("in-scope conflicts = %+v, want %+v", got, want)
	}
	want = append(want, metrics[1])
	if got := rcaAmbiguity("payments", nil, metrics, traces); !reflect.DeepEqual(got, want) {
		t.Fatalf("all conflicts = %+v, want %+v", got, want)
	}
}

// A failed scope detection query only means the mix cannot be seen: the metrics already read are
// still the evidence, as before scope detection existed.
func TestRCAToolsScopeQueryFailureKeepsMetrics(t *testing.T) {
	tools, raw, _ := scopeToolsWith(t, true, false, "prod", "staging")
	_, mixed := callScopeTool(t, tools["get_rca_candidates"], raw)
	if string(mixed["verdict"]) != `"ambiguous_scope"` {
		t.Errorf("Tempo's scope conflict should survive a failed metric probe: %s", mixed["verdict"])
	}
	raw = scopeEnvironmentArgs(t, raw, "prod")
	_, values := callScopeTool(t, tools["get_rca_candidates"], raw)
	if _, present := values["ambiguous_scope"]; present {
		t.Errorf("ambiguity reported without the scope query: %s", values["ambiguous_scope"])
	}
	if string(values["verdict"]) != `"candidates"` || !strings.Contains(string(values["candidates"]), "payments") {
		t.Errorf("metrics lost when the scope query failed: verdict %s, candidates %s", values["verdict"], values["candidates"])
	}
	_, values = callScopeTool(t, tools["service_anomalies"], raw)
	if !strings.Contains(string(values["services"]), `"payments"`) {
		t.Errorf("anomalies lost when the scope query failed: %s", values["services"])
	}
}

// The note keeps its explanation and query guidance whole however many and however long the
// scopes are; only the scope list is clipped.
func TestRCAScopeNoteBounded(t *testing.T) {
	long := strings.Repeat("长", 300)
	var conflicts []telemetry.RCAScopeConflict
	for i := 0; i < 8; i++ {
		var scopes []telemetry.RCAScope
		for j := 0; j < 20; j++ {
			scopes = append(scopes, telemetry.RCAScope{Namespace: long, Environment: fmt.Sprintf("env-%d-%s", j, long)})
		}
		conflicts = append(conflicts, telemetry.RCAScopeConflict{Service: fmt.Sprintf("svc-%d-%s", i, long), Scopes: scopes})
	}
	short := rcaScopeNote(conflicts[:1])
	for _, note := range []string{rcaScopeNote(conflicts), short} {
		if !strings.HasSuffix(note, "过滤。") || !strings.Contains(note, "不据此给出根因候选") || !strings.Contains(note, "deployment_environment") {
			t.Errorf("explanation or guidance cut: %s", note)
		}
		if n := utf8.RuneCountInString(note); n > 400 {
			t.Errorf("note has %d runes", n)
		}
	}
	if !strings.Contains(rcaScopeNote(conflicts), "等 8 个") {
		t.Errorf("count of services missing: %s", rcaScopeNote(conflicts))
	}
	plain := rcaScopeNote([]telemetry.RCAScopeConflict{{Service: "payments", Scopes: []telemetry.RCAScope{{Environment: "prod"}, {Environment: "staging"}}}})
	if !strings.Contains(plain, "payments（环境=prod、环境=staging）") || strings.Contains(plain, "…") {
		t.Errorf("short note clipped or misworded: %s", plain)
	}
}
