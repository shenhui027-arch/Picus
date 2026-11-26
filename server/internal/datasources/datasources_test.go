package datasources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/secrets"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestPrometheusExploreMatchesAndCaches(t *testing.T) {
	for _, tc := range []struct {
		name, auth, publicURL, entries string
		want                           *config.ExploreRef
	}{
		{"authenticated", "Bearer test-token", "https://grafana.example.com/external",
			`[{"type":"loki","url":"http://prom:9090/metrics","uid":"logs","orgId":1},
			  {"type":"prometheus","url":"http://PROM:9090/metrics/","uid":"prod","orgId":3}]`,
			&config.ExploreRef{UID: "prod", Type: "prometheus", OrgID: 3}},
		{"public only", "", "",
			`[{"type":"victoriametrics-metrics-datasource","url":"http://prom:9090/metrics","uid":"vm","orgId":7}]`,
			&config.ExploreRef{UID: "vm", Type: "victoriametrics-metrics-datasource", OrgID: 7}},
		{"different endpoint", "", "https://grafana.example.com",
			`[{"type":"prometheus","url":"http://prom:9090/other","uid":"other","orgId":1}]`, nil},
		{"ambiguous", "", "https://grafana.example.com",
			`[{"type":"prometheus","url":"http://prom:9090/metrics","uid":"prod","orgId":1},
			  {"type":"prometheus","url":"http://prom:9090/metrics","uid":"other","orgId":1}]`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/api/datasources" || r.Header.Get("Authorization") != tc.auth {
					t.Errorf("unexpected Grafana request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, tc.entries)
			}))
			t.Cleanup(api.Close)
			grafana := config.Component{Name: "Grafana", URL: api.URL, PublicURL: tc.publicURL, AuthHeader: tc.auth}
			if grafana.PublicURL == "" {
				grafana.URL, grafana.PublicURL = "", api.URL
			}
			prom := config.Component{Name: "Prometheus", URL: "http://prom:9090/metrics"}
			cfg := config.Config{Components: []config.Component{prom, grafana}}
			s := New(nil, nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			for range 2 {
				publicURL, ref := s.PrometheusExplore(context.Background())
				if publicURL != grafana.PublicURL || (ref == nil) != (tc.want == nil) || ref != nil && *ref != *tc.want {
					t.Fatalf("Explore = %q, %+v, want %q, %+v", publicURL, ref, grafana.PublicURL, tc.want)
				}
			}
			if calls.Load() != 1 || s.Source("Prometheus").URL != prom.URL || s.Source("Prometheus").Explore != nil {
				t.Fatalf("discovery was not cached separately from the query settings: calls=%d", calls.Load())
			}
			current := s.build(map[string]saved{"prometheus": {URL: "http://different:9090"}})
			s.current.Store(&current)
			if _, ref := s.PrometheusExplore(context.Background()); ref != nil || calls.Load() != 2 {
				t.Fatalf("settings change did not invalidate the cached match: ref=%+v, calls=%d", ref, calls.Load())
			}
		})
	}
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_datasources"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

func send(h func(http.ResponseWriter, *http.Request, auth.User), method, kind, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("kind", kind)
	rec := httptest.NewRecorder()
	h(rec, req, auth.User{Username: "admin", Role: "admin"})
	return rec
}

func TestSavedSettingsApplyAtOnceAndNeverLeakTheSecret(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE datasources, audit_log`); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: "http://env-prom:9090/", ProbePath: "/-/ready"}}}
	s := New(testPool, box, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Source("Prometheus"); got.URL != "http://env-prom:9090" || got.AuthHeader != "" {
		t.Fatalf("default: %+v", got)
	}

	rec := send(s.put, http.MethodPut, "prometheus", `{"url":"http://saved-prom:9090/","auth_type":"basic","username":"u","secret":"hunter2"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	var saved Source
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || !saved.HasSecret || saved.Origin != "saved" || saved.URL != "http://saved-prom:9090" {
		t.Fatalf("saved view: %+v err %v", saved, err)
	}
	got := s.Source("Prometheus")
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("u:hunter2")); got.URL != "http://saved-prom:9090" || got.AuthHeader != want {
		t.Fatalf("current after save: %+v", got)
	}
	if rec := send(s.list, http.MethodGet, "", ""); strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("list leaks the secret: %s", rec.Body.String())
	}

	// An empty secret keeps the saved one while the host stays; another host or another kind of sign-in must bring its own.
	if rec := send(s.put, http.MethodPut, "prometheus", `{"url":"http://saved-prom:9090/api","auth_type":"basic","username":"u2"}`); rec.Code != http.StatusOK {
		t.Fatalf("keep secret: %d %s", rec.Code, rec.Body.String())
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("u2:hunter2")); s.Source("Prometheus").AuthHeader != want {
		t.Fatalf("kept secret: %+v", s.Source("Prometheus"))
	}
	for _, call := range []func(http.ResponseWriter, *http.Request, auth.User){s.put, s.test} {
		if rec := send(call, http.MethodPut, "prometheus", `{"url":"http://other:9090","auth_type":"basic","username":"u2"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "datasources.secret_required") {
			t.Fatalf("saved secret offered to another host: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := send(s.put, http.MethodPut, "prometheus", `{"url":"http://saved-prom:9090/api","auth_type":"bearer"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "datasources.secret_required") {
		t.Fatalf("bearer without token: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(s.put, http.MethodPut, "prometheus", `{"url":"ftp://x","auth_type":"none"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "datasources.invalid_url") {
		t.Fatalf("ftp url: %d %s", rec.Code, rec.Body.String())
	}
	if got := s.Source("Prometheus").URL; got != "http://saved-prom:9090/api" {
		t.Fatalf("a rejected save changed the setting: %s", got)
	}

	if rec := send(s.deleteSaved, http.MethodDelete, "prometheus", ""); rec.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body.String())
	}
	if got := s.Source("Prometheus"); got.URL != "http://env-prom:9090" || got.AuthHeader != "" {
		t.Fatalf("after reset: %+v", got)
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('datasource.update', 'datasource.reset') AND target = 'Prometheus'`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("audit rows %d, err %v", audits, err)
	}
}

// Once the save is committed the new setting is current, even if the database cannot be reached again.
func TestCommittedSaveIsCurrentWithoutAnotherQuery(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := testPool.Exec(ctx, `TRUNCATE datasources, audit_log`); err != nil {
		t.Fatal(err)
	}
	poolConfig := testPool.Config()
	acquired := 0
	poolConfig.BeforeAcquire = func(context.Context, *pgx.Conn) bool {
		if acquired++; acquired > 1 {
			cancel() // the database is gone after the save's own transaction
		}
		return true
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	s := New(pool, box, config.Config{Components: []config.Component{{Name: "Loki", URL: "http://env-loki:3100"}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.save(ctx, auth.User{Username: "admin", Role: "admin"}, "loki", Draft{URL: "http://saved-loki:3100", AuthType: "none"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Source("Loki").URL; got != "http://saved-loki:3100" {
		t.Fatalf("current after save: %s", got)
	}
}

// A test names the first thing to fix: no address before anything about the sign-in, and a body
// without auth_type means no sign-in. None of these reach the database.
func TestTestNamesTheRealProblem(t *testing.T) {
	s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, c := range []struct{ body, code string }{
		{`{}`, "datasources.url_required"},
		{`{"auth_type":"basic"}`, "datasources.url_required"},
		{`{"auth_type":"bogus","url":"  "}`, "datasources.url_required"},
		{`{"url":"ftp://x"}`, "datasources.invalid_url"},
		{`{"url":"http://prom:9090","auth_type":"bogus"}`, "datasources.invalid_auth"},
		{`{"url":"http://prom:9090","auth_type":"basic"}`, "datasources.username_required"},
	} {
		rec := send(s.test, http.MethodPost, "prometheus", c.body)
		var got struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusBadRequest || got.Code != c.code {
			t.Errorf("%s: %d %s, want 400 %s", c.body, rec.Code, rec.Body.String(), c.code)
		}
	}
}

func TestTestWithoutAuthTypeProbesWithoutSignIn(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success"}`))
	}))
	defer upstream.Close()
	s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := send(s.test, http.MethodPost, "prometheus", `{"url":"`+upstream.URL+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// A source chosen from Grafana's catalog is queried through Grafana's proxy with Grafana's token,
// and is named after the Grafana data source.
func TestSourceThroughGrafanaUsesTheProxyAndItsToken(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE datasources, audit_log`); err != nil {
		t.Fatal(err)
	}
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer glsa_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/datasources":
			_, _ = io.WriteString(w, `[{"uid":"prod-prom","name":"生产 Prometheus","type":"prometheus","orgId":3},{"uid":"logs","name":"Logs","type":"loki","orgId":3},{"uid":"x","name":"Postgres","type":"grafana-postgresql-datasource","orgId":3}]`)
		case "/api/datasources/proxy/uid/prod-prom/api/v1/query":
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer grafana.Close()
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Components: []config.Component{
		{Name: "Prometheus", ProbePath: "/api/v1/query?query=vector(1)"},
		{Name: "Grafana", ProbePath: "/api/health"},
	}}
	s := New(testPool, box, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if rec := send(s.put, http.MethodPut, "grafana", `{"url":"`+grafana.URL+`","auth_type":"bearer","secret":"glsa_test"}`); rec.Code != http.StatusOK {
		t.Fatalf("save grafana: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(s.grafanaCatalog, http.MethodGet, "", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Postgres") || !strings.Contains(rec.Body.String(), `"kind":"loki"`) {
		t.Fatalf("catalog: %d %s", rec.Code, rec.Body.String())
	}
	// A Loki data source is not a Prometheus one.
	if rec := send(s.put, http.MethodPut, "prometheus", `{"grafana_uid":"logs"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "datasources.grafana_unknown_source") {
		t.Fatalf("wrong kind accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(s.test, http.MethodPost, "prometheus", `{"grafana_uid":"prod-prom"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("test through grafana: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(s.put, http.MethodPut, "prometheus", `{"grafana_uid":"prod-prom","url":"http://ignored:9090"}`); rec.Code != http.StatusOK {
		t.Fatalf("save through grafana: %d %s", rec.Code, rec.Body.String())
	}
	got := s.Source("Prometheus")
	if got.URL != grafana.URL+"/api/datasources/proxy/uid/prod-prom" || got.AuthHeader != "Bearer glsa_test" || got.Label != "Grafana · 生产 Prometheus" ||
		got.Explore == nil || *got.Explore != (config.ExploreRef{UID: "prod-prom", Type: "prometheus", OrgID: 3}) {
		t.Fatalf("source through grafana: %+v explore %+v", got, got.Explore)
	}
	// Another Grafana may hold another source under the same uid: pointing Grafana elsewhere drops the choice.
	if rec := send(s.put, http.MethodPut, "grafana", `{"url":"http://other-grafana:3000","auth_type":"bearer","secret":"glsa_other"}`); rec.Code != http.StatusOK {
		t.Fatalf("move grafana: %d %s", rec.Code, rec.Body.String())
	}
	if got := s.Source("Prometheus"); got.URL != "" || got.AuthHeader != "" || got.Explore != nil {
		t.Fatalf("source still bound after grafana moved: %+v", got)
	}
}
