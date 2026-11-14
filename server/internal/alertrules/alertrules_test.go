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
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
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
	_, err = validate(Input{Name: "Long", Expr: "up == 0", Severity: "info", Summary: strings.Repeat("x", maxSummaryBytes+1)})
	if !errors.As(err, &refusal) || refusal.code != "alertrules.annotation_too_long" {
		t.Fatalf("over-long summary: %v", err)
	}
}

// Prometheus rewrites what it loads, so a custom rule must read as it was saved; and what a rule
// is called (built-in, custom, external) follows why the rules are read only.
func TestListedCustomRulesReadAsSaved(t *testing.T) {
	stored := []Stored{
		{ID: 7, Name: "Slow", Expr: "sum(rate(x[90s])) by (job) > 1 # p99", For: "5m", Severity: "error", Labels: map[string]string{"team": "ops"}, Summary: "慢", Enabled: true},
		{ID: 8, Name: "Off", Expr: "up == 0", Severity: "info", Labels: map[string]string{}},
	}
	groups := []v1.RuleGroup{
		{Name: "picus-host", File: "/etc/prometheus/rules/host.yml", Rules: v1.Rules{v1.AlertingRule{Name: "HostDown", Query: "up == 0", State: "inactive"}}},
		{Name: groupName, File: "/etc/prometheus/rules-custom/" + fileName, Rules: v1.Rules{
			v1.AlertingRule{Name: "Slow", Query: "sum by (job) (rate(x[1m30s])) > 1", State: "firing", Health: "ok"},
			v1.AlertingRule{Name: "Stray", Query: "vector(1)", State: "inactive"},
		}},
	}
	byName := func(items []Rule) map[string]Rule {
		out := map[string]Rule{}
		for _, item := range items {
			out[item.Name] = item
		}
		return out
	}

	got := byName(merge(groups, stored, "not_configured", nil))
	slow := got["Slow"]
	if slow.Expr != stored[0].Expr || slow.For != "5m" || slow.Annotations["summary"] != "慢" || slow.Labels["team"] != "ops" ||
		slow.ID == nil || *slow.ID != 7 || slow.State != "firing" || slow.Source != "custom" {
		t.Fatalf("loaded custom rule: %+v", slow)
	}
	if got["HostDown"].Source != "builtin" || got["Stray"].ID != nil || got["Stray"].Source != "custom" || got["Off"].State != "disabled" {
		t.Fatalf("not configured: %+v", got)
	}

	// With the data source elsewhere, the saved rules are still listed; whether the bundled
	// Prometheus goes on evaluating the enabled one cannot be told from here.
	got = byName(merge(groups[:1], stored, "external_source", nil))
	if got["HostDown"].Source != "external" || got["Slow"].State != "unknown" || got["Slow"].Source != "custom" || got["Off"].State != "disabled" {
		t.Fatalf("external source: %+v", got)
	}
}

// loadedRules stands in for the rules API of Prometheus: one built-in rule, plus whatever the rule
// file in dir holds, unless ignoreFile says its rule_files do not cover that directory.
type loadedRules struct {
	dir        string
	ignoreFile bool
}

func (l *loadedRules) AlertRules(context.Context) ([]v1.RuleGroup, error) {
	groups := []v1.RuleGroup{{Name: "picus-host", File: "/etc/prometheus/rules/host.yml", Rules: v1.Rules{v1.AlertingRule{Name: "HostDown"}}}}
	content, err := os.ReadFile(filepath.Join(l.dir, fileName))
	if err != nil || l.ignoreFile {
		return groups, nil
	}
	parsed, _ := rulefmt.Parse(content, false)
	for _, g := range parsed.Groups {
		group := v1.RuleGroup{Name: g.Name, File: "/etc/prometheus/rules-custom/" + fileName}
		for _, r := range g.Rules {
			group.Rules = append(group.Rules, v1.AlertingRule{Name: r.Alert, Query: r.Expr})
		}
		groups = append(groups, group)
	}
	return groups, nil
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
	var failures atomic.Int32 // how many of the next reloads Prometheus refuses
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failures.Add(-1) >= 0 {
			http.Error(w, "failed to reload config: bad rule file", http.StatusInternalServerError)
		}
	}))
	defer prometheus.Close()
	dir := t.TempDir()
	loaded := &loadedRules{dir: dir}
	s := New(testPool, loaded, nil, config.Config{RulesDir: dir, PrometheusReloadURL: prometheus.URL + "/-/reload"},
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

	failures.Store(1) // the reload of the new file fails; the one after putting the old file back works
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

	// A reload that succeeds without loading the file (rule_files does not cover the directory) fails the save too.
	failures.Store(0)
	loaded.ignoreFile = true
	rec = create(`{"name":"Other","expr":"up == 0","severity":"critical"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "alertrules.not_loaded") {
		t.Fatalf("create when the file is not loaded: %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("file not restored:\n%s", after)
	}
	loaded.ignoreFile = false

	// Alerts of two rules with one name would merge into one incident.
	if rec := create(`{"name":"HostDown","expr":"up == 0","severity":"critical"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "alertrules.name_conflict") {
		t.Fatalf("create with the name of a built-in rule: %d %s", rec.Code, rec.Body.String())
	}
}
