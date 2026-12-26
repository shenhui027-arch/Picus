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
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/secrets"
	"picus/internal/testdb"
)

var testPool *pgxpool.Pool

func TestLogSourceViewPreservesEnvironmentMapping(t *testing.T) {
	for _, mapping := range []string{"", "service.environment", "custom.env"} {
		cfg := config.LogSourceConfig{
			Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-*"},
			Fields: config.LogFieldConfig{Environment: mapping},
		}
		s := &Service{cfg: config.Config{Components: []config.Component{{Name: "Elasticsearch", LogSource: &cfg}}}}
		extra, err := marshalLogSourceExtra(cfg.Engine, &cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, rows := range []map[string]saved{nil, {cfg.Engine: {Extra: extra}}} {
			src := s.view(cfg.Engine, rows)
			if src.Fields == nil || src.Fields.Environment != mapping || src.Fields.Service != "service.name" || src.Environment != "prod" {
				t.Fatalf("mapping %q, origin %s: fields=%+v binding=%q", mapping, src.Origin, src.Fields, src.Environment)
			}
		}
	}
}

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
	db := testdb.New("datasources")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

func send(h func(http.ResponseWriter, *http.Request, auth.User), method, kind, body string, query ...string) *httptest.ResponseRecorder {
	path := "/"
	if len(query) != 0 {
		path += "?" + query[0]
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("kind", kind)
	rec := httptest.NewRecorder()
	h(rec, req, auth.User{Username: "admin", Role: "admin"})
	return rec
}

func unbindPreview(t *testing.T, rec *httptest.ResponseRecorder) []unboundSource {
	t.Helper()
	var body struct {
		Items []unboundSource `json:"items"`
		Total int             `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK ||
		body.Items == nil || body.Total != len(body.Items) {
		t.Fatalf("preview: %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	return body.Items
}

func confirmUnbindQuery(items []unboundSource) string {
	tokens := make([]string, 0, len(items))
	for _, item := range items {
		tokens = append(tokens, item.ConfirmToken)
	}
	return "confirm_unbind=" + url.QueryEscape(strings.Join(tokens, ","))
}

func TestSavedAddressOverridesDiscoveryEvenAtTheFallbackURL(t *testing.T) {
	cfg, err := config.Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, nil, cfg, slog.Default())
	loki := s.Source("Loki")
	if !loki.AutoDiscover || loki.URL == "" {
		t.Fatal("expected a fallback Loki address")
	}
	savedSources := s.build(map[string]saved{"loki": {URL: loki.URL}})
	if sourceNamed(savedSources, "Loki").AutoDiscover || !sourceNamed(savedSources, "Tempo").AutoDiscover {
		t.Fatal("saving Loki must enable monitoring for Loki alone")
	}
}

func TestDiscoveryDoesNotSurviveDisableResetOrAddressChange(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, "TRUNCATE datasource_discovery, datasources, audit_log"); err != nil {
		t.Fatal(err)
	}
	load := func(address string) *Service {
		t.Helper()
		cfg := config.Config{Components: []config.Component{{Name: "Loki", URL: address, AutoDiscover: true}}}
		s := New(testPool, nil, cfg, slog.Default())
		if err := s.Load(ctx); err != nil {
			t.Fatal(err)
		}
		return s
	}
	const endpoint = "http://loki:3100"
	s := load(endpoint)
	first := s.Source("Loki")
	if err := s.ConfirmDiscovery(ctx, first); err != nil {
		t.Fatal(err)
	}
	if rec := send(s.put, http.MethodPut, "loki", `{"url":"","auth_type":"bearer"}`); rec.Code != http.StatusOK || !s.Source("Loki").Disabled {
		t.Fatalf("disable: %d", rec.Code)
	}
	if rec := send(s.deleteSaved, http.MethodDelete, "loki", ""); rec.Code != http.StatusOK {
		t.Fatalf("reset: %d", rec.Code)
	}
	if err := s.ConfirmDiscovery(ctx, first); err != nil {
		t.Fatal(err)
	}
	if c := s.Source("Loki"); c.Disabled || !c.AutoDiscover || c.Discovered || load(endpoint).Source("Loki").Discovered {
		t.Fatal("a late probe reactivated a reset source")
	}
	if err := s.ConfirmDiscovery(ctx, s.Source("Loki")); err != nil {
		t.Fatal(err)
	}
	if !load(endpoint).Source("Loki").Discovered {
		t.Fatal("fresh confirmation was lost")
	}
	if load("http://different:3100").Source("Loki").Discovered || load(endpoint).Source("Loki").Discovered {
		t.Fatal("switching endpoints kept stale discovery state")
	}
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
	if _, err := s.save(ctx, auth.User{Username: "admin", Role: "admin"}, "loki", Draft{URL: "http://saved-loki:3100", AuthType: "none"}, nil); err != nil {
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

func TestResetGrafanaConfirmsBindingsAcrossReplicas(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `TRUNCATE datasources, audit_log`); err != nil {
		t.Fatal(err)
	}
	lockProbe, err := pgx.Connect(ctx, testPool.Config().ConnConfig.ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer lockProbe.Close(ctx)
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var lockAvailable bool
		err := lockProbe.QueryRow(r.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended('picus.datasources', 0))`).Scan(&lockAvailable)
		if err != nil || lockAvailable {
			t.Errorf("datasource lock during the catalog lookup: available=%v, err=%v", lockAvailable, err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `[{"uid":"prod-prom","name":"Production","type":"prometheus"},{"uid":"logs","name":"Logs","type":"loki"}]`)
	}))
	defer grafana.Close()

	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: "http://default-prom:9090"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	writer := New(testPool, box, cfg, log)
	binder := New(testPool, box, cfg, log)
	resetter := New(testPool, box, cfg, log)
	if rec := send(writer.put, http.MethodPut, "grafana", `{"url":"`+grafana.URL+`","auth_type":"bearer","secret":"test-token"}`); rec.Code != http.StatusOK {
		t.Fatalf("save Grafana: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(binder.put, http.MethodPut, "prometheus", `{"grafana_uid":"prod-prom"}`); rec.Code != http.StatusOK {
		t.Fatalf("bind from another replica: %d %s", rec.Code, rec.Body.String())
	}

	preview := func() []unboundSource {
		return unbindPreview(t, send(resetter.deleteSaved, http.MethodDelete, "grafana", "", "dry_run=1"))
	}
	initial := preview()
	if len(initial) != 1 || initial[0].Kind != "prometheus" || initial[0].Name != "Prometheus" ||
		initial[0].GrafanaName != "Production" || initial[0].FallbackURL != "http://default-prom:9090" || initial[0].ConfirmToken == "" {
		t.Fatalf("initial reset preview: %+v", initial)
	}
	if rec := send(resetter.deleteSaved, http.MethodDelete, "grafana", ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "datasources.unbind_changed") {
		t.Fatalf("unconfirmed reset: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(binder.put, http.MethodPut, "loki", `{"grafana_uid":"logs"}`); rec.Code != http.StatusOK {
		t.Fatalf("add a binding after the preview: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(resetter.deleteSaved, http.MethodDelete, "grafana", "", confirmUnbindQuery(initial)); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "datasources.unbind_changed") {
		t.Fatalf("stale reset: %d %s", rec.Code, rec.Body.String())
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'datasource.reset'`).Scan(&audits); err != nil || audits != 0 {
		t.Fatalf("preview and rejected resets wrote audit rows: %d, %v", audits, err)
	}
	current := preview()
	if len(current) != 2 || current[0].Kind != "loki" || current[1] != initial[0] {
		t.Fatalf("bindings after rejected reset: %+v", current)
	}
	rec := send(resetter.deleteSaved, http.MethodDelete, "grafana", "", confirmUnbindQuery(current))
	var reset Source
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil || rec.Code != http.StatusOK ||
		reset.Origin != "default" || !slices.Equal(reset.Unbound, current) {
		t.Fatalf("confirmed reset: %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if got := resetter.Source("Prometheus").URL; got != "http://default-prom:9090" {
		t.Fatalf("Prometheus fallback URL: %q", got)
	}
	if len(preview()) != 0 {
		t.Fatal("bindings remained after reset")
	}
	if rec := send(writer.put, http.MethodPut, "loki", `{"grafana_uid":"logs"}`); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "datasources.grafana_not_configured") {
		t.Fatalf("bind with the old Grafana cached by another replica: %d %s", rec.Code, rec.Body.String())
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
		{Name: "Prometheus", URL: "http://default-prom:9090", ProbePath: "/api/v1/query?query=vector(1)"},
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
	draft := `{"url":"http://other-grafana:3000","auth_type":"bearer","secret":"glsa_other"}`
	var auditsBefore, auditsAfter int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM audit_log").Scan(&auditsBefore); err != nil {
		t.Fatal(err)
	}
	preview := func() []unboundSource {
		return unbindPreview(t, send(s.put, http.MethodPut, "grafana", draft, "dry_run=1"))
	}
	initial := preview()
	if len(initial) != 1 || initial[0].Kind != "prometheus" || initial[0].FallbackURL != "http://default-prom:9090" || initial[0].ConfirmToken == "" {
		t.Fatalf("initial preview: %+v", initial)
	}
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM audit_log").Scan(&auditsAfter); err != nil || auditsAfter != auditsBefore {
		t.Fatalf("preview audit count: %d -> %d (%v)", auditsBefore, auditsAfter, err)
	}
	if s.Source("Grafana").URL != grafana.URL || s.Source("Prometheus").URL != got.URL {
		t.Fatal("preview changed the active sources")
	}
	if rec := send(s.put, http.MethodPut, "grafana", draft); rec.Code != http.StatusConflict {
		t.Fatalf("unconfirmed save: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := testPool.Exec(ctx, `UPDATE datasources SET updated_at = updated_at + interval '1 second' WHERE kind = 'prometheus'`); err != nil {
		t.Fatal(err)
	}
	if rec := send(s.put, http.MethodPut, "grafana", draft, confirmUnbindQuery(initial)); rec.Code != http.StatusConflict {
		t.Fatalf("stale binding revision: %d %s", rec.Code, rec.Body.String())
	}
	initial = preview()
	if rec := send(s.put, http.MethodPut, "loki", `{"grafana_uid":"logs"}`); rec.Code != http.StatusOK {
		t.Fatalf("save Loki through Grafana: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(s.put, http.MethodPut, "grafana", draft, confirmUnbindQuery(initial)); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "datasources.unbind_changed") {
		t.Fatalf("stale preview: %d %s", rec.Code, rec.Body.String())
	}
	if s.Source("Grafana").URL != grafana.URL || s.Source("Prometheus").URL != got.URL {
		t.Fatal("stale confirmation changed the active sources")
	}
	current := preview()
	if len(current) != 2 || current[0].Kind != "loki" || current[0].GrafanaName != "Logs" || current[0].FallbackURL != "" {
		t.Fatalf("preview after Loki binding: %+v", current)
	}
	rec := send(s.put, http.MethodPut, "grafana", draft, confirmUnbindQuery(current))
	var saved Source
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || rec.Code != http.StatusOK ||
		len(saved.Unbound) != 2 || saved.Unbound[0] != current[0] || saved.Unbound[1] != current[1] {
		t.Fatalf("move grafana: %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if got := s.Source("Prometheus"); got.URL != "http://default-prom:9090" || got.AuthHeader != "" || got.Explore != nil {
		t.Fatalf("source still bound after grafana moved: %+v", got)
	}
}

func TestLogStoreDraftValidationAndAuthHeader(t *testing.T) {
	s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, tc := range []struct {
		kind, body, code string
		handler          func(http.ResponseWriter, *http.Request, auth.User)
	}{
		{"elasticsearch", `{"url":"http://es:9200"}`, "datasources.indices_required", s.put},
		{"elasticsearch", `{"url":"http://es:9200","indices":["*"]}`, "datasources.invalid_index", s.put},
		{"elasticsearch", `{"url":"http://es:9200","indices":["_all"]}`, "datasources.invalid_index", s.put},
		{"elasticsearch", `{"url":"http://es:9200","indices":["logs-*"],"environment":"bad env!"}`, "datasources.invalid_environment", s.put},
		{"elasticsearch", `{"url":"http://es:9200","indices":["logs-*"],"fields":{"timestamp":"../bad"}}`, "datasources.invalid_field", s.put},
		{"opensearch", `{"url":"http://os:9200","indices":["logs-*"],"engine":"loki"}`, "datasources.invalid_engine", s.put},
		{"prometheus", `{"url":"http://prom:9090","auth_type":"api_key","secret":"x"}`, "datasources.invalid_auth", s.test},
	} {
		rec := send(tc.handler, http.MethodPut, tc.kind, tc.body)
		var got struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusBadRequest || got.Code != tc.code {
			t.Errorf("%s %s: %d %s, want 400 %s", tc.kind, tc.body, rec.Code, rec.Body.String(), tc.code)
		}
	}

	if got := authHeader("api_key", "", []byte("id1:key1")); got != "ApiKey "+base64.StdEncoding.EncodeToString([]byte("id1:key1")) {
		t.Fatalf("api_key raw id:key = %q", got)
	}
	if got := authHeader("api_key", "", []byte("alreadyEncodedToken")); got != "ApiKey alreadyEncodedToken" {
		t.Fatalf("api_key pre-encoded = %q", got)
	}
}

func TestLogStoreReadOnlyProbeDetectsEngineVersionAndPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, kind, version, dist, tagline string
		rootStatus, idxStatus              int
		wantStatus, wantEngine             string
	}{
		{"ES 7.17 ok", "elasticsearch", "7.17.24", "elasticsearch", "You Know, for Search", 200, 200, "ok", "elasticsearch"},
		{"ES 8.19 ok", "elasticsearch", "8.19.0", "", "You Know, for Search", 200, 200, "ok", "elasticsearch"},
		{"OpenSearch 2.19 ok", "opensearch", "2.19.0", "opensearch", "The OpenSearch Project: https://opensearch.org/", 200, 200, "ok", "opensearch"},
		{"Root forbidden", "elasticsearch", "8.19.0", "", "", 403, 200, "forbidden", ""},
		{"Index forbidden", "elasticsearch", "8.19.0", "", "You Know, for Search", 200, 403, "forbidden", "elasticsearch"},
		{"Index missing", "opensearch", "2.19.0", "opensearch", "The OpenSearch Project", 200, 404, "unreachable", "opensearch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				if r.URL.Path == "/" {
					w.WriteHeader(tc.rootStatus)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"cluster_name": "prod-logs",
						"tagline":      tc.tagline,
						"version":      map[string]any{"number": tc.version, "distribution": tc.dist},
					})
					return
				}
				if strings.HasSuffix(r.URL.Path, "/_search") {
					w.WriteHeader(tc.idxStatus)
					_, _ = io.WriteString(w, `{"hits":{"hits":[]}}`)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()

			s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			body := `{"url":"` + srv.URL + `","auth_type":"api_key","secret":"id:tok","environment":"prod","indices":["logs-prod-*"]}`
			rec := send(s.test, http.MethodPost, tc.kind, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var res LogStoreProbeResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			if res.Status != tc.wantStatus || res.DetectedEngine != tc.wantEngine {
				t.Fatalf("probe = %+v, want status=%s engine=%s", res, tc.wantStatus, tc.wantEngine)
			}
			if tc.wantStatus == "ok" && (res.Version != tc.version || len(res.IndicesAccessible) != 1) {
				t.Fatalf("ok probe metadata missing: %+v", res)
			}
			for _, m := range methods {
				if m != http.MethodGet {
					t.Fatalf("probe used non-GET method: %v", methods)
				}
			}
		})
	}
}

func TestLogStoreIncompleteReadIsNotAnEmptyIndex(t *testing.T) {
	for _, reply := range []string{"<html>login</html>", `{}`, `{"timed_out":true,"hits":{"hits":[]}}`, `{"_shards":{"failed":1},"hits":{"hits":[]}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				_, _ = io.WriteString(w, `{"version":{"number":"8.19.0"}}`)
				return
			}
			_, _ = io.WriteString(w, reply)
		}))
		s := &Service{probeClient: srv.Client()}
		comp := config.Component{URL: srv.URL}
		cfg := config.LogSourceConfig{Engine: "elasticsearch", Indices: []string{"logs-*"}}
		probe := probeLogStore(t.Context(), s.probeClient, comp, cfg)
		inspect := s.inspectLogStore(t.Context(), cfg.Engine, comp, cfg.Indices)
		srv.Close()
		if probe.Status != "unreachable" || inspect.Status != "unreachable" || inspect.Capabilities["read_only_search"] {
			t.Fatalf("reply %q: probe=%+v inspect=%+v", reply, probe, inspect)
		}
	}
}

func TestInferESFieldsOnCustomNonECSDocs(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, `{"cluster_name":"logs","version":{"number":"8.15.0"}}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/_search") {
			_, _ = io.WriteString(w, `{"hits":{"hits":[
				{"_source":{"ts":"2026-12-25T10:00:00Z","app_name":"checkout-api","lvl":"ERROR","x_trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","msg":"failed to charge order 1024 timeout","hostname":"prod-node-01","env":"prod"}},
				{"_source":{"ts":"2026-12-25T10:00:02Z","app_name":"payment-svc","lvl":"WARN","x_trace_id":"7af92f3577b34da6a3ce929d0e0e1111","msg":"retrying gateway call after 502 error","hostname":"prod-node-02","env":"prod"}}
			]}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.probeClient = srv.Client()

	body := `{"url":"` + srv.URL + `","auth_type":"none","indices":["app-logs-*"]}`
	rec := send(s.inferFields, http.MethodPost, "elasticsearch", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("infer-fields status %d: %s", rec.Code, rec.Body.String())
	}
	var res InspectResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "ok" || res.SampledCount != 2 || res.Fields == nil {
		t.Fatalf("unexpected infer result: %+v", res)
	}
	f := res.Fields
	if f.Timestamp != "ts" || f.Service != "app_name" || f.Level != "lvl" || f.TraceID != "x_trace_id" ||
		f.Message != "msg" || f.Host != "hostname" || f.Environment != "env" {
		t.Fatalf("inferred fields mismatch: got %+v (confidence=%+v)", f, res.Confidence)
	}
	for _, key := range []string{"timestamp", "service", "level", "trace_id", "message", "host", "environment"} {
		if res.Confidence[key] != "high" {
			t.Fatalf("expected high confidence for %s, got %q", key, res.Confidence[key])
		}
	}
	if len(res.PreviewRows) != 2 || len(res.DetectedServices) != 2 {
		t.Fatalf("expected 2 preview rows and 2 services: %+v", res)
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("infer-fields MUST be strictly GET read-only, saw %v", methods)
		}
	}
}

func TestInspectGrafanaUIDGuard(t *testing.T) {
	s := New(nil, nil, config.Config{
		Components: []config.Component{
			{Name: "Grafana", URL: "http://grafana:3000", AuthHeader: "Bearer test"},
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for _, kind := range []string{"elasticsearch", "opensearch", "alertmanager", "grafana"} {
		rec := send(s.inspect, http.MethodPost, kind, `{"grafana_uid":"some-uid"}`)
		var got struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusBadRequest || got.Code != "datasources.grafana_kind" {
			t.Errorf("inspect %s with grafana_uid: got %d %s, want 400 datasources.grafana_kind", kind, rec.Code, rec.Body.String())
		}
	}

	// Oversized grafana_uid on allowed kind returns datasources.invalid_grafana_uid.
	longUID := strings.Repeat("a", maxGrafanaUID+1)
	rec := send(s.inspect, http.MethodPost, "prometheus", `{"grafana_uid":"`+longUID+`"}`)
	var got struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusBadRequest || got.Code != "datasources.invalid_grafana_uid" {
		t.Fatalf("inspect prometheus with long grafana_uid: got %d %s, want 400 datasources.invalid_grafana_uid", rec.Code, rec.Body.String())
	}
}

func TestInspectAllExternalDatasources(t *testing.T) {
	t.Run("loki", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("non-GET method %s", r.Method)
			}
			switch r.URL.Path {
			case "/loki/api/v1/labels":
				_, _ = io.WriteString(w, `{"status":"success","data":["service_name","level","env","host"]}`)
			case "/loki/api/v1/label/service_name/values":
				_, _ = io.WriteString(w, `{"status":"success","data":["checkout","orders"]}`)
			case "/loki/api/v1/query_range":
				_, _ = io.WriteString(w, `{"status":"success","data":{"result":[{"stream":{"service_name":"checkout","level":"error"},"values":[["1700000000000000000","{\"msg\":\"boom\"}"]]}]}}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.probeClient = srv.Client()
		rec := send(s.inspect, http.MethodPost, "loki", `{"url":"`+srv.URL+`"}`)
		var res InspectResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Status != "ok" ||
			res.Fields == nil || res.Fields.Service != "service_name" || !res.Capabilities["json_logs"] || len(res.DetectedServices) != 2 {
			t.Fatalf("loki inspect failed: %d %+v", rec.Code, res)
		}
	})

	t.Run("tempo", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/search/tags":
				_, _ = io.WriteString(w, `{"scopes":[{"name":"resource","tags":["service.name"]},{"name":"span","tags":["http.status_code"]}]}`)
			case "/api/v2/search/tag/resource.service.name/values":
				_, _ = io.WriteString(w, `{"tagValues":[{"value":"frontend"},{"value":"checkout"}]}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.probeClient = srv.Client()
		rec := send(s.inspect, http.MethodPost, "tempo", `{"url":"`+srv.URL+`"}`)
		var res InspectResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Status != "ok" ||
			!res.Capabilities["traceql"] || len(res.DetectedServices) != 2 {
			t.Fatalf("tempo inspect failed: %d %+v", rec.Code, res)
		}
	})

	t.Run("prometheus", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/status/buildinfo":
				_, _ = io.WriteString(w, `{"status":"success","data":{"version":"2.53.0"}}`)
			case "/api/v1/label/__name__/values":
				_, _ = io.WriteString(w, `{"status":"success","data":["node_memory_MemAvailable_bytes","traces_spanmetrics_calls_total","container_memory_working_set_bytes"]}`)
			case "/api/v1/labels":
				_, _ = io.WriteString(w, `{"status":"success","data":["instance","job","service"]}`)
			case "/api/v1/label/service/values":
				_, _ = io.WriteString(w, `{"status":"success","data":["checkout","payment"]}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.probeClient = srv.Client()
		rec := send(s.inspect, http.MethodPost, "prometheus", `{"url":"`+srv.URL+`"}`)
		var res InspectResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Status != "ok" ||
			res.Version != "2.53.0" || !res.Capabilities["spanmetrics"] || !res.Capabilities["node_exporter"] || len(res.Recommendations) == 0 {
			t.Fatalf("prometheus inspect failed: %d %+v", rec.Code, res)
		}
	})

	t.Run("alertmanager", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/status":
				_, _ = io.WriteString(w, `{"versionInfo":{"version":"0.27.0"},"config":{"original":"receivers:\n- name: picus\n  webhook_configs:\n  - url: http://picus:8080/api/v1/alerts/webhook\n- name: slack\n"}}`)
			case "/api/v2/alerts":
				_, _ = io.WriteString(w, `[{"labels":{"alertname":"HighCPU"}}]`)
			case "/api/v2/silences":
				_, _ = io.WriteString(w, `[{"status":{"state":"active"}}]`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.probeClient = srv.Client()
		rec := send(s.inspect, http.MethodPost, "alertmanager", `{"url":"`+srv.URL+`"}`)
		var res InspectResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Status != "ok" ||
			res.Version != "0.27.0" || !res.Capabilities["picus_webhook"] || len(res.DetectedReceivers) != 2 {
			t.Fatalf("alertmanager inspect failed: %d %+v", rec.Code, res)
		}
	})

	t.Run("grafana", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/datasources" {
				_, _ = io.WriteString(w, `[{"uid":"prom1","name":"Prod Prom","type":"prometheus","orgId":1},{"uid":"loki1","name":"Prod Loki","type":"loki","orgId":1}]`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		s.probeClient = srv.Client()
		rec := send(s.inspect, http.MethodPost, "grafana", `{"url":"`+srv.URL+`","auth_type":"bearer","secret":"glsa_test"}`)
		var res InspectResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 || res.Status != "ok" ||
			!res.Capabilities["has_prometheus"] || !res.Capabilities["has_loki"] || res.SampledCount != 2 {
			t.Fatalf("grafana inspect failed: %d %+v", rec.Code, res)
		}
	})
}
