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
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/rca"
	"picus/internal/rcaeval"
	"picus/internal/telemetry"
)

func scopeTools(t *testing.T, environments ...string) (map[string]agent.Tool, json.RawMessage, *atomic.Int32) {
	t.Helper()
	return scopeToolsWith(t, false, environments...)
}

// scopeToolsWith serves the fixture; rejectScopes makes Prometheus fail the scope detection query only.
func scopeToolsWith(t *testing.T, rejectScopes bool, environments ...string) (map[string]agent.Tool, json.RawMessage, *atomic.Int32) {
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
	tempo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			http.NotFound(w, r)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"traces": []any{}})
	}))
	t.Cleanup(tempo.Close)
	logCalls := new(atomic.Int32)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logCalls.Add(1)
		http.Error(w, "logs unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(loki.Close)
	tm := telemetry.New(config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: prom.URL}, {Name: "Tempo", URL: tempo.URL}, {Name: "Loki", URL: loki.URL},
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
	if n := logCalls.Load(); n != 0 {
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
	tools, raw, _ := scopeToolsWith(t, false, "prod", "staging")
	var args map[string]string
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			args["environment"] = " " + env + " "
			scoped, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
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
			want := map[string]string{"service_name": "payments", "deployment_environment": env}
			if !slices.ContainsFunc(result.Targets, func(target agent.Target) bool { return reflect.DeepEqual(target.Labels, want) }) {
				t.Errorf("targets = %+v, want a payments target with %v", result.Targets, want)
			}
			if env == "prod" {
				result, values := callScopeTool(t, tools["get_rca_candidates"], scoped)
				var candidates []rcaCandidateOutput
				if err := json.Unmarshal(values["candidates"], &candidates); err != nil {
					t.Fatal(err)
				}
				if string(values["verdict"]) != `"candidates"` || !slices.ContainsFunc(candidates, func(row rcaCandidateOutput) bool { return row.Object == "payments" }) {
					t.Errorf("expected payments as a candidate: %s", result.Content)
				}
			}
		})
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
	tools, raw, _ := scopeToolsWith(t, true, "prod", "staging")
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
