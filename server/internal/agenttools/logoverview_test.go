package agenttools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logeval"
	"picus/internal/logpattern"
	"picus/internal/telemetry"
)

func TestGeneratedLogScopesUseDetectedLabel(t *testing.T) {
	calls := 0
	tools := &toolset{api: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/telemetry/logs/service-label" {
			t.Fatalf("unexpected source metadata route: %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"loki_service_label":"app"}`)
	})}
	ctx, user := t.Context(), auth.User{}
	scope := tools.exactLogScope(ctx, user, scopeArgs{Service: "orders"})
	if scope.Selector != `{app="orders"}` {
		t.Fatalf("service scope: %s", scope.Selector)
	}
	scope.setEnvironment("env", "prod")
	if scope.Selector != `{app="orders", env="prod"}` {
		t.Fatalf("scoped service: %s", scope.Selector)
	}
	if got := tools.exactLogScope(ctx, user, scopeArgs{All: true}).Selector; got != `{app=~".+"}` {
		t.Fatalf("all services: %s", got)
	}
	explicit := `{job="original"}`
	if got := tools.exactLogScope(ctx, user, scopeArgs{Selector: explicit}).Selector; got != explicit || calls != 2 {
		t.Fatalf("explicit selector = %s; metadata calls = %d", got, calls)
	}
}

func TestLogStatsSeverityCoverage(t *testing.T) {
	const args = `{"service":"checkout"}`
	const partial = `"source_kind":"elasticsearch","status":"partial","coverage":{"status":"partial","complete":false}`
	for _, tc := range []struct {
		name, body, signal string
	}{
		{"unverified scope", `{` + partial + `,"levels":[],"services":[],"points":[]}`, ""},
		{"unclassified tail", `{` + partial + `,"total":3,"levels":[{"level":"info","count":2},{"level":"other","count":1}]}`, ""},
		{"observed severe alias", `{` + partial + `,"total":3,"levels":[{"level":"CrIt","count":2},{"level":"other","count":1}]}`, "fatal 2 行"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, out := mustRun(t, newFake(map[string]reply{logStatsAPI: ok(tc.body)}), "log_stats", args)
			if out["partial"] != true || asMap(t, out["coverage"])["complete"] != false || res.Conclusion != "" ||
				!strings.Contains(res.Summary, summaryPartial) || strings.Contains(res.Summary, "error 0") {
				t.Fatalf("incomplete statistics presented as exact: %+v", res)
			}
			if tc.signal == "" {
				if res.Observation != agent.ObservationPartialScan {
					t.Fatalf("inconclusive read marked as evidence: %+v", res)
				}
			} else if res.Observation != "" || !strings.Contains(res.Summary, tc.signal) {
				t.Fatalf("lost observed signal: %+v", res)
			}
			levels := asList(t, out["levels"])
			if len(levels) == 0 {
				if _, ok := out["total"]; ok || strings.Contains(res.Summary, "0 行") {
					t.Fatalf("missing scope total became zero: %+v", res)
				}
			} else if len(levels) != 2 || out["total"] != float64(3) || asMap(t, levels[1])["level"] != "other" || asMap(t, levels[1])["count"] != float64(1) {
				t.Fatalf("lost omitted counts: %s", res.Content)
			}
		})
	}
}

func TestLogOverviewEnvironment(t *testing.T) {
	const plainArgs = `{"services":["payments"],"lookback_minutes":10}`
	const scopedArgs = `{"services":["payments"],"environment":" prod ","lookback_minutes":10}`
	lines := []logeval.Line{{NS: testNow.Add(-time.Minute).UnixNano(), Service: "payments", Level: "info", Text: "payment request completed"}}
	for _, tc := range []struct {
		name         string
		environments []string
	}{
		{"environment available", []string{"prod"}},
		{"environment value absent", []string{"staging"}},
		{"no environment labels", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lokiURL, logCalls := scopeLokiFixture(t, tc.environments, lines)
			module := telemetry.New(config.Config{Components: []config.Component{{Name: "Loki", URL: lokiURL}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			api := httpapi.ReadOnly(module, evalIncidents{})
			tool := toolNamed(t, Builtin(api, nil, func() time.Time { return testNow }), "log_overview")
			_, plain := callScopeTool(t, tool, json.RawMessage(plainArgs))
			const originalScope = `{"how":"services","services":["payments"],"selector":"{service_name=\"payments\"}"}`
			if string(plain["scope"]) != originalScope {
				t.Errorf("unscoped output = %s, want %s", plain["scope"], originalScope)
			}
			plainCalls := logCalls()
			if slices.ContainsFunc(plainCalls, func(call scopeLokiRequest) bool { return strings.Contains(call.path, "/label/") }) {
				t.Errorf("unscoped overview probed labels: %+v", plainCalls)
			}
			plainQueries := scopeLogQueries(plainCalls, "/loki/api/v1/query_range")
			if len(plainQueries) == 0 || !strings.HasPrefix(plainQueries[0], `{service_name="payments"}`) {
				t.Fatalf("unscoped Loki queries = %q", plainQueries)
			}

			scopedResult, scoped := callScopeTool(t, tool, json.RawMessage(scopedArgs))
			scopedCalls := logCalls()[len(plainCalls):]
			queries := scopeLogQueries(scopedCalls, "/loki/api/v1/query_range")
			if len(scopedCalls) == 0 || scopedCalls[0].path != "/loki/api/v1/label/deployment_environment/values" || string(scoped["requested_scope"]) != `{"environment":"prod"}` {
				t.Fatalf("missing environment request or probe: %+v, %s", scopedCalls, scopedResult.Content)
			}
			if slices.Contains(tc.environments, "staging") {
				if len(scopeLogQueries(scopedCalls, "/loki/api/v1/query", "/loki/api/v1/query_range")) != 0 ||
					scopedResult.Observation != agent.ObservationNoData || scopedResult.Conclusion != "" || len(scopedResult.Targets) != 0 ||
					string(scoped["scope_unverified"]) != "true" || string(scoped["templates"]) != "[]" || scoped["scoped"] != nil {
					t.Fatalf("foreign logs became evidence: %+v, %+v", scopedResult, scopedCalls)
				}
				return
			}
			if len(queries) == 0 {
				t.Fatalf("no compatible log queries: %+v", scopedCalls)
			}
			if slices.Contains(tc.environments, "prod") {
				const selector = `{service_name="payments", deployment_environment="prod"}`
				var scope logScope
				if err := json.Unmarshal(scoped["scope"], &scope); err != nil || scope.Selector != selector || scope.Environment != "prod" {
					t.Errorf("scoped output = %s (%v)", scoped["scope"], err)
				}
				if string(scoped["scoped"]) != string(scoped["requested_scope"]) || scoped["scope_unverified"] != nil ||
					!slices.ContainsFunc(scopedResult.Targets, func(target agent.Target) bool { return target.Labels["deployment_environment"] == "prod" }) {
					t.Errorf("verified scope missing from evidence targets: %+v", scopedResult)
				}
				for _, query := range queries {
					if !strings.HasPrefix(query, selector) {
						t.Errorf("Loki query = %q, want selector %s", query, selector)
					}
				}
			} else {
				if !slices.Equal(queries, plainQueries) || string(scoped["scope"]) != originalScope {
					t.Errorf("selector changed without label support: scope %s, queries %q", scoped["scope"], queries)
				}
				if notes := string(scoped["blind_spots"]); !strings.Contains(notes, "日志没有按环境过滤") {
					t.Errorf("blind spots = %s, want the environment fallback", notes)
				}
				if string(scoped["scope_unverified"]) != "true" || scoped["scoped"] != nil || scopedResult.Conclusion != "" ||
					len(scopedResult.Targets) != 0 || !reflect.DeepEqual(plain["lines"], scoped["lines"]) {
					t.Errorf("untagged evidence lost or presented as verified: %+v", scopedResult)
				}
			}
			if slices.Contains(tc.environments, "prod") {
				before := len(logCalls())
				_, plain := callScopeTool(t, tool, json.RawMessage(`{"selector":"{service_name=\"payments\"}","lookback_minutes":10}`))
				plainCalls := logCalls()[before:]
				provided, fields := callScopeTool(t, tool, json.RawMessage(`{"selector":"{service_name=\"payments\"}","environment":"prod","lookback_minutes":10}`))
				providedCalls := logCalls()[before+len(plainCalls):]
				paths := []string{"/loki/api/v1/query", "/loki/api/v1/query_range"}
				if string(plain["scope"]) != string(fields["scope"]) || string(fields["scope_unverified"]) != "true" || provided.Conclusion != "" ||
					!slices.Equal(scopeLogQueries(plainCalls, paths...), scopeLogQueries(providedCalls, paths...)) {
					t.Errorf("environment altered an explicit selector: %s; queries: %+v vs %+v", provided.Content, providedCalls, plainCalls)
				}
				before = len(logCalls())
				conflict, _ := callScopeTool(t, tool, json.RawMessage(`{"selector":"{service_name=\"payments\",deployment_environment=\"staging\"}","environment":"prod","lookback_minutes":10}`))
				if len(logCalls()) != before || conflict.Observation != agent.ObservationNoData || conflict.Conclusion != "" || len(conflict.Targets) > 0 {
					t.Errorf("used conflicting selector: %+v", conflict)
				}
			}
		})
	}
}

func TestLogOverviewPrefersDependenciesInRequestedEnvironment(t *testing.T) {
	lokiURL, _ := scopeLokiFixture(t, []string{"prod"}, nil)
	tool := toolNamed(t, Builtin(logScopeServicesFixture(lokiURL), nil, func() time.Time { return testNow }), "log_overview")
	for _, tc := range []struct{ environment, dependency string }{{"prod", "prod-ledger"}, {"", "staging-ledger"}, {"dev", ""}} {
		res, values := callScopeTool(t, tool, json.RawMessage(fmt.Sprintf(`{"service":"payments","environment":%q,"lookback_minutes":10}`, tc.environment)))
		var scope logScope
		if err := json.Unmarshal(values["scope"], &scope); err != nil {
			t.Fatal(err)
		}
		want := []string{"payments"}
		if tc.dependency != "" {
			want = append(want, tc.dependency)
		} else if res.Observation != agent.ObservationNoData || string(values["scope_unverified"]) != "true" || len(res.Targets) > 0 {
			t.Errorf("incompatible dependency scope accepted: %+v", res)
		}
		if !slices.Equal(scope.Services, want) {
			t.Errorf("environment %q: services = %v, want %v", tc.environment, scope.Services, want)
		}
	}
}

func logScopeServicesFixture(lokiURL string) http.Handler {
	module := telemetry.New(config.Config{Components: []config.Component{{Name: "Loki", URL: lokiURL}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	routes := httpapi.ReadOnly(module, evalIncidents{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/telemetry/services" {
			_, _ = io.WriteString(w, `{"items":[
				{"name":"payments","environment":"prod","dependencies":[{"name":"prod-ledger"}]},
				{"name":"payments","environment":"staging","dependencies":[{"name":"staging-ledger"}]}
			]}`)
			return
		}
		routes.ServeHTTP(w, r)
	})
}

func TestLogSamplesKeepOverviewSource(t *testing.T) {
	const selector = `{service_name=~".+",env="prod",instance="node1"}`
	const lokiQuery = `{service_name="api",env="prod",instance="node1"} |= "timeout"`
	ts := testToolset()
	ts.templates = newTemplateCache()
	fault := window{testNow.Add(-time.Hour), testNow}
	baseline := []logpattern.Span{{Start: testNow.Add(-2 * time.Hour), End: fault.start}}
	type origin struct{ source, snapshot, query string }
	var current origin
	var legacyRef string
	ts.api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v1/telemetry/logs/overview":
			if current.source == "" {
				// A recorded Loki reference is keyed by the original canonical selector and windows.
				q.Set("query", `{env="prod",instance="node1",service_name=~".+"}`)
				sum := sha256.Sum256([]byte(q.Encode() + ":T-0a1b2c"))
				legacyRef = fmt.Sprintf("S%x:T-0a1b2c", sum[:8])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"source_kind": current.source, "source_snapshot": current.snapshot,
				"templates": []map[string]string{{"id": "T-0a1b2c", "template": "timeout", "service": "api", "level": "warn", "anchor": "{timeout}", "query": current.query}},
			})
		case "/api/v1/telemetry/logs/samples":
			if q.Get("query") != current.query || q.Get("template") != "timeout" || q.Get("source_snapshot") != current.snapshot {
				t.Fatalf("sample lost its original query or snapshot: %v", q)
			}
			if current.source == "" {
				want := url.Values{"query": {lokiQuery}, "template": {"timeout"}, "order": {"first"}, "limit": {"5"}}
				(window{baseline[0].Start, baseline[0].End}).values(want)
				if !reflect.DeepEqual(q, want) {
					t.Fatalf("Loki sample request = %v, want %v", q, want)
				}
			} else if q.Get("source") != current.source || q.Get("template_service") != "api" || q.Get("template_level") != "warn" || q.Get("anchor") != "{timeout}" {
				t.Fatalf("sample left the selected stream: %v", q)
			}
			_, _ = io.WriteString(w, `{"items":[{"service":"api","line":"timeout"}]}`)
		default:
			t.Fatalf("unexpected route %s", r.URL.Path)
		}
	})
	refs := make(map[string]origin)
	for _, source := range []origin{{"elasticsearch", "old", selector}, {"elasticsearch", "new", selector}, {"opensearch", "os", selector}, {"", "", lokiQuery}} {
		current = source
		overview, err := ts.readLogOverview(t.Context(), viewer, fault, logScope{Selector: selector}, baseline)
		if err != nil {
			t.Fatal(err)
		}
		ref := overview.Templates[0].SampleRef
		if current.source == "" && ref != legacyRef {
			t.Fatalf("Loki sample reference changed: got %s, want %s", ref, legacyRef)
		}
		if _, duplicate := refs[ref]; duplicate {
			t.Fatalf("reused a reference across sources or snapshots: %v", source)
		}
		refs[ref] = source
	}
	for ref, source := range refs {
		current = source
		_, out := callScopeTool(t, ts.logSamples(), json.RawMessage(fmt.Sprintf(`{"ref":%q,"window":"baseline"}`, ref)))
		if string(out["returned"]) != "1" {
			t.Fatalf("sample missing: %s", out["lines"])
		}
	}
}

func TestLogSamplesKeepOverviewEnvironment(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/incidents":               ok(`{}`),
		"GET /api/v1/telemetry/logs/labels":   ok(`{"items":[]}`),
		"GET /api/v1/telemetry/logs/overview": ok(`{"lines":{"fault":{"severe":1}},"scan":{"severe_complete":true,"baseline_severe_complete":true},"templates":[{"id":"T-0a1b2c","service":"api","template":"timeout","level":"warn","count":1,"change":"new"}]}`),
		"GET /api/v1/telemetry/logs/samples":  ok(`{"items":[{"service":"api","line":"timeout"}]}`),
	})
	tools := Builtin(f.handler(), nil, func() time.Time { return testNow })
	overview, samples := toolNamed(t, tools, "log_overview"), toolNamed(t, tools, "log_samples")
	ref := func(selector, env string) string {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"selector": selector, "environment": env})
		_, fields := callScopeTool(t, overview, args)
		var rows []logOverviewTemplate
		if err := json.Unmarshal(fields["templates"], &rows); err != nil || len(rows) != 1 || rows[0].SampleRef == "" {
			t.Fatalf("missing sample for %q: %s, %v", env, fields["templates"], err)
		}
		return rows[0].SampleRef
	}
	const selector = `{service_name="api"}`
	plain := ref(selector, "")
	unverified := ref(selector, "prod")
	verified := ref(`{service_name="api",deployment_environment="prod"}`, "prod")
	if plain == unverified || verified == unverified {
		t.Fatal("different scope requests shared a sample reference")
	}
	for _, win := range []string{"fault", "baseline"} {
		for _, key := range []string{plain, unverified, verified} {
			res, fields := callScopeTool(t, samples, json.RawMessage(fmt.Sprintf(`{"ref":%q,"window":%q}`, key, win)))
			if string(fields["returned"]) != "1" || (fields["requested_scope"] != nil) != (key != plain) {
				t.Fatalf("lost sample or request scope: %+v", res)
			}
			if key == unverified {
				if len(res.Targets) != 0 || string(fields["scope_unverified"]) != "true" || fields["scoped"] != nil {
					t.Errorf("unverified sample became evidence: %+v", res)
				}
			} else if len(res.Targets) != 1 || (res.Targets[0].Labels["deployment_environment"] == "prod") != (key == verified) || fields["scope_unverified"] != nil {
				t.Errorf("sample target lost its original scope: %+v", res)
			}
		}
	}
}

func TestLogSamplesHosts(t *testing.T) {
	const ref = "S0123456789abcdef:T-0a1b2c"
	const (
		node1  = `{"line":"first","labels":{"host":"node-1","hostname":"fallback"}}`
		node2  = `{"line":"second","labels":{"host_name":"node-2","host":"fallback"}}`
		node3  = `{"line":"third","labels":{"hostname":"node-3"}}`
		noHost = `{"line":"missing","labels":{"service_name":"api"}}`
	)
	longLine := strings.Repeat("字", 1500)
	longNode2 := strings.Replace(node2, "second", longLine, 1)
	longNode1 := strings.Replace(node1, "first", longLine, 1)
	for _, tc := range []struct {
		name   string
		items  string
		limit  int
		common string
		hosts  []string
	}{
		{"same host", node2 + "," + node2, 5, "node-2", []string{"", ""}},
		{"different hosts", node1 + "," + node2 + "," + node3, 5, "", []string{"node-1", "node-2", "node-3"}},
		{"no host", noHost + "," + noHost, 5, "", []string{"", ""}},
		{"partially missing", node2 + "," + noHost, 5, "", []string{"node-2", ""}},
		{"after limit", node2 + "," + node2 + "," + node1, 2, "node-2", []string{"", ""}},
		{"after byte limit", strings.Repeat(longNode2+",", 4) + longNode1, 5, "node-2", []string{"", "", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := testToolset()
			ts.templates = newTemplateCache()
			ts.templates.put(templateKey{userID: viewer.ID, ref: ref}, templateEntry{
				query: `{service_name="api"}`, text: "<_>", inserted: testNow,
				fault: window{testNow.Add(-time.Hour), testNow},
			})
			ts.api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/telemetry/logs/samples" {
					t.Fatalf("unexpected route: %s", r.URL.Path)
				}
				_, _ = fmt.Fprintf(w, `{"items":[%s]}`, tc.items)
			})

			args := json.RawMessage(fmt.Sprintf(`{"ref":%q,"limit":%d}`, ref, tc.limit))
			got, err := ts.logSamples().Run(context.Background(), viewer, args)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				CommonLabels map[string]string   `json:"common_labels"`
				Lines        []map[string]string `json:"lines"`
			}
			if err := json.Unmarshal([]byte(got.Content), &out); err != nil {
				t.Fatal(err)
			}
			if out.CommonLabels["host"] != tc.common || (out.CommonLabels != nil) != (tc.common != "") {
				t.Errorf("common_labels: %v, want host %q", out.CommonLabels, tc.common)
			}
			if len(out.Lines) != len(tc.hosts) {
				t.Fatalf("got %d lines, want %d", len(out.Lines), len(tc.hosts))
			}
			for i, want := range tc.hosts {
				if host, present := out.Lines[i]["host"]; host != want || present != (want != "") {
					t.Errorf("line %d host: %q (present %t), want %q", i, host, present, want)
				}
			}
		})
	}
}
