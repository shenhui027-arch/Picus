package alertrules

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/prometheus/model/rulefmt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/incidents"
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
	const name = "picus_test_alertrules"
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

// The severities offered in the form are the only link to incidents: each must raise its own level.
func TestSeveritiesRaiseTheirIncidentSeverity(t *testing.T) {
	want := []string{"P1", "P2", "P3", "P4"}
	if len(severities) != len(want) {
		t.Fatalf("severities: %+v", severities)
	}
	for i, s := range severities {
		if got := incidents.SeverityOf(s.Value); got != want[i] || s.IncidentSeverity != want[i] {
			t.Fatalf("%s: incidents says %s, the form says %s, want %s", s.Value, got, s.IncidentSeverity, want[i])
		}
	}
}

func TestValidRuleRendersToAFilePrometheusLoadsAndBadExprIsRefused(t *testing.T) {
	rule, err := validate(Input{Name: "DiskFull", Expr: `disk_used_ratio > 0.9`, For: "300s", Severity: "warning",
		Labels: map[string]string{"team": "ops"}, Summary: "{{ $labels.instance }} 磁盘快满了"})
	if err != nil {
		t.Fatal(err)
	}
	content, err := render([]Stored{rule})
	if err != nil {
		t.Fatal(err)
	}
	groups, errs := rulefmt.Parse(content, false)
	if len(errs) > 0 {
		t.Fatalf("%v\n%s", errs, content)
	}
	got := groups.Groups[0].Rules[0]
	if groups.Groups[0].Name != groupName || got.Alert != "DiskFull" || got.Expr != rule.Expr || time.Duration(got.For) != 5*time.Minute ||
		got.Labels["severity"] != "warning" || got.Labels["team"] != "ops" || got.Annotations["summary"] != rule.Summary {
		t.Fatalf("rendered: %+v", got)
	}

	_, err = validate(Input{Name: "Broken", Expr: `rate(x[5m]`, Severity: "critical"})
	var refusal *apiError
	if !errors.As(err, &refusal) || refusal.code != "alertrules.expr_invalid" || refusal.params["detail"] == "" {
		t.Fatalf("bad expression: %v", err)
	}
}

type fixedSource string

func (f fixedSource) Source(string) config.Component {
	return config.Component{Name: "Prometheus", URL: string(f)}
}

func TestFailedReloadPutsTheFileBackAndSavesNothing(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE alert_rules, audit_log`); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "failed to reload config: bad rule file", http.StatusInternalServerError)
		}
	}))
	defer prometheus.Close()
	dir := t.TempDir()
	s := New(testPool, nil, nil, config.Config{RulesDir: dir, PrometheusReloadURL: prometheus.URL + "/-/reload"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseSources(fixedSource(prometheus.URL))
	create := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, apiPrefix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.create(rec, req, auth.User{Username: "admin", Role: "admin"})
		return rec
	}
	path := filepath.Join(dir, fileName)

	if rec := create(`{"name":"HighLoad","expr":"node_load1 > 4","for":"5m","severity":"warning"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	before, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(before), "HighLoad") {
		t.Fatalf("file after create: %v\n%s", err, before)
	}

	fail.Store(true)
	rec := create(`{"name":"Other","expr":"up == 0","severity":"critical"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "alertrules.reload_failed") {
		t.Fatalf("create with failing reload: %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("file not restored:\n%s", after)
	}
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM alert_rules WHERE name = 'Other'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rows named Other: %d %v", count, err)
	}
}
