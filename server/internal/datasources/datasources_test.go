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
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/secrets"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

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
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: "http://env-prom:9090/", ReadyPath: "/-/ready"}}}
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
		}
	}))
	defer upstream.Close()
	s := New(nil, nil, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := send(s.test, http.MethodPost, "prometheus", `{"url":"`+upstream.URL+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
