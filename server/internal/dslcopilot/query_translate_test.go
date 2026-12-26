package dslcopilot

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
)

type fakeTelemetry struct {
	caps    telemetry.Capabilities
	metrics []string
	lokiLbl string
	svcs    []string
	tags    []string
}

func (f *fakeTelemetry) Capabilities(_ context.Context) telemetry.Capabilities {
	return f.caps
}

func (f *fakeTelemetry) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/telemetry/metrics/label-values", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": f.metrics, "total": len(f.metrics)})
	})
	r.Handle("GET /api/v1/telemetry/logs/service-label", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]string{"loki_service_label": f.lokiLbl})
	})
	r.Handle("GET /api/v1/telemetry/logs/labels", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"items": []map[string]any{{"name": f.lokiLbl, "values": f.svcs}},
			"total": 1,
		})
	})
	r.Handle("GET /api/v1/telemetry/traces/services", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": f.svcs, "total": len(f.svcs)})
	})
	r.Handle("GET /api/v1/telemetry/traces/tags", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": f.tags, "total": len(f.tags)})
	})
}

func TestTranslateQuery_PromQL_NLToQueryWithGroundingAndRepair(t *testing.T) {
	ft := &fakeTelemetry{
		metrics: []string{"http_requests_total", "http_request_duration_seconds_bucket", "node_cpu_seconds_total"},
		caps: telemetry.Capabilities{
			Objects: []telemetry.ObjectCaps{{
				Object: "host",
				Status: "available",
				Series: []telemetry.SeriesCaps{{Name: "node_cpu_seconds_total", Present: true, Labels: []string{"instance", "mode"}}},
			}},
		},
	}
	fakeClient := &fakeLLMClient{
		replies: []string{
			// Pass 1: invalid PromQL syntax (unclosed paren)
			`{"query":"sum(rate(http_requests_total{service=\"checkout\",status=~\"5..\"}[5m])","explanation":"checkout 5xx rate"}`,
			// Pass 2: repaired valid PromQL
			`{"query":"sum by (service) (rate(http_requests_total{service=\"checkout\",status=~\"5..\"}[5m]))","explanation":"统计 checkout 服务 5xx 错误请求每秒速率","clauses":[{"expr":"rate(http_requests_total{service=\"checkout\",status=~\"5..\"}[5m])","meaning":"计算 5 分钟窗口内 5xx 计数器增长速率"}]}`,
		},
	}
	svc := New(Deps{Models: &fakeModels{client: fakeClient}, Telemetry: ft}, nil)

	res, err := svc.TranslateQuery(context.Background(), auth.User{Username: "u", Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "promql",
		Direction: "nl_to_query",
		Input:     "查询 checkout 服务最近 5 分钟的 5xx 错误请求速率",
	})
	if err != nil {
		t.Fatalf("TranslateQuery failed: %v", err)
	}
	if len(fakeClient.reqs) != 2 {
		t.Fatalf("expected 2 LLM calls (initial + 1 syntax repair), got %d", len(fakeClient.reqs))
	}
	// Verify live metric grounding reached the LLM prompt.
	if !strings.Contains(fakeClient.reqs[0].Messages[0].Text, "http_requests_total") {
		t.Fatalf("expected grounded live metric name in prompt, got: %s", fakeClient.reqs[0].Messages[0].Text)
	}
	if !res.Valid || res.SyntaxError != "" {
		t.Fatalf("expected valid repaired PromQL, got %+v", res)
	}
	if len(res.MetricsUsed) != 1 || res.MetricsUsed[0] != "http_requests_total" {
		t.Fatalf("expected metrics_used=[http_requests_total], got %v", res.MetricsUsed)
	}
}

func TestTranslateQuery_PromQL_DeterministicFallbackAndRisks(t *testing.T) {
	// No LLM configured (Models: nil): query_to_nl MUST work deterministically!
	svc := New(Deps{}, nil)

	res, err := svc.TranslateQuery(context.Background(), auth.User{Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "promql",
		Direction: "query_to_nl",
		Input:     `sum by (pod, instance, path) (rate(http_requests_total{status=~".*"}[7d]))`,
	})
	if err != nil {
		t.Fatalf("TranslateQuery query_to_nl failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid PromQL, got error=%q", res.SyntaxError)
	}
	if res.Explanation == "" || len(res.Clauses) == 0 {
		t.Fatalf("expected non-empty deterministic explanation and clauses, got %+v", res)
	}
	if len(res.MetricsUsed) != 1 || res.MetricsUsed[0] != "http_requests_total" {
		t.Fatalf("expected metrics_used=[http_requests_total], got %v", res.MetricsUsed)
	}
	joinedWarnings := strings.Join(res.RiskWarnings, "\n")
	for _, want := range []string{"无界正则", "全量扫描", "高基数", "长窗口"} {
		if !strings.Contains(joinedWarnings, want) {
			t.Fatalf("expected risk warning containing %q, got warnings=%v", want, res.RiskWarnings)
		}
	}
}

func TestSharedBraceScan(t *testing.T) {
	query := `("前缀 {ignore}") { a = "escaped \" }" && { nested } } || {} || { b = '{' }`
	var blocks []string
	_, err := scanQuery(query, "=~", func(start, end int) {
		blocks = append(blocks, query[start:end+1])
	})
	if err != nil || len(blocks) != 3 || blocks[0] != `{ a = "escaped \" }" && { nested } }` || blocks[1] != "{}" || blocks[2] != `{ b = '{' }` {
		t.Fatalf("incorrect selector boundaries: %q, %v", blocks, err)
	}
	if q := analyzeLogQL(`{service="web"} |= "ignore } {"`, "en"); !q.valid || q.clauses[0].Expr != `{service="web"}` {
		t.Fatalf("LogQL: %+v", q)
	}
	if q := analyzeLogQL(`{service="web"} | (]`, "en"); q.valid {
		t.Fatal("unbalanced suffix after first selector accepted")
	}
	if q := analyzeTraceQL(`{ .x = "}" } || {}`, "en"); !q.valid || len(q.clauses) != 2 {
		t.Fatalf("TraceQL: %+v", q)
	}
}

func TestQueryRegexLiterals(t *testing.T) {
	for _, tc := range []struct {
		dialect, query string
		valid, warning bool
	}{
		{"logql", `{service="web"} |~ "\\("`, true, false},
		{"logql", "{service=\"web\"} !~ `\\(`", true, false},
		{"logql", `{service="web"} |~ "(a\"b)"`, true, false},
		{"logql", `{service="web"} |~ "\("`, false, false},
		{"logql", "{service=\"web\"} |= `|~ \"(\"`", true, false},
		{"logql", `{service="web"} |= "fake |~ " |~ "("`, false, false},
		{"logql", `{service="web"} |~ "\x2e*"`, true, true},
		{"traceql", `{ resource.service.name =~ "\\(" }`, true, false},
		{"traceql", `{ resource.service.name !~ "\x28" }`, false, false},
		{"traceql", `{ resource.service.name =~ "(a\"b)" }`, true, false},
		{"traceql", "{ resource.service.name = `=~ \".*\"` }", true, false},
		{"traceql", "{ resource.service.name = `=~ \"ok\"` && span.name !~ `[` }", false, false},
	} {
		t.Run(tc.dialect+"/"+tc.query, func(t *testing.T) {
			got := analyzeQuery(tc.dialect, tc.query, "en")
			if got.valid != tc.valid || (got.syntaxError == "") != tc.valid || (len(got.riskWarnings) > 0) != tc.warning {
				t.Fatalf("valid=%v, syntax error=%q, warnings=%v", got.valid, got.syntaxError, got.riskWarnings)
			}
		})
	}
}

func TestLogQLGroundingUsesOnlyObservedLokiLabels(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values []string
		status int
	}{
		{"observed", []string{"orders"}, http.StatusOK},
		{"empty", nil, http.StatusOK},
		{"missing", nil, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := New(Deps{Telemetry: &fakeTelemetry{lokiLbl: "app", svcs: tc.values}}, nil)
			labels := svc.readAPI
			calls := 0
			svc.readAPI = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/api/v1/telemetry/logs/labels" || r.URL.Query().Get("source") != "loki" {
					t.Fatalf("unexpected metadata request: %s", r.URL)
				}
				if tc.status != http.StatusOK {
					w.WriteHeader(tc.status)
					return
				}
				labels.ServeHTTP(w, r)
			})
			got := svc.groundMetadata(t.Context(), auth.User{Role: "viewer"}, "logql", "")
			if calls != 1 || strings.Contains(got, "app") != (len(tc.values) > 0) || strings.Contains(got, "orders") != (len(tc.values) > 0) {
				t.Fatalf("metadata calls=%d, grounding=%q", calls, got)
			}
		})
	}
}

func TestTranslateQuery_LogQL_ValidationAndRisks(t *testing.T) {
	svc := New(Deps{}, nil)

	// 1. Valid LogQL with risks: unbounded regex, missing service selector, parser before line filter
	res, err := svc.TranslateQuery(context.Background(), auth.User{Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "logql",
		Direction: "query_to_nl",
		Input:     `{level=~".*"} | json |= "timeout"`,
	})
	if err != nil {
		t.Fatalf("TranslateQuery logql failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid LogQL, got error=%q", res.SyntaxError)
	}
	if len(res.RiskWarnings) < 2 {
		t.Fatalf("expected unbounded regex + missing scope risk warnings, got %v", res.RiskWarnings)
	}
	if len(res.OptimizationTips) == 0 {
		t.Fatalf("expected pipeline ordering optimization tip")
	}
	if len(res.Clauses) < 2 {
		t.Fatalf("expected stream selector + pipeline clauses, got %+v", res.Clauses)
	}

	// 2. Invalid LogQL: empty stream selector {}
	bad, err := svc.TranslateQuery(context.Background(), auth.User{Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "logql",
		Direction: "query_to_nl",
		Input:     `{} |= "error"`,
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bad.Valid || bad.SyntaxError == "" {
		t.Fatalf("expected empty LogQL selector {} to fail validation, got %+v", bad)
	}
}

func TestTranslateQuery_TraceQL_ValidationAndRisks(t *testing.T) {
	svc := New(Deps{}, nil)

	// 1. Risky TraceQL: missing resource.service.name + unbounded regex + unscoped attribute
	res, err := svc.TranslateQuery(context.Background(), auth.User{Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "traceql",
		Direction: "query_to_nl",
		Input:     `{ .http.route =~ ".*" && duration > 500ms }`,
	})
	if err != nil {
		t.Fatalf("TranslateQuery traceql failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid TraceQL, got error=%q", res.SyntaxError)
	}
	joined := strings.Join(res.RiskWarnings, "\n")
	if !strings.Contains(joined, "无界正则") || !strings.Contains(joined, "resource.service.name") {
		t.Fatalf("expected unbounded regex + missing service warnings, got %v", res.RiskWarnings)
	}
	if len(res.OptimizationTips) == 0 {
		t.Fatalf("expected unscoped .attr optimization tip")
	}

	// 2. Invalid TraceQL: unbalanced braces
	bad, err := svc.TranslateQuery(context.Background(), auth.User{Role: "viewer"}, TranslateQueryRequest{
		Dialect:   "traceql",
		Direction: "query_to_nl",
		Input:     `{ resource.service.name = "checkout" && status = error`,
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bad.Valid || bad.SyntaxError == "" {
		t.Fatalf("expected unbalanced TraceQL to fail validation, got %+v", bad)
	}
}
