package amconfig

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
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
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
	mu      sync.Mutex
	running string
	fail    int // reloads still to refuse
}

func newFakeAM(t *testing.T, dir string) *fakeAM {
	am := &fakeAM{}
	am.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		am.mu.Lock()
		defer am.mu.Unlock()
		switch r.URL.Path {
		case "/-/reload":
			if am.fail > 0 {
				am.fail--
				http.Error(w, "failed to reload config", http.StatusInternalServerError)
				return
			}
			raw, _ := os.ReadFile(filepath.Join(dir, "alertmanager.yml"))
			am.running = string(raw)
		case "/api/v2/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"config": map[string]any{"original": am.running}})
		}
	}))
	t.Cleanup(am.Close)
	return am
}

type sourceOf string

func (s sourceOf) Source(string) config.Component { return config.Component{URL: string(s)} }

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
	if !strings.HasPrefix(string(written), generatedHeader) || am.running != string(written) {
		t.Fatalf("not written and loaded:\n%s", written)
	}

	// Alertmanager refuses the next one: the last good file is back.
	am.fail = 1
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
}

type memChannels struct{ created, deleted []int64 }

func (m *memChannels) AlertmanagerChannelRefs(context.Context) ([]ChannelRef, error) { return nil, nil }
func (m *memChannels) ImportChannels(_ context.Context, _ pgx.Tx, drafts []ChannelDraft, _ string) ([]int64, error) {
	var ids []int64
	for range drafts {
		ids = append(ids, int64(100+len(m.created)))
		m.created = append(m.created, ids[len(ids)-1])
	}
	return ids, nil
}
func (m *memChannels) DeleteImportedChannels(_ context.Context, _ pgx.Tx, ids []int64, _ string) error {
	m.deleted = append(m.deleted, ids...)
	return nil
}

// An import replaces the three catalogs and is recorded; rolling it back puts them back as they were.
func TestImportThenRollback(t *testing.T) {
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
	channels := &memChannels{}
	s := NewService(pool, box, alertmanager.New(sourceOf(""), nil), channels, catalogedit.New(pool, root, log), config.Config{}, log)
	const input = `route:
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
	text := input
	_, digest, err := s.prepareImport(ctx, importRequest{Source: "text", YAML: &text}, false)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.importConfig(ctx, importRequest{Source: "text", YAML: &text, Digest: digest}, "admin")
	if err != nil {
		t.Fatal(err)
	}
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
		{Key: "route-1", Value: alertpolicy.PolicyEntry{Name: "route-1", Parent: "default", Channels: &none, Passthrough: "pd",
			Matchers: []alertpolicy.Matcher{{Label: "severity", Op: "=", Value: "critical"}}}},
	}, "admin", importNote(id)); err != nil {
		t.Fatal(err)
	}
	if hits := alertpolicy.Route(map[string]string{"severity": "critical"}); hits[0].Name != "route-1" {
		t.Fatalf("the partial import is not in effect: %+v", hits)
	}

	// The next start.
	channels := &memChannels{}
	if err := NewService(pool, box, am, channels, edit, config.Config{}, log).RecoverImports(ctx); err != nil {
		t.Fatal(err)
	}
	if hits := alertpolicy.Route(map[string]string{"severity": "critical"}); len(hits) != 1 || hits[0].Name != "default" {
		t.Fatalf("after recovery: %+v", hits)
	}
	if !slices.Equal(channels.deleted, []int64{101}) {
		t.Fatalf("channels deleted: %v", channels.deleted)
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
