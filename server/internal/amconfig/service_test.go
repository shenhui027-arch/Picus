package amconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/secrets"
	"picus/internal/store"
)

// A receiver named like Picus's own is renamed, not refused; a root route without group_by keeps
// its single group in the copy; secrets hidden by /api/v2/status are flagged, not imported as values.
func TestImportRenamesClashesKeepsRootUngroupedAndFlagsHiddenSecrets(t *testing.T) {
	const input = `route:
  receiver: picus
  routes:
    - matchers: [severity="critical"]
      receiver: oncall
receivers:
  - name: picus
    pagerduty_configs: [{routing_key: pd-key}]
  - name: oncall
    webhook_configs: [{url: "<secret>"}]
`
	imported, err := Import(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	if imported.Policies[0].Passthrough != "picus-original" || !strings.Contains(imported.Residual, "picus-original") {
		t.Fatalf("clashing receiver not renamed: %+v\n%s", imported.Policies[0], imported.Residual)
	}
	if len(imported.Channels) != 1 || !imported.Channels[0].MissingSecret || imported.Channels[0].URL != "" {
		t.Fatalf("hidden webhook URL: %+v", imported.Channels)
	}
	policies, err := alertpolicy.Build(imported.Policies, nil)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := Generate(GenerateInput{WebhookURL: "http://picus:8080/api/v1/incidents/alertmanager", TokenFile: "/tmp/t",
		Policies: policies, Residual: imported.Residual})
	if err != nil {
		t.Fatal(err)
	}
	routing, err := alertmanager.ParseRouting(generated)
	if err != nil {
		t.Fatal(err)
	}
	warning := map[string]string{"alertname": "X", "severity": "warning", "service": "a"}
	if got := routing.Receivers(warning); !slices.Equal(got, []string{"picus", "picus-original"}) {
		t.Fatalf("receivers %v", got)
	}
	if !strings.Contains(generated, "- "+ungroupedLabel+"\n") {
		t.Fatalf("passthrough copy of a root without group_by is not one group:\n%s", generated)
	}
}

// fakeAM is an Alertmanager that loads the file Picus writes when asked to reload.
type fakeAM struct {
	*httptest.Server
	mu           sync.Mutex
	running      string
	fail         int // reloads still to refuse
	reloads      int
	statusReads  int
	statusError  string
	metricsReads int
	noMetrics    bool
	wrongHash    bool
}

func newFakeAM(t *testing.T, dir string) *fakeAM {
	am := &fakeAM{}
	am.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		am.mu.Lock()
		defer am.mu.Unlock()
		switch r.URL.Path {
		case "/-/reload":
			am.reloads++
			if am.fail > 0 {
				am.fail--
				http.Error(w, "failed to reload config", http.StatusInternalServerError)
				return
			}
			raw, _ := os.ReadFile(filepath.Join(dir, "alertmanager.yml"))
			am.running = string(raw)
		case "/api/v2/status":
			am.statusReads++
			if am.statusError != "" {
				http.Error(w, am.statusError, http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"config": map[string]any{"original": am.running}})
		case "/metrics":
			am.metricsReads++
			if am.noMetrics {
				http.NotFound(w, r)
				return
			}
			hash := configHash(am.running)
			if am.wrongHash {
				hash++
			}
			fmt.Fprintln(w, "alertmanager_config_hash", strconv.FormatFloat(hash, 'g', -1, 64))
		}
	}))
	t.Cleanup(am.Close)
	return am
}

func (am *fakeAM) reloadCount() int {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.reloads
}

func (am *fakeAM) failReloads(count int) {
	am.mu.Lock()
	defer am.mu.Unlock()
	am.fail = count
}

func (am *fakeAM) setRunning(content string) {
	am.mu.Lock()
	defer am.mu.Unlock()
	am.running = content
}

func (am *fakeAM) runningConfig() string {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.running
}

type sourceOf string

func (s sourceOf) Source(string) config.Component { return config.Component{URL: string(s)} }

func TestChangedHoldsImportChanges(t *testing.T) {
	var s Service
	var actors []string
	s.OnChange(func(actor string) { actors = append(actors, actor) })
	s.Changed("editor")

	s.paused = 1
	s.Changed("part-one")
	s.Changed("part-two")
	s.changeDone("too early")
	if !slices.Equal(actors, []string{"editor"}) {
		t.Fatalf("actors while paused = %v", actors)
	}
	s.paused = 0
	s.changeDone("importer")
	s.changeDone("again")
	if !slices.Equal(actors, []string{"editor", "importer"}) {
		t.Fatalf("actors after import = %v", actors)
	}
}

func TestManagedRejectsHiddenSecrets(t *testing.T) {
	pool := testDB(t)
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Server:   config.Server{PublicURL: "https://picus.example"},
		Security: config.Security{AlertWebhookToken: "test-token"},
	}
	s := NewService(pool, box, alertmanager.New(sourceOf("http://127.0.0.1:9093"), nil), nil, nil, cfg, slog.Default())
	const residual = `receivers:
  - name: oncall
    pagerduty_configs: [{routing_key: "<secret>"}]
`
	ctx := t.Context()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := s.store.Save(ctx, tx, residual, importRecord{
			Kind: "import", Status: "applied", Source: "alertmanager", CreatedBy: "alice",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := s.ManagedReady(ctx); code != "hidden_secrets" {
		t.Fatalf("readiness = %q", code)
	}
	if content, err := s.ManagedContent(ctx); content != nil || err == nil || err.Error() != "Alertmanager 配置含被隐藏的密钥" {
		t.Fatalf("content len = %d, error = %v", len(content), err)
	}

	// An import still applying holds every delivery back.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := s.store.Save(ctx, tx, "", importRecord{Kind: "import", Status: "applying", Source: "upload", CreatedBy: "bob"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := s.ManagedReady(ctx); code != "import_pending" {
		t.Fatalf("readiness while applying = %q", code)
	}
}

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	const name = "picus_test_amconfig"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	parsed, _ := url.Parse(base)
	parsed.Path = "/" + name
	pool, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// The bundled Alertmanager gets the generated file and is reloaded; a failed reload puts the
// previous file back; a file someone wrote by hand is not taken over before it is imported.
func TestPublishWritesReloadsAndRestores(t *testing.T) {
	pool := testDB(t)
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	am := newFakeAM(t, dir)
	cfg := config.Config{AlertmanagerConfigDir: dir, AlertmanagerReloadURL: am.URL + "/-/reload"}
	s := NewService(pool, box, alertmanager.New(sourceOf(am.URL), nil), nil, nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	path := filepath.Join(dir, "alertmanager.yml")
	code := func(err error) string {
		var failure *catalog.PublishError
		if errors.As(err, &failure) {
			return failure.Code
		}
		return ""
	}

	// The stock file is taken over at once.
	if err := os.WriteFile(path, []byte(stockConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(written), generatedHeader) || am.runningConfig() != string(written) {
		t.Fatalf("not written and loaded:\n%s", written)
	}

	// Alertmanager refuses the next one: the last good file is back.
	am.failReloads(1)
	if err := os.WriteFile(path, []byte(generatedHeader+"route: {receiver: picus}\nreceivers: [{name: picus}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if err := s.Publish(context.Background()); code(err) != codePrefix+"am_reload_failed" {
		t.Fatalf("publish with a failing reload: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("previous file not restored:\n%s", after)
	}
	am.failReloads(2)
	if err := s.Publish(context.Background()); code(err) != codePrefix+"am_restore_reload_failed" {
		t.Fatalf("publish with a failing restoration reload: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("previous file not restored after both reloads failed:\n%s", after)
	}

	// A hand-written file stays until it is imported.
	custom := "route: {receiver: team}\nreceivers: [{name: team, webhook_configs: [{url: 'http://hooks.example/x'}]}]\n"
	if err := os.WriteFile(path, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(context.Background()); code(err) != codePrefix+"am_unmanaged" {
		t.Fatalf("publish over a hand-written file: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != custom {
		t.Fatal("the hand-written file was overwritten")
	}
	rec := httptest.NewRecorder()
	s.status(rec, httptest.NewRequest(http.MethodGet, api, nil), auth.User{})
	var status struct {
		Managed *bool `json:"managed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.Managed == nil || *status.Managed {
		t.Fatalf("hand-written configuration status: %s, %v", rec.Body, err)
	}
}

type memChannels struct {
	created, deleted []int64
	conflicts        []ChannelConflict
}

func (m *memChannels) AlertmanagerChannelRefs(context.Context) ([]ChannelRef, error) { return nil, nil }
func (m *memChannels) ImportChannels(_ context.Context, _ pgx.Tx, drafts []ChannelDraft, _ string) ([]int64, error) {
	var ids []int64
	for range drafts {
		ids = append(ids, int64(100+len(m.created)))
		m.created = append(m.created, ids[len(ids)-1])
	}
	return ids, nil
}
func (m *memChannels) ImportedChannelConflicts(_ context.Context, ids []int64) ([]ChannelConflict, error) {
	var matches []ChannelConflict
	for _, conflict := range m.conflicts {
		if slices.Contains(ids, conflict.ID) {
			matches = append(matches, conflict)
		}
	}
	return matches, nil
}

func (m *memChannels) RetireImportedChannels(ctx context.Context, _ pgx.Tx, ids []int64, _, _ string) ([]int64, error) {
	conflicts, _ := m.ImportedChannelConflicts(ctx, ids)
	if len(conflicts) != 0 {
		var kept []int64
		for _, conflict := range conflicts {
			kept = append(kept, conflict.ID)
		}
		return kept, nil
	}
	m.deleted = append(m.deleted, ids...)
	return nil, nil
}

func testImportService(t *testing.T, bundled bool) (*Service, *memChannels, *fakeAM, string) {
	t.Helper()
	pool := testDB(t)
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	channels := &memChannels{}
	var am *fakeAM
	var cfg config.Config
	var source sourceOf
	if bundled {
		cfg.AlertmanagerConfigDir = t.TempDir()
		am = newFakeAM(t, cfg.AlertmanagerConfigDir)
		source = sourceOf(am.URL)
		cfg.AlertmanagerReloadURL = am.URL + "/-/reload"
	}
	s := NewService(pool, box, alertmanager.New(source, nil), channels, catalogedit.New(pool, root, log), cfg, log)
	alertpolicy.UsePublisher(s.Publish)
	t.Cleanup(func() { alertpolicy.UsePublisher(nil) })
	resume := s.Hold()
	for _, dir := range []string{intervalDir, inhibitDir, policyDir} {
		if _, err := catalog.Reload(root, dir); err != nil {
			t.Fatal(err)
		}
	}
	resume()
	return s, channels, am, root
}

const importFixture = `route:
  receiver: ops
  routes:
    - matchers: [severity="critical"]
      receiver: oncall
      mute_time_intervals: [weekend]
receivers:
  - name: ops
    webhook_configs: [{url: "https://oapi.dingtalk.com/robot/send?access_token=x"}]
  - name: oncall
    pagerduty_configs: [{routing_key: pd-key}]
time_intervals:
  - name: weekend
    time_intervals: [{weekdays: [saturday, sunday]}]
inhibit_rules:
  - source_matchers: [severity="critical"]
    target_matchers: [severity="warning"]
    equal: [host]
`

func fixtureImportRequest(t *testing.T, s *Service) importRequest {
	t.Helper()
	text := importFixture
	ctx := t.Context()
	_, digest, err := s.prepareImport(ctx, importRequest{Source: "text", YAML: &text}, false)
	if err != nil {
		t.Fatal(err)
	}
	return importRequest{Source: "text", YAML: &text, Digest: digest}
}

func confirmFixtureImport(t *testing.T, s *Service) int64 {
	t.Helper()
	id, err := s.importConfig(t.Context(), fixtureImportRequest(t, s), "admin")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func expectProblem(t *testing.T, err error, code string) *catalog.PublishError {
	t.Helper()
	var failure *catalog.PublishError
	if !errors.As(err, &failure) || failure.Code != codePrefix+code {
		t.Fatalf("error = %v, want %s%s", err, codePrefix, code)
	}
	return failure
}

// An import replaces the three catalogs and is recorded; rolling it back puts them back as they were.
func TestImportThenRollback(t *testing.T) {
	ctx := t.Context()
	s, channels, _, _ := testImportService(t, false)
	id := confirmFixtureImport(t, s)
	hits := alertpolicy.Route(map[string]string{"severity": "critical"})
	if len(hits) != 1 || hits[0].Passthrough != "oncall" || !slices.Equal(hits[0].MuteTimeIntervals, []string{"weekend"}) {
		t.Fatalf("after import: %+v", hits)
	}
	if residual, _, _ := s.store.Latest(ctx); !strings.Contains(residual, "pd-key") {
		t.Fatal("the passthrough receiver was not kept")
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || !items[0].CanRollback || items[0].Channels != 1 {
		t.Fatalf("imports = %+v %v", items, err)
	}

	if _, err := s.rollbackImport(ctx, id, "admin"); err != nil {
		t.Fatal(err)
	}
	hits = alertpolicy.Route(map[string]string{"severity": "critical"})
	if len(hits) != 1 || hits[0].Name != "default" || hits[0].Passthrough != "" {
		t.Fatalf("after rollback: %+v", hits)
	}
	if !slices.Equal(channels.deleted, channels.created) || len(alertpolicy.ActiveInhibits()) != 1 {
		t.Fatalf("channels %v / %v, inhibits %+v", channels.created, channels.deleted, alertpolicy.ActiveInhibits())
	}
	if residual, _, _ := s.store.Latest(ctx); residual != "" {
		t.Fatalf("residual after rollback: %q", residual)
	}
}

// A process stopped in the middle of an import leaves its record applying and some entries written;
// the next start undoes those entries, deletes the channels it made and marks the record failed.
func TestInterruptedImportIsUndoneAtStartup(t *testing.T) {
	pool := testDB(t)
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := t.TempDir()
	for _, dir := range []string{intervalDir, inhibitDir, policyDir} {
		d, _ := catalog.Lookup(dir)
		activate, err := d.Build(root)
		if err != nil {
			t.Fatal(err)
		}
		activate()
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	edit := catalogedit.New(pool, root, log)
	am := alertmanager.New(sourceOf(""), nil)

	// The stopped run: its record, its channel and its first catalog batch.
	first := NewService(pool, box, am, &memChannels{}, edit, config.Config{}, log)
	var id int64
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		id, err = first.store.Save(ctx, tx, "receivers: [{name: pd, pagerduty_configs: [{routing_key: k}]}]\n",
			importRecord{Kind: "import", Status: "applying", Source: "text", CreatedBy: "admin", ChannelIDs: []int64{101}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	none := []string{}
	if _, err := edit.Apply(ctx, policyDir, []catalogedit.Edit{
		{Key: "route-1", Value: alertpolicy.PolicyEntry{Name: "route-1", Parent: "default", Channels: &none,
			Matchers: []alertpolicy.Matcher{{Label: "severity", Op: "=", Value: "warning"}}}},
	}, "operator", "修改路由"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO catalog_versions (category, entry_key, version, op, source, layer, file)
		VALUES ($1, 'route-1', 4, 'file_change', 'file', 'file', 'site.yaml')`, policyDir); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.Apply(ctx, policyDir, []catalogedit.Edit{
		{Key: "route-1", Value: alertpolicy.PolicyEntry{Name: "route-1", Parent: "default", Channels: &none, Passthrough: "pd",
			Matchers: []alertpolicy.Matcher{{Label: "severity", Op: "=", Value: "critical"}}}},
	}, "admin", importNote(id)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE catalog_versions SET version=8 WHERE note=$1", importNote(id)); err != nil {
		t.Fatal(err)
	}
	if hits := alertpolicy.Route(map[string]string{"severity": "critical"}); hits[0].Name != "route-1" {
		t.Fatalf("the partial import is not in effect: %+v", hits)
	}

	// The next start.
	channels := &memChannels{}
	service := NewService(pool, box, am, channels, edit, config.Config{}, log)
	resume := service.Hold()
	if err := service.RecoverImports(ctx); err != nil {
		t.Fatal(err)
	}
	resume()
	if hits := alertpolicy.Route(map[string]string{"severity": "critical"}); len(hits) != 1 || hits[0].Name != "default" {
		t.Fatalf("after recovery: %+v", hits)
	}
	if !slices.Equal(channels.deleted, []int64{101}) {
		t.Fatalf("channels deleted: %v", channels.deleted)
	}
	if hits := alertpolicy.Route(map[string]string{"severity": "warning"}); len(hits) != 1 || hits[0].Name != "route-1" {
		t.Fatalf("the UI layer preceding the file_change version was not recovered: %+v", hits)
	}
	var changes []importEntry
	if err := pool.QueryRow(ctx, "SELECT entries FROM alertmanager_residual WHERE id=$1", id).Scan(&changes); err != nil ||
		len(changes) != 1 || changes[0].Before != 4 || changes[0].After != 8 {
		t.Fatalf("recovered versions: %+v, %v", changes, err)
	}
	items, err := first.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "failed" || items[0].CanRollback {
		t.Fatalf("record after recovery: %+v %v", items, err)
	}
	if residual, _, _ := first.store.Latest(ctx); residual != "" {
		t.Fatalf("the failed import's residual is in effect: %q", residual)
	}
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'alertmanager.config.import_recover' AND actor = 'system'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows: %d %v", audits, err)
	}
}

func TestImportPublishFailureCompensates(t *testing.T) {
	s, channels, am, _ := testImportService(t, true)
	ctx := t.Context()
	labels := map[string]string{"severity": "critical"}
	before := alertpolicy.Route(labels)
	initialFile, err := os.ReadFile(s.configPath())
	if err != nil {
		t.Fatal(err)
	}
	am.failReloads(1)
	_, err = s.importConfig(ctx, fixtureImportRequest(t, s), "admin")
	expectProblem(t, err, "am_reload_failed")
	if after := alertpolicy.Route(labels); !reflect.DeepEqual(before, after) {
		t.Fatalf("policy after failed import = %+v, want %+v", after, before)
	}
	if file, err := os.ReadFile(s.configPath()); err != nil || string(file) != string(initialFile) {
		t.Fatalf("the previous Alertmanager file was not restored: %v", err)
	}
	if len(channels.created) != 1 || !slices.Equal(channels.deleted, channels.created) {
		t.Fatalf("channel retirement: %+v", channels)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "failed" || items[0].RevertIssue != nil {
		t.Fatalf("imports = %+v, %v", items, err)
	}
}

func interruptFixtureImport(t *testing.T, s *Service) (int64, alertpolicy.InhibitEntry) {
	t.Helper()
	ctx := t.Context()
	injected := errors.New("导入策略前失败")
	var original alertpolicy.InhibitEntry
	s.beforeCatalogBatch = func(kind, dir string) error {
		if kind != "import" || dir != policyDir {
			return nil
		}
		for _, current := range alertpolicy.ActiveInhibits() {
			if current.Name != "inhibit-1" {
				continue
			}
			original = current
			current.Enabled = false
			if _, err := s.catalog.Apply(ctx, inhibitDir, []catalogedit.Edit{{Key: current.Name, Value: current}}, "another-user", "并发修改"); err != nil {
				return err
			}
			return injected
		}
		return errors.New("导入的抑制规则不存在")
	}
	defer func() { s.beforeCatalogBatch = nil }()
	in := fixtureImportRequest(t, s)
	if _, err := s.importConfig(ctx, in, "admin"); !errors.Is(err, injected) {
		t.Fatalf("import error = %v, want %v", err, injected)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "applying" {
		t.Fatalf("interrupted import = %+v, %v", items, err)
	}
	return items[0].ID, original
}

func TestImportCompensationKeepsConcurrentCatalogEdit(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	id, _ := interruptFixtureImport(t, s)
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "applying" || items[0].RevertIssue == nil ||
		!slices.Equal(items[0].RevertIssue.Conflicts, []entryKey{{Dir: inhibitDir, Key: "inhibit-1"}}) {
		t.Fatalf("imports = %+v, %v", items, err)
	}
	if len(channels.created) != 1 || len(channels.deleted) != 0 {
		t.Fatalf("channels changed during incomplete compensation: %+v", channels)
	}
	if !slices.ContainsFunc(alertpolicy.ActiveInhibits(), func(entry alertpolicy.InhibitEntry) bool {
		return entry.Name == "inhibit-1" && !entry.Enabled
	}) {
		t.Fatal("the concurrent edit was lost")
	}
	_, err = s.importConfig(ctx, fixtureImportRequest(t, s), "admin")
	expectProblem(t, err, "import_pending")
	_, err = s.rollbackImport(ctx, id, "admin")
	expectProblem(t, err, "import_pending")

	resume := s.Hold()
	if err := s.RecoverImports(ctx); !errors.Is(err, errRevertIncomplete) {
		t.Fatalf("recovery of a conflicting import: %v", err)
	}
	resume()
	items, err = s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].RevertIssue == nil ||
		!slices.Equal(items[0].RevertIssue.Conflicts, []entryKey{{Dir: inhibitDir, Key: "inhibit-1"}}) ||
		len(items[0].RevertIssue.Failed) != 0 {
		t.Fatalf("recovery retried an already compensated catalog entry: %+v, %v", items, err)
	}
}

type resolveReply struct {
	Status string `json:"status"`
	Code   string `json:"code"`
	Params struct {
		RevertIssue *revertIssue `json:"revert_issue"`
	} `json:"params"`
}

func resolveFixture(t *testing.T, s *Service, id int64, body string, wantStatus int) resolveReply {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("%s/imports/%d/resolve", api, id), strings.NewReader(body)).WithContext(t.Context())
	req.SetPathValue("id", fmt.Sprint(id))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.applyResolve(rec, req, auth.User{Username: "admin", Role: "admin"})
	var reply resolveReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != wantStatus {
		t.Fatalf("resolve status = %d, want %d, body = %s, err = %v", rec.Code, wantStatus, rec.Body, err)
	}
	return reply
}

func TestResolveAcceptsIncompleteImport(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	id, _ := interruptFixtureImport(t, s)
	_, err := s.importConfig(ctx, fixtureImportRequest(t, s), "admin")
	expectProblem(t, err, "import_pending")

	reply := resolveFixture(t, s, id, `{}`, http.StatusConflict)
	issue := reply.Params.RevertIssue
	if reply.Code != codePrefix+"revert_incomplete" || issue == nil || issue.At.IsZero() ||
		!slices.Equal(issue.Conflicts, []entryKey{{Dir: inhibitDir, Key: "inhibit-1"}}) {
		t.Fatalf("retry of a conflicting import: %+v", reply)
	}
	_, err = s.importConfig(ctx, fixtureImportRequest(t, s), "admin")
	expectProblem(t, err, "import_pending")

	reply = resolveFixture(t, s, id, `{"accept":true}`, http.StatusOK)
	if reply.Status != "failed" || len(channels.deleted) != 0 {
		t.Fatalf("accepted import: reply = %+v, channels = %+v", reply, channels)
	}
	rec := httptest.NewRecorder()
	s.listImports(rec, httptest.NewRequest(http.MethodGet, api+"/imports", nil).WithContext(ctx), auth.User{Role: "viewer"})
	var list struct {
		Items []importRecord `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Items) != 1 ||
		list.Items[0].Status != "failed" || list.Items[0].RevertIssue == nil ||
		!slices.Equal(list.Items[0].RevertIssue.Conflicts, issue.Conflicts) {
		t.Fatalf("accepted import history = %s, %v", rec.Body, err)
	}
	var audit struct {
		ID          int64        `json:"id"`
		RevertIssue *revertIssue `json:"revert_issue"`
	}
	err = s.pool.QueryRow(ctx, `SELECT detail FROM audit_log WHERE action='alertmanager.config.revert_accept'
		AND actor='admin' AND detail->>'id'=$1`, fmt.Sprint(id)).Scan(&audit)
	if err != nil || audit.ID != id || !reflect.DeepEqual(audit.RevertIssue, list.Items[0].RevertIssue) {
		t.Fatalf("acceptance audit = %+v, %v", audit, err)
	}
	reply = resolveFixture(t, s, id, `{"accept":true}`, http.StatusConflict)
	if reply.Code != codePrefix+"not_pending" {
		t.Fatalf("resolve of an accepted record: %+v", reply)
	}
	confirmFixtureImport(t, s)
}

func TestResolveRetriesAfterCatalogRepair(t *testing.T) {
	s, channels, am, _ := testImportService(t, true)
	ctx := t.Context()
	id, original := interruptFixtureImport(t, s)
	if _, err := s.catalog.Apply(ctx, inhibitDir, []catalogedit.Edit{{Key: original.Name, Value: original}}, "another-user", "恢复导入写入的内容"); err != nil {
		t.Fatal(err)
	}
	reloads := am.reloadCount()
	reply := resolveFixture(t, s, id, `{"accept":false}`, http.StatusOK)
	if reply.Status != "failed" || len(channels.created) != 1 || !slices.Equal(channels.deleted, channels.created) {
		t.Fatalf("retry of the repaired import: reply = %+v, channels = %+v", reply, channels)
	}
	if got := am.reloadCount(); got != reloads+1 {
		t.Fatalf("retry published %d times, want one reload", got-reloads)
	}
	if slices.ContainsFunc(alertpolicy.ActiveInhibits(), func(entry alertpolicy.InhibitEntry) bool {
		return entry.Name == original.Name
	}) {
		t.Fatal("retried compensation did not remove the imported rule")
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "failed" || items[0].RevertIssue != nil {
		t.Fatalf("history after successful retry = %+v, %v", items, err)
	}
}

func TestResolveAcceptsIncompleteRollbackWithoutMarkingImportRolledBack(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	id := confirmFixtureImport(t, s)
	injected := errors.New("回滚第二批目录前失败")
	s.beforeCatalogBatch = func(kind, dir string) error {
		if kind != "rollback" || dir != inhibitDir {
			return nil
		}
		edit := catalogedit.Edit{Key: "default", Value: alertpolicy.PolicyEntry{Name: "default", GroupWait: "38s"}}
		if _, err := s.catalog.Apply(ctx, policyDir, []catalogedit.Edit{edit}, "another-user", "并发修改"); err != nil {
			return err
		}
		return injected
	}
	if _, err := s.rollbackImport(ctx, id, "admin"); !errors.Is(err, injected) {
		t.Fatalf("rollback error = %v, want %v", err, injected)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 2 || items[0].Status != "applying" || items[0].Kind != "rollback" {
		t.Fatalf("interrupted rollback = %+v, %v", items, err)
	}
	reply := resolveFixture(t, s, items[0].ID, `{"accept":true}`, http.StatusOK)
	items, err = s.store.imports(ctx)
	if err != nil || reply.Status != "failed" || len(items) != 2 || items[0].Status != "failed" ||
		items[0].RevertIssue == nil || items[1].ID != id || items[1].Status != "applied" ||
		items[1].RolledBackAt != nil || len(channels.deleted) != 0 {
		t.Fatalf("accepted rollback: reply = %+v, history = %+v, channels = %+v, err = %v", reply, items, channels, err)
	}
}

func TestImportCompensationReportsKeptChannels(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	injected := errors.New("导入首批目录前失败")
	s.beforeCatalogBatch = func(_, _ string) error {
		channels.conflicts = []ChannelConflict{{ID: channels.created[0], Name: "ops", Reason: "modified"}}
		return injected
	}
	if _, err := s.importConfig(ctx, fixtureImportRequest(t, s), "admin"); !errors.Is(err, injected) {
		t.Fatalf("import error = %v, want %v", err, injected)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || items[0].Status != "applying" || items[0].RevertIssue == nil ||
		!slices.Equal(items[0].RevertIssue.KeptChannels, channels.conflicts) || len(channels.deleted) != 0 {
		t.Fatalf("kept channels: imports = %+v, channels = %+v, err = %v", items, channels, err)
	}
}

func TestRollbackConflictsDoNotChangeImport(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	id := confirmFixtureImport(t, s)
	channels.conflicts = []ChannelConflict{{ID: channels.created[0], Name: "ops", Reason: "modified"}}
	_, err := s.rollbackImport(ctx, id, "admin")
	failure := expectProblem(t, err, "rollback_conflict")
	if !reflect.DeepEqual(failure.Params["channels"], channels.conflicts) {
		t.Fatalf("channel conflicts = %+v", failure.Params)
	}
	key := changeFixtureRoute(t, s, "39s")
	_, err = s.rollbackImport(ctx, id, "admin")
	failure = expectProblem(t, err, "rollback_conflict")
	if !reflect.DeepEqual(failure.Params["entries"], []entryKey{{Dir: policyDir, Key: key}}) ||
		!reflect.DeepEqual(failure.Params["channels"], channels.conflicts) {
		t.Fatalf("directory and channel conflicts = %+v", failure.Params)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 1 || !items[0].CanRollback || items[0].RolledBackAt != nil || len(channels.deleted) != 0 {
		t.Fatalf("rollback changed import or channels: %+v, %+v, %v", items, channels, err)
	}
}

func TestFailedRollbackCompensatesAndCanRetry(t *testing.T) {
	s, channels, _, _ := testImportService(t, false)
	ctx := t.Context()
	id := confirmFixtureImport(t, s)
	labels := map[string]string{"severity": "critical"}
	imported := alertpolicy.Route(labels)
	injected := errors.New("回滚第二批目录前失败")
	s.beforeCatalogBatch = func(kind, dir string) error {
		if kind == "rollback" && dir == inhibitDir {
			if hits := alertpolicy.Route(labels); len(hits) != 1 || hits[0].Name != "default" {
				t.Fatalf("policy directory had not been rolled back: %+v", hits)
			}
			return injected
		}
		return nil
	}
	if _, err := s.rollbackImport(ctx, id, "admin"); !errors.Is(err, injected) {
		t.Fatalf("rollback error = %v, want %v", err, injected)
	}
	if after := alertpolicy.Route(labels); !reflect.DeepEqual(after, imported) {
		t.Fatalf("compensated rollback = %+v, want %+v", after, imported)
	}
	items, err := s.store.imports(ctx)
	if err != nil || len(items) != 2 || items[0].Kind != "rollback" || items[0].Status != "failed" ||
		items[0].RevertIssue != nil || !items[1].CanRollback || items[1].RolledBackAt != nil || len(channels.deleted) != 0 {
		t.Fatalf("imports after a compensated rollback: %+v, %v", items, err)
	}
	s.beforeCatalogBatch = nil
	if _, err := s.rollbackImport(ctx, id, "admin"); err != nil {
		t.Fatalf("retry of compensated rollback failed: %v", err)
	}
}

func TestRecoverInterruptedRollbackBeforePublishing(t *testing.T) {
	first, channels, am, root := testImportService(t, true)
	ctx := t.Context()
	id := confirmFixtureImport(t, first)
	labels := map[string]string{"severity": "critical"}
	imported := alertpolicy.Route(labels)
	_ = first.Hold() // Simulate a stopped process by leaving its publication suspended.
	target, err := first.store.rollbackTarget(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var rollbackID int64
	if err := pgx.BeginFunc(ctx, first.pool, func(tx pgx.Tx) error {
		var err error
		rollbackID, err = first.store.Save(ctx, tx, "", importRecord{Kind: "rollback", Status: "applying", Source: "text", RollbackOf: &id})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var edits []catalogedit.Edit
	for _, entry := range target.Entries {
		if entry.Dir == policyDir {
			edits = append(edits, catalogedit.Edit{Key: entry.Key, Restore: entry.Before == 0, RollbackTo: entry.Before})
		}
	}
	if _, err := first.catalog.Apply(ctx, policyDir, edits, "admin", rollbackNote(rollbackID)); err != nil {
		t.Fatal(err)
	}
	if hits := alertpolicy.Route(labels); len(hits) != 1 || hits[0].Name != "default" {
		t.Fatalf("partial rollback was not active: %+v", hits)
	}

	next := NewService(first.pool, first.store.Box, first.am, channels, first.catalog, first.cfg, first.log)
	alertpolicy.UsePublisher(next.Publish)
	// Ensure publication after recovery actually has a different file to replace.
	if err := os.WriteFile(next.configPath(), []byte(stockConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	before := am.reloadCount()
	resume := next.Hold()
	for _, dir := range []string{intervalDir, inhibitDir, policyDir} {
		if _, err := catalog.Reload(root, dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := next.RecoverImports(ctx); err != nil {
		t.Fatal(err)
	}
	if count := am.reloadCount(); count != before {
		t.Fatalf("published while held: reloads = %d, want %d", count, before)
	}
	resume()
	resume()
	if count := am.reloadCount(); count != before+1 {
		t.Fatalf("resume reloads = %d, want %d", count, before+1)
	}
	if after := alertpolicy.Route(labels); !reflect.DeepEqual(after, imported) {
		t.Fatalf("recovered interrupted rollback = %+v, want %+v", after, imported)
	}
	items, err := next.store.imports(ctx)
	if err != nil || len(items) != 2 || items[0].Status != "failed" || !items[1].CanRollback || len(channels.deleted) != 0 {
		t.Fatalf("imports after startup recovery: %+v, %v", items, err)
	}
}

func fixtureRoute(t *testing.T) alertpolicy.PolicyEntry {
	t.Helper()
	for _, entry := range alertpolicy.Active().Entries {
		if entry.Name == "route-1" {
			return entry
		}
	}
	t.Fatal("fixture route missing")
	return alertpolicy.PolicyEntry{}
}

func changeFixtureRoute(t *testing.T, s *Service, wait string) string {
	t.Helper()
	entry := fixtureRoute(t)
	entry.GroupWait = wait
	if _, err := s.catalog.Apply(t.Context(), policyDir, []catalogedit.Edit{{Key: entry.Name, Value: entry}}, "another-user", "修改策略"); err != nil {
		t.Fatal(err)
	}
	return entry.Name
}

func TestCatalogPolicyEditRevertsWhenPublishFails(t *testing.T) {
	s, _, am, root := testImportService(t, true)
	ctx := t.Context()
	confirmFixtureImport(t, s)
	entry := fixtureRoute(t)
	path := filepath.Join(root, policyDir, "ui", catalog.FileName(entry.Name)+".yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := catalogedit.LatestVersions(ctx, s.pool, policyDir)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"severity": "critical"}
	hits := alertpolicy.Route(labels)
	entry.GroupWait = "43s"
	am.failReloads(1)
	_, err = s.catalog.Apply(ctx, policyDir, []catalogedit.Edit{{Key: entry.Name, Value: entry}}, "admin", "修改等待时间")
	expectProblem(t, err, "am_reload_failed")
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Fatalf("the failed edit changed the catalog file: %v", err)
	}
	latest, err := catalogedit.LatestVersions(ctx, s.pool, policyDir)
	if err != nil || latest[entry.Name].Version != versions[entry.Name].Version {
		t.Fatalf("the failed edit changed history: %+v, %v", latest, err)
	}
	if after := alertpolicy.Route(labels); !reflect.DeepEqual(after, hits) {
		t.Fatalf("the failed edit remained active: %+v, want %+v", after, hits)
	}
}

func TestPreviewReportsDroppedDefaultRepeat(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        bool
	}{
		{"omitted", importFixture, true},
		{"explicit", strings.Replace(importFixture, "  receiver: ops", "  receiver: ops\n  repeat_interval: 15m", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Import(tc.input, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := slices.ContainsFunc(result.Report, func(item ReportItem) bool {
				return item.Kind == "repeat_interval" && item.Name == "default" && item.Action == "dropped"
			})
			if got != tc.want {
				t.Fatalf("default repeat report = %t, want %t", got, tc.want)
			}
		})
	}
}
