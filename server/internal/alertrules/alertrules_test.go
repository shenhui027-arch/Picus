package alertrules

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/prometheus/model/rulefmt"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/store"
	"picus/internal/telemetry"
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
	rule, problem := validate(Input{Name: "DiskFull", Expr: `disk_used_ratio > 0.9`, For: "300s", Severity: "warning",
		Labels: map[string]string{"team": "ops"}, Summary: "{{ $labels.instance }} 磁盘快满了"})
	if problem != nil {
		t.Fatal(problem)
	}
	content, err := render([]ruleSpec{rule})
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

	_, problem = validate(Input{Name: "Broken", Expr: `rate(x[5m]`, Severity: "critical"})
	if problem == nil || problem.Code != "alertrules.expr_invalid" || problem.Params["detail"] == "" {
		t.Fatalf("bad expression: %v", problem)
	}
	_, problem = validate(Input{Name: "Long", Expr: "up == 0", Severity: "info", Summary: strings.Repeat("x", maxSummaryBytes+1)})
	if problem == nil || problem.Code != "alertrules.annotation_too_long" {
		t.Fatalf("over-long summary: %v", problem)
	}
}

func writeRuleYAML(t *testing.T, root, name, data string) string {
	t.Helper()
	path := filepath.Join(root, Dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuildRuleLayersAndFieldErrors(t *testing.T) {
	root := t.TempDir()
	d, _ := catalog.Lookup(Dir)
	if d.WriteRole != "admin" {
		t.Fatalf("alert-rules write role: %q", d.WriteRole)
	}
	site := writeRuleYAML(t, root, "local.yaml", "name: DiskFull\nexpr: up == 0\nseverity: warning\nlabels: {team: ops}\n")
	writeRuleYAML(t, root, "ui/"+catalog.FileName("DiskFull")+".yaml", "name: DiskFull\nlabels: {}\nenabled: false\n")
	value, err := buildRules(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.rules) != 1 || value.rules[0].Expr != "up == 0" || len(value.rules[0].Labels) != 0 ||
		value.rules[0].Enabled || value.enabled != 0 || !slices.Equal(value.rules[0].layers, []string{"file", "ui"}) {
		t.Fatalf("merged rules: %+v", value)
	}

	writeRuleYAML(t, root, "local.yaml", "name: DiskFull\nexpr: rate(x[5m]\nseverity: warning\n")
	ui := writeRuleYAML(t, root, "ui/"+catalog.FileName("OnlyUI")+".yaml", "name: OnlyUI\nenabled: false\n")
	_, err = d.Build(root)
	problems, _ := catalog.SplitIssues(err)
	if len(problems) != 2 {
		t.Fatalf("build returned %v", err)
	}
	for i, want := range []string{site, ui} {
		var field catalog.FieldError
		if !errors.As(problems[i], &field) || field.File != want || field.Path != "$.expr" {
			t.Fatalf("error %d: %v, want %s:$.expr", i, problems[i], want)
		}
	}
	writeRuleYAML(t, root, "local.yaml", "name: DiskFull\nexpr: up == 0\nseverity: warning\n")
	writeRuleYAML(t, root, "ui/"+catalog.FileName("OnlyUI")+".yaml", "name: OnlyUI\nexpr: up == 0\n")
	_, err = d.Build(root)
	var field catalog.FieldError
	if !errors.As(err, &field) || field.File != ui || field.Path != "$.severity" {
		t.Fatalf("missing severity: %v", err)
	}
}

func TestListedCustomRulesUseCatalogValues(t *testing.T) {
	rules := []customRule{
		{ruleSpec: ruleSpec{Name: "Slow", Expr: "sum(rate(x[90s])) by (job) > 1 # p99", For: "5m", Severity: "error",
			Labels: map[string]string{"team": "ops"}, Summary: "慢", Enabled: true}, layers: []string{"file", "ui"}},
		{ruleSpec: ruleSpec{Name: "Off", Expr: "up == 0", Severity: "info"}, layers: []string{"file"}},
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
	at, actor := time.Now(), "ops"
	versions := map[string]catalogedit.VersionInfo{"Slow": {Version: 7, UpdatedAt: &at, UpdatedBy: &actor}}
	got := byName(merge(groups, rules, versions, "not_configured", nil))
	slow := got["Slow"]
	if slow.Expr != rules[0].Expr || slow.For != "5m" || slow.Annotations["summary"] != "慢" || slow.Labels["team"] != "ops" ||
		slow.Version != 7 || slow.UpdatedAt != &at || slow.UpdatedBy != &actor || slow.State != "firing" ||
		slow.Source != "custom" || slow.CatalogSource != "ui" || !slices.Equal(slow.CatalogLayers, []string{"file", "ui"}) {
		t.Fatalf("loaded custom rule: %+v", slow)
	}
	if _, exists := got["Stray"]; exists || got["HostDown"].Source != "builtin" ||
		got["Off"].State != "disabled" || got["Off"].CatalogSource != "file" || got["Off"].Version != 0 ||
		got["Off"].UpdatedAt != nil || got["Off"].UpdatedBy != nil || got["HostDown"].CatalogLayers == nil ||
		len(got["HostDown"].CatalogLayers) != 0 || got["HostDown"].CatalogSource != "" {
		t.Fatalf("not configured: %+v", got)
	}
	got = byName(merge(groups[:1], rules, versions, "external_source", nil))
	if got["HostDown"].Source != "external" || got["Slow"].State != "unknown" || got["Slow"].Source != "custom" {
		t.Fatalf("external source: %+v", got)
	}
}

type fixedSource string

func (f fixedSource) Source(string) config.Component {
	return config.Component{Name: "Prometheus", URL: string(f)}
}

func TestCatalogWritePublishesAndRevertsOnFailure(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	dir, root := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, fileName)
	var failReload, ignoreFile atomic.Bool
	var reloads, reads atomic.Int32
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/-/reload":
			reloads.Add(1)
			if failReload.Swap(false) {
				http.Error(w, "failed to reload config: bad rule file", http.StatusInternalServerError)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/rules":
			reads.Add(1)
			groups := []map[string]any{{
				"name": "picus-host", "file": "/etc/prometheus/rules/host.yml",
				"rules": []map[string]any{{"type": "alerting", "name": "HostDown", "query": "up == 0"}},
			}}
			if data, err := os.ReadFile(path); err == nil && !ignoreFile.Load() {
				parsed, errs := rulefmt.Parse(data, false)
				if len(errs) != 0 {
					http.Error(w, "bad rules file", http.StatusInternalServerError)
					return
				}
				for _, group := range parsed.Groups {
					var rules []map[string]any
					for _, rule := range group.Rules {
						rules = append(rules, map[string]any{"type": "alerting", "name": rule.Alert, "query": rule.Expr})
					}
					groups = append(groups, map[string]any{"name": group.Name, "file": "/etc/prometheus/rules-custom/" + fileName, "rules": rules})
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"groups": groups}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer prometheus.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Defaults()
	cfg.RulesDir, cfg.PrometheusReloadURL = dir, prometheus.URL+"/-/reload"
	telemetryModule := telemetry.New(cfg, log)
	source := fixedSource(prometheus.URL)
	telemetryModule.UseSources(source)
	previousService, previousRules := activeService.Load(), activeRules.Load()
	t.Cleanup(func() {
		activeService.Store(previousService)
		activeRules.Store(previousRules)
	})
	s := New(testPool, telemetryModule, nil, cfg, log)
	s.UseSources(source)
	if err := catalog.Activate(root); err != nil {
		t.Fatal(err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("catalog-test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, "INSERT INTO users (username, password_hash, role) VALUES ('catalog-editor', $1, 'admin')", string(hash)); err != nil {
		t.Fatal(err)
	}
	handler := httpapi.New(auth.NewService(testPool), cfg, "test", nil, log, testPool.Ping, catalogedit.New(testPool, root, log))
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	login := request(http.MethodPost, "/api/v1/auth/login", `{"username":"catalog-editor","password":"catalog-test"}`, nil)
	if login.Code != http.StatusOK || len(login.Result().Cookies()) == 0 {
		t.Fatalf("login: %d %s", login.Code, login.Body)
	}
	cookie := login.Result().Cookies()[0]
	const catalogPath = "/api/v1/catalog/alert-rules"
	check := func(t *testing.T, method, path, body string, status int, code string) {
		t.Helper()
		rec := request(method, catalogPath+path, body, cookie)
		var failure struct {
			Code string `json:"code"`
		}
		if rec.Code != status || code != "" && (json.Unmarshal(rec.Body.Bytes(), &failure) != nil || failure.Code != code) {
			t.Fatalf("%s %s: %d %s, want %d %s", method, path, rec.Code, rec.Body, status, code)
		}
	}
	readFile := func(t *testing.T, path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	check(t, http.MethodPut, "/entries/HighLoad", `{"value":{"name":"HighLoad","expr":"node_load1 > 4","for":"5m","severity":"warning"}}`, http.StatusOK, "")
	before := readFile(t, path)
	if !strings.Contains(before, "HighLoad") || reloads.Load() != 1 || reads.Load() < 2 {
		t.Fatalf("publication: reloads=%d reads=%d content=%s", reloads.Load(), reads.Load(), before)
	}
	uiPath := filepath.Join(root, Dir, "ui", catalog.FileName("HighLoad")+".yaml")
	uiBefore := readFile(t, uiPath)
	update := `{"value":{"name":"HighLoad","expr":"node_load1 > 8","severity":"critical"}}`
	// The pre-write scan shares the edit transaction. Its version and fingerprint
	// must roll back with the request when publication fails.
	writeRuleYAML(t, root, "unscanned.yaml", "name: SiteOff\nexpr: up == 0\nseverity: info\nenabled: false\n")
	counts := func(t *testing.T) [3]int {
		t.Helper()
		var n [3]int
		if err := testPool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM catalog_versions WHERE category = 'alert-rules'),
			(SELECT count(*) FROM audit_log WHERE target LIKE 'catalog:alert-rules/%'),
			(SELECT count(*) FROM catalog_files WHERE category = 'alert-rules')`).Scan(&n[0], &n[1], &n[2]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	beforeCounts := counts(t)
	if beforeCounts != [3]int{1, 1, 1} {
		t.Fatalf("initial versions, audits and fingerprints: %v", beforeCounts)
	}
	beforeActive := activeRules.Load()
	for _, tc := range []struct {
		name, method, path, body, code string
		ignore                         bool
	}{
		{"put reload fails", http.MethodPut, "/entries/HighLoad", update, "alertrules.reload_failed", false},
		{"batch reload fails", http.MethodPost, "/batch", `{"items":[
			{"key":"HighLoad","value":{"name":"HighLoad","expr":"node_load1 > 9","severity":"critical"}},
			{"key":"NewRule","value":{"name":"NewRule","expr":"up == 0","severity":"warning"}}
		]}`, "alertrules.reload_failed", false},
		{"reload succeeds but rule count differs", http.MethodPut, "/entries/HighLoad", update, "alertrules.not_loaded", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := reloads.Load()
			if tc.ignore {
				ignoreFile.Store(true)
				defer ignoreFile.Store(false)
			} else {
				failReload.Store(true)
			}
			check(t, tc.method, tc.path, tc.body, http.StatusBadGateway, tc.code)
			if reloads.Load() != n+2 || readFile(t, path) != before || readFile(t, uiPath) != uiBefore ||
				activeRules.Load() != beforeActive || activeRules.Load().rules[0].Expr != "node_load1 > 4" {
				t.Fatalf("files or activation were not restored, reloads=%d", reloads.Load()-n)
			}
			if after := counts(t); after != beforeCounts {
				t.Fatalf("versions, audits or fingerprints changed: before=%v after=%v", beforeCounts, after)
			}
			if _, err := os.Stat(filepath.Join(root, Dir, "ui", catalog.FileName("NewRule")+".yaml")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("new batch file survived: %v", err)
			}
		})
	}
	n := reloads.Load()
	check(t, http.MethodPut, "/entries/HostDown",
		`{"value":{"name":"HostDown","expr":"up == 0","severity":"critical","enabled":false}}`,
		http.StatusConflict, "alertrules.name_conflict")
	s.UseSources(fixedSource("http://external.example"))
	check(t, http.MethodPut, "/entries/HighLoad", update, http.StatusConflict, "alertrules.readonly")
	if reloads.Load() != n || readFile(t, path) != before || readFile(t, uiPath) != uiBefore || counts(t) != beforeCounts {
		t.Fatalf("rule files or history changed after refusal, reloads=%d", reloads.Load())
	}
	if _, err := os.Stat(filepath.Join(root, Dir, "ui", catalog.FileName("HostDown")+".yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflicting UI file: %v", err)
	}

	s.UseSources(source)
	if _, err := testPool.Exec(ctx, `INSERT INTO catalog_versions
		(category, entry_key, version, op, source, layer, file, after_yaml)
		VALUES ('alert-rules', 'FromUpgrade', 1, 'import', 'upgrade', 'ui', 'ui/FromUpgrade.yaml',
			'{"name":"FromUpgrade","expr":"up == 0","severity":"info","enabled":true}')`); err != nil {
		t.Fatal(err)
	}
	if count, err := catalogedit.New(testPool, root, log).Heal(ctx, Dir); err != nil || count != 1 {
		t.Fatalf("startup Heal: %d %v", count, err)
	}
	if _, err := catalog.Reload(root, Dir); err != nil {
		t.Fatal(err)
	}
	if content := readFile(t, path); !strings.Contains(content, "FromUpgrade") || reloads.Load() != n+1 {
		t.Fatalf("startup publication: reloads=%d content=%s", reloads.Load(), content)
	}
}
