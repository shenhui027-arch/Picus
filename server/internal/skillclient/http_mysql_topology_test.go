package skillclient

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

func TestTopologyHTTPResults(t *testing.T) {
	for _, tc := range []struct {
		name, component, path, body, want, forbidden string
		status                                       int
		kind                                         Kind
	}{
		{"Router down", "mysqlrouter", skilltool.MySQLRouterPrefix + "/routes/rw/health", `{"isAlive":false}`, `"http_status":500`, "", 500, ""},
		{"Router unrelated 500", "mysqlrouter", skilltool.MySQLRouterPrefix + "/routes/rw/health", `{"message":"internal failure"}`, "internal failure", "", 500, KindServer},
		{"Router another route 500", "mysqlrouter", skilltool.MySQLRouterPrefix + "/routes/rw/status", `{"isAlive":false}`, "HTTP 500", "", 500, KindServer},
		{"Orchestrator business error", "orchestrator", "/api/topology/missing", `{"Code":"ERROR","Message":"Unable to determine cluster name","ProcessingNodeToken":"fixture-token"}`, `"http_status":500`, "fixture-token", 500, ""},
		{"Orchestrator auth failure", "orchestrator", "/api/health", "Not Authorized", "Not Authorized", "", 401, KindAuth},
		{"Orchestrator error text", "orchestrator", "/api/problems", `{"Token":"fixture-token","Message":"upstream failed"}`, "upstream failed", "fixture-token", 502, KindServer},
		{"Orchestrator empty history", "orchestrator", "/api/replication-analysis-changelog", "null", "null", "", 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != tc.path {
					t.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
				}
				if tc.component == "mysqlrouter" {
					if user, pass, ok := r.BasicAuth(); !ok || user != "monitor" || pass != "fixture-password" {
						t.Error("missing registered Basic credentials")
					}
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			target.Username, target.Password = "monitor", "fixture-password"
			var out strings.Builder
			err := (httpDriver{}).Run(t.Context(), target, Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.path}}}, &out)
			got := out.String()
			if tc.kind != "" {
				requireKind(t, err, tc.kind)
				got = err.Error()
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, tc.want) || tc.forbidden != "" && strings.Contains(got, tc.forbidden) {
				t.Fatalf("unexpected output %q", got)
			}
		})
	}
}

func TestTopologyHTTPProjection(t *testing.T) {
	for _, tc := range []struct {
		name, component, path, body, want, forbidden string
		rows                                         int
		byteCut, truncated                           bool
	}{
		{"Router row cap", "mysqlrouter", skilltool.MySQLRouterPrefix + "/routes/rw/connections", `{"items":[{"sourceAddress":"192.0.2.1:41123"},{"sourceAddress":"192.0.2.2:41124"}]}`, `"sourceAddress":"192.0.2.1"`, "192.0.2.2", 1, false, true},
		{"Router byte cap", "mysqlrouter", skilltool.MySQLRouterPrefix + "/routes/rw/connections", `{"items":[{"sourceAddress":"[2001:db8::1]:41123"},{"sourceAddress":"partial`, `"sourceAddress":"2001:db8::1"`, "partial", 3, true, true},
		{"Orchestrator masked fields", "orchestrator", "/api/health", `{"Details":{"Token":"fixture-secret","AvailableNodes":[{"Token":"fixture-secret"}],"ProcessingNodeToken":"fixture-secret"}}`, `"ProcessingNodeToken":"***"`, "fixture-secret", 10, false, false},
		{"Orchestrator topology key", "orchestrator", "/api/audit-recovery", `[{"SuccessorKey":{"Hostname":"source","Port":3306,"Extra":"fixture-secret"}}]`, `"SuccessorKey":{"Hostname":"source","Port":3306}`, "fixture-secret", 10, false, false},
		{"Orchestrator account names", "orchestrator", "/api/problems", `[{"LastIOError":"Error connecting to source 'fixture-repl@db:3306'; Access denied for user 'fixture-repl'@'192.0.2.1'"}]`, "'***@db:3306'", "fixture-repl", 10, false, false},
		{"Orchestrator partial array", "orchestrator", "/api/problems", `[{"Key":"first","Token":"fixture-secret"},{"Key":"partial`, `"Token":"***"`, "fixture-secret", 10, true, true},
		{"Orchestrator tree row cap", "orchestrator", "/api/topology/db:3306", `{"Details":"root\nnot-returned"}`, `"Details":"root"`, "not-returned", 1, false, true},
		{"Orchestrator nested row cap", "orchestrator", "/api/replication-analysis", `{"Details":[{"Analysis":"DeadMaster"},{"Analysis":"not-returned"}]}`, "DeadMaster", "not-returned", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out markedOutput
			target := &Target{Component: tc.component}
			err := writeTopologyHTTP(&out, target, tc.path, httpReply{body: []byte(tc.body), status: 200, cut: tc.byteCut}, tc.rows)
			rowCut := tc.truncated && !tc.byteCut
			if !rowCut && err != nil || rowCut && !errors.Is(err, ErrOutputFull) {
				t.Fatal(err)
			}
			got := out.String()
			if out.truncated != tc.truncated || !strings.Contains(got, tc.want) || strings.Contains(got, tc.forbidden) || strings.Contains(got, "41123") {
				t.Fatalf("truncated=%t output=%q", out.truncated, got)
			}
		})
	}
}

func TestOrchestratorChecksKnownInstance(t *testing.T) {
	for _, tc := range []struct {
		name, instances string
		allowed         bool
	}{
		{"known", `[{"Key":{"Hostname":"db","Port":3306}}]`, true},
		{"different host", `[{"Key":{"Hostname":"db-2","Port":3306}}]`, false},
		{"different port", `[{"Key":{"Hostname":"db","Port":3307}}]`, false},
		{"malformed search", `{"Message":"backend failure"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.URL.RequestURI()
				if r.URL.Path == "/api/search" {
					_, _ = io.WriteString(w, tc.instances)
				} else {
					_, _ = io.WriteString(w, `{"Slave_IO_Running":true}`)
				}
			}))
			defer server.Close()
			target := testTarget("orchestrator", strings.TrimPrefix(server.URL, "http://"))
			call := Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: "/api/instance/db/3306"}}}
			err := (httpDriver{}).Run(t.Context(), target, call, io.Discard)
			if tc.allowed && err != nil {
				t.Fatal(err)
			}
			if !tc.allowed {
				requireKind(t, err, KindConfig)
			}
			if len(requests) == 0 || <-requests != "/api/search?s=db" {
				t.Fatal("instance lookup did not start with a search")
			}
			if tc.allowed != (len(requests) == 1) {
				t.Fatalf("instance route called=%t want=%t", len(requests) == 1, tc.allowed)
			}
		})
	}
}

func TestOrchestratorVersionUsesLocalNode(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"Details":{"Hostname":"self","AvailableNodes":[{"Hostname":"peer","AppVersion":"3.1.4"},{"Hostname":"self","AppVersion":"3.2.4"}]}}`, "3.2.4"},
		{`{"Details":{"Hostname":"self","ActiveNode":{"AppVersion":"3.2.4"},"AvailableNodes":[{"Hostname":"peer","AppVersion":"3.1.4"}]}}`, ""},
		{`{"Details":{"AvailableNodes":[{"Hostname":"self","AppVersion":"3.1.4"}]}}`, "3.1.4"},
		{`{"Details":{"Hostname":"self","AvailableNodes":[{"Hostname":"self","AppVersion":""}]}}`, ""},
	} {
		if got := orchestratorVersion(httpReply{body: []byte(tc.body), status: 200}); got != tc.want {
			t.Errorf("version=%q want=%q for %s", got, tc.want, tc.body)
		}
	}
}
