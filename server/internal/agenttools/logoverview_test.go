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

			_, scoped := callScopeTool(t, tool, json.RawMessage(scopedArgs))
			scopedCalls := logCalls()[len(plainCalls):]
			queries := scopeLogQueries(scopedCalls, "/loki/api/v1/query_range")
			if len(queries) == 0 || scopedCalls[0].path != "/loki/api/v1/label/deployment_environment/values" {
				t.Fatalf("expected an environment probe followed by log queries: %+v", scopedCalls)
			}
			if slices.Contains(tc.environments, "prod") {
				const selector = `{service_name="payments", deployment_environment="prod"}`
				var scope logScope
				if err := json.Unmarshal(scoped["scope"], &scope); err != nil || scope.Selector != selector || scope.Environment != "prod" {
					t.Errorf("scoped output = %s (%v)", scoped["scope"], err)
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
				delete(plain, "blind_spots")
				delete(scoped, "blind_spots")
				if !reflect.DeepEqual(plain, scoped) {
					t.Error("unfiltered overview output changed beyond the blind spot")
				}
			}
			if slices.Contains(tc.environments, "prod") {
				before := len(logCalls())
				plain, _ := callScopeTool(t, tool, json.RawMessage(`{"selector":"{service_name=\"payments\"}","lookback_minutes":10}`))
				plainCalls := logCalls()[before:]
				provided, _ := callScopeTool(t, tool, json.RawMessage(`{"selector":"{service_name=\"payments\"}","environment":"prod","lookback_minutes":10}`))
				providedCalls := logCalls()[before+len(plainCalls):]
				paths := []string{"/loki/api/v1/query", "/loki/api/v1/query_range"}
				if plain.Content != provided.Content || len(plainCalls) != len(providedCalls) ||
					!slices.Equal(scopeLogQueries(plainCalls, paths...), scopeLogQueries(providedCalls, paths...)) {
					t.Errorf("environment altered an explicit selector: %s; queries: %+v vs %+v", provided.Content, providedCalls, plainCalls)
				}
			}
		})
	}
}

func TestLogOverviewPrefersDependenciesInRequestedEnvironment(t *testing.T) {
	lokiURL, _ := scopeLokiFixture(t, []string{"prod"}, nil)
	tool := toolNamed(t, Builtin(logScopeServicesFixture(lokiURL), nil, func() time.Time { return testNow }), "log_overview")
	for _, tc := range []struct{ environment, dependency string }{{"prod", "prod-ledger"}, {"", "staging-ledger"}, {"dev", "staging-ledger"}} {
		_, values := callScopeTool(t, tool, json.RawMessage(fmt.Sprintf(`{"service":"payments","environment":%q,"lookback_minutes":10}`, tc.environment)))
		var scope logScope
		if err := json.Unmarshal(values["scope"], &scope); err != nil {
			t.Fatal(err)
		}
		if want := []string{"payments", tc.dependency}; !slices.Equal(scope.Services, want) {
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
