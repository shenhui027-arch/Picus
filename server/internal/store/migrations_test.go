package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"picus/internal/alertrules"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/hostrules"
	"picus/internal/hostsec"
	"picus/internal/httpapi"
	"picus/internal/jobs"
	"picus/internal/store"
)

const migrationTestDatabase = "picus_test_store"

// migrationProvider returns goose over an empty database of this package's own, or skips the
// test when PICUS_TEST_DATABASE_URL is not set.
func migrationProvider(t *testing.T) (*goose.Provider, *sql.DB) {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + migrationTestDatabase + ` WITH (FORCE)`, `CREATE DATABASE ` + migrationTestDatabase} {
		if _, err := admin.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + migrationTestDatabase
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := fs.Sub(store.EmbeddedMigrationsForTest, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, files, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	return provider, db
}

type passwordFlags struct{ initial, mustChange bool }

func TestMustChangePasswordMigration(t *testing.T) {
	const version = 20261220091000
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	// An empty user table goes up and down.
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatalf("up on an empty table: %v", err)
	}
	if _, err := provider.ApplyVersion(ctx, version, false); err != nil {
		t.Fatalf("down on an empty table: %v", err)
	}

	// The first account is the factory administrator or was reset; the rest were created or reset.
	if _, err := db.Exec(`INSERT INTO users (username, password_hash, role, initial_password) VALUES
		('admin', 'x', 'admin', TRUE), ('ops', 'x', 'operator', TRUE), ('kept', 'x', 'viewer', FALSE), ('new', 'x', 'viewer', TRUE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatal(err)
	}
	read := func(columns string) map[string]passwordFlags {
		t.Helper()
		rows, err := db.Query(`SELECT username, ` + columns + ` FROM users`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got := map[string]passwordFlags{}
		for rows.Next() {
			var name string
			var flags passwordFlags
			targets := []any{&name, &flags.initial}
			if columns != "initial_password" {
				targets = append(targets, &flags.mustChange)
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			got[name] = flags
		}
		return got
	}
	up := read("initial_password, must_change_password")
	want := map[string]passwordFlags{"admin": {true, false}, "ops": {false, true}, "kept": {false, false}, "new": {false, true}}
	for name, flags := range want {
		if up[name] != flags {
			t.Errorf("up: %s is %+v, want %+v", name, up[name], flags)
		}
	}

	if _, err := provider.ApplyVersion(ctx, version, false); err != nil {
		t.Fatal(err)
	}
	down := read("initial_password")
	for name, initial := range map[string]bool{"admin": true, "ops": true, "kept": false, "new": true} {
		if down[name].initial != initial {
			t.Errorf("down: %s initial_password %v, want %v", name, down[name].initial, initial)
		}
	}
}

// An admin still on the factory password after 20261220100200 keeps the skippable reminder
// (initial_password) but is no longer blocked (must_change_password); an account an administrator
// created or reset is still blocked.
func TestFactoryPasswordNotForcedAfterUpgrade(t *testing.T) {
	const version = 20261220120000
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (username, password_hash, role, initial_password, must_change_password) VALUES
		('admin', 'x', 'admin', TRUE, TRUE), ('ops', 'x', 'operator', FALSE, TRUE), ('kept', 'x', 'viewer', FALSE, FALSE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatal(err)
	}
	want := map[string]passwordFlags{"admin": {true, false}, "ops": {false, true}, "kept": {false, false}}
	for name, flags := range want {
		var got passwordFlags
		if err := db.QueryRow(`SELECT initial_password, must_change_password FROM users WHERE username = $1`, name).Scan(&got.initial, &got.mustChange); err != nil {
			t.Fatal(err)
		}
		if got != flags {
			t.Errorf("%s is %+v, want %+v", name, got, flags)
		}
	}
}

// 20261221210000 drops columns that were written but never read; both directions run over
// existing rows, and Down gives the NOT NULL columns back with a value for every row.
func TestDropUnreadColumnsMigration(t *testing.T) {
	const version = 20261221210000
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO restart_cursors (scope, state) VALUES ('device:1', '{}');
		INSERT INTO host_security_rules (rule_id, enabled, updated_by) VALUES ('ssh.root_login', FALSE, 'admin');
		INSERT INTO topology_removals (kind, key, name, removed_by) VALUES ('service', 'shop/prod/cart', 'cart', 'admin');
		INSERT INTO site_note_candidates (content, created_by, status, handled_by, handled_at) VALUES ('note', 'admin', 'merged', 'admin', now())`); err != nil {
		t.Fatal(err)
	}
	columns := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND (
			(table_name = 'restart_cursors' AND column_name = 'updated_at') OR
			(table_name = 'host_security_rules' AND column_name IN ('updated_by', 'updated_at')) OR
			(table_name = 'topology_removals' AND column_name IN ('name', 'removed_by')) OR
			(table_name = 'site_note_candidates' AND column_name IN ('handled_by', 'handled_at')) OR
			(table_name = 'fault_group_exclusions' AND column_name IN ('actor', 'at')) OR
			(table_name = 'topology_nodes' AND column_name = 'updated_at') OR
			(table_name = 'llm_models' AND column_name IN ('created_at', 'updated_at')))`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatal(err)
	}
	if n := columns(); n != 0 {
		t.Fatalf("up left %d of the dropped columns", n)
	}
	if _, err := provider.ApplyVersion(ctx, version, false); err != nil {
		t.Fatal(err)
	}
	if n := columns(); n != 12 {
		t.Fatalf("down restored %d columns, want 12", n)
	}
	var removedBy, handledBy string
	if err := db.QueryRow(`SELECT removed_by FROM topology_removals WHERE key = 'shop/prod/cart'`).Scan(&removedBy); err != nil || removedBy != "" {
		t.Fatalf("down: removed_by %q, %v", removedBy, err)
	}
	if err := db.QueryRow(`SELECT handled_by FROM site_note_candidates WHERE content = 'note'`).Scan(&handledBy); err != nil || handledBy != "" {
		t.Fatalf("down: handled_by %q, %v", handledBy, err)
	}
	// The restored columns without a default again take no row that leaves them out.
	if _, err := db.Exec(`INSERT INTO host_security_rules (rule_id, enabled) VALUES ('other', TRUE)`); err == nil {
		t.Fatal("down: updated_by kept its temporary default")
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func TestNotifyPolicyRoutingBackfillsOnlySafeCycleIDs(t *testing.T) {
	const version = 20261230200000
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `WITH channel AS (
		INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('legacy', 'webhook', '', ''::bytea) RETURNING id
	)
	INSERT INTO notify_deliveries (channel_id, event, title, message)
	SELECT channel.id, 'created', old.title, old.message::jsonb FROM channel CROSS JOIN (VALUES
		('number', '{"incident":{"activity":{"id":741}}}'),
		('text', '{"incident":{"activity":{"id":"unknown"}}}'),
		('overflow', '{"incident":{"activity":{"id":9223372036854775808}}}')
	) AS old(title, message)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string]sql.NullInt64{
		"number": {Int64: 741, Valid: true}, "text": {}, "overflow": {},
	} {
		var got sql.NullInt64
		err := db.QueryRowContext(ctx, "SELECT cycle_id FROM notify_deliveries WHERE title=$1", title).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("%s: cycle_id = %+v, want %+v, err = %v", title, got, want, err)
		}
	}
}

func TestCatalogLegacyImportAndHeal(t *testing.T) {
	const version = 20261226100000
	const retired = ".old/check-废"
	longRetired := strings.Repeat("z", 201)
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO alert_rules (name, expr, for_duration, severity, labels, summary, created_by, updated_by, updated_at)
		VALUES ('UpgradeDisk', 'disk_used > 0.9', '10m', 'warning', '{"team":"ops"}', 'https://tester:fixture-only-password@example.test', 'creator', 'editor', '2026-11-14 10:00:00Z');
		INSERT INTO host_security_rules (rule_id, enabled)
		VALUES ('ssh_bruteforce', false), ('ssh_empty_passwords', true), ('.old/check-废', true), (repeat('z', 201), true), ('log_dir_large', false);
		INSERT INTO catalog_versions (category, entry_key, version, op, source, layer)
		VALUES ('host-checks', 'log_dir_large', 3, 'file_change', 'file', 'file');
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.ApplyVersion(ctx, version, true); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		dir, key, payload string
		actor             sql.NullString
	}{
		{alertrules.Dir, "UpgradeDisk", `{"name":"UpgradeDisk","expr":"disk_used > 0.9","for":"10m","severity":"warning","labels":{"team":"ops"},"summary":"https://tester:fixture-only-password@example.test","enabled":true}`,
			sql.NullString{String: "editor", Valid: true}},
		{"host-checks", hostrules.SSHBruteForce, `{"id":"ssh_bruteforce","enabled":false}`, sql.NullString{}},
		{"host-checks", hostrules.SSHEmptyPasswords, `{"id":"ssh_empty_passwords","enabled":true}`, sql.NullString{}},
		{"host-checks", retired, `{"id":".old/check-废","enabled":true}`, sql.NullString{}},
		{"host-checks", longRetired, `{"id":"` + longRetired + `","enabled":true}`, sql.NullString{}},
	} {
		var file string
		var actor sql.NullString
		var valid bool
		err := db.QueryRow(`SELECT file, actor, version = 1 AND op = 'import' AND source = 'upgrade' AND layer = 'ui'
			AND before_yaml IS NULL AND after_yaml::jsonb = $3::jsonb AND note = '从 0.1.7 导入'
			AND (category <> 'alert-rules' OR created_at = '2026-11-14 10:00:00Z')
			FROM catalog_versions WHERE category = $1 AND entry_key = $2`, tc.dir, tc.key, tc.payload).
			Scan(&file, &actor, &valid)
		wantFile := "ui/" + catalog.FileName(tc.key) + ".yaml"
		if tc.key == longRetired {
			wantFile = ""
		}
		if err != nil || file != wantFile || actor != tc.actor || !valid {
			t.Fatalf("import %s/%s: file=%q actor=%+v valid=%v, err=%v", tc.dir, tc.key, file, actor, valid, err)
		}
	}
	var imports int
	if err := db.QueryRow("SELECT count(*) FROM catalog_versions WHERE op = 'import'").Scan(&imports); err != nil || imports != 5 {
		t.Fatalf("import count = %d, err = %v", imports, err)
	}
	var dropped bool
	if err := db.QueryRow("SELECT to_regclass('alert_rules') IS NULL AND to_regclass('host_security_rules') IS NULL").Scan(&dropped); err != nil || !dropped {
		t.Fatalf("dropped legacy tables = %v, err = %v", dropped, err)
	}

	cfg, err := pgxpool.ParseConfig(os.Getenv("PICUS_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = migrationTestDatabase
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	root := t.TempDir()
	service := catalogedit.New(pool, root, slog.Default())
	for _, tc := range []struct{ dir, key, first, content string }{
		{alertrules.Dir, "UpgradeDisk", "name: UpgradeDisk", "team: ops"},
		{"host-checks", "ssh_bruteforce", "id: ssh_bruteforce", "enabled: false"},
	} {
		if count, err := service.Heal(ctx, tc.dir); err != nil || count != 1 {
			t.Fatalf("Heal(%s) = %d, %v", tc.dir, count, err)
		}
		data, err := os.ReadFile(filepath.Join(root, tc.dir, "ui", catalog.FileName(tc.key)+".yaml"))
		if err != nil || !strings.HasPrefix(string(data), tc.first+"\n") || !strings.Contains(string(data), tc.content) {
			t.Fatalf("healed %s/%s: %s, %v", tc.dir, tc.key, data, err)
		}
		var file, after string
		if err := db.QueryRow("SELECT file, after_yaml FROM catalog_versions WHERE category = $1 AND entry_key = $2", tc.dir, tc.key).
			Scan(&file, &after); err != nil || file != "ui/"+catalog.FileName(tc.key)+".yaml" || !strings.HasPrefix(after, tc.first+"\n") {
			t.Fatalf("stored file and block YAML for %s/%s: %q, %q, %v", tc.dir, tc.key, file, after, err)
		}
		if tc.dir == alertrules.Dir && (!strings.Contains(string(data), "fixture-only-password") ||
			strings.Contains(after, "fixture-only-password") || !strings.Contains(after, "[REDACTED]")) {
			t.Fatal("legacy alert content did not stay intact in the UI file while being redacted in history")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "host-checks", "ui", catalog.FileName(retired)+".yaml")); !os.IsNotExist(err) {
		t.Fatalf("obsolete check file: %v", err)
	}
	var skipped bool
	if err := db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM audit_log WHERE action = 'catalog.import_skipped'
			AND target = $1 AND actor = 'system'
	)`, "catalog:host-checks/"+retired).Scan(&skipped); err != nil || !skipped {
		t.Fatalf("invalid import audit = %v, err = %v", skipped, err)
	}
	verifyDefaultHostImport(t, db, pool, service, root)
	if _, err := provider.ApplyVersion(ctx, version, false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM alert_rules) + (SELECT count(*) FROM host_security_rules)").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback left %d legacy rows, err = %v", count, err)
	}
}

func verifyDefaultHostImport(t *testing.T, db *sql.DB, pool *pgxpool.Pool, service *catalogedit.Service, root string) {
	t.Helper()
	const dir = "host-checks"
	const key = hostrules.SSHEmptyPasswords
	file := "ui/" + catalog.FileName(key) + ".yaml"
	if _, err := os.Stat(filepath.Join(root, dir, file)); !os.IsNotExist(err) {
		t.Fatalf("default import created a UI file: %v", err)
	}
	var fingerprint bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM catalog_files WHERE category=$1 AND path=$2)", dir, file).
		Scan(&fingerprint); err != nil || fingerprint {
		t.Fatalf("default import fingerprint = %v, err = %v", fingerprint, err)
	}

	var versionID int64
	var after sql.NullString
	var note string
	if err := db.QueryRow(`SELECT id, after_yaml, note FROM catalog_versions
		WHERE category=$1 AND entry_key=$2 AND version=1 AND op='import'`, dir, key).
		Scan(&versionID, &after, &note); err != nil || after.Valid || note != "从 0.1.7 导入：与默认一致，未生效" {
		t.Fatalf("skipped import version: after=%+v note=%q err=%v", after, note, err)
	}
	if count, err := service.Heal(t.Context(), dir); err != nil || count != 0 {
		t.Fatalf("repeat Heal(%s) = %d, %v", dir, count, err)
	}
	var audits int
	var reason string
	var eventVersion int64
	if err := db.QueryRow(`SELECT count(*), COALESCE(max(detail->>'reason'), ''), COALESCE(max((detail->>'version_id')::bigint), 0)
		FROM audit_log WHERE action='catalog.import_skipped' AND target=$1 AND actor='system'`,
		"catalog:"+dir+"/"+key).Scan(&audits, &reason, &eventVersion); err != nil || audits != 1 || reason != "与默认一致" || eventVersion != versionID {
		t.Fatalf("skipped import audit: count=%d reason=%q version_id=%d err=%v", audits, reason, eventVersion, err)
	}

	previous := hostrules.Use(nil)
	t.Cleanup(func() { hostrules.Use(previous) })
	if _, err := catalog.Reload(root, dir); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	host := hostsec.New(pool, jobs.New(pool, log), nil, nil, nil, hostsec.Options{}, log)
	handler := httpapi.ReadOnly(service, host)
	get := func(path string, into any) {
		t.Helper()
		ctx := httpapi.WithUser(t.Context(), auth.User{Role: "viewer"})
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	var rules struct {
		Items []struct {
			ID            string `json:"id"`
			CatalogSource string `json:"catalog_source"`
			Enabled       bool   `json:"enabled"`
		} `json:"items"`
	}
	get("/api/v1/host-security/rules", &rules)
	sources := make(map[string]string, len(rules.Items))
	enabled := make(map[string]bool, len(rules.Items))
	for _, rule := range rules.Items {
		sources[rule.ID], enabled[rule.ID] = rule.CatalogSource, rule.Enabled
	}
	for _, tc := range []struct {
		id, source string
		enabled    bool
	}{
		{key, "builtin", true},
		{hostrules.SSHBruteForce, "ui", false},
	} {
		var entry struct {
			Source string `json:"source"`
			Layers struct {
				Builtin *struct{} `json:"builtin"`
				UI      *struct{} `json:"ui"`
			} `json:"layers"`
		}
		get("/api/v1/catalog/"+dir+"/entries/"+tc.id, &entry)
		if entry.Source != tc.source || entry.Layers.Builtin == nil || (entry.Layers.UI != nil) != (tc.source == "ui") {
			t.Fatalf("catalog entry %s: %+v, want source %q", tc.id, entry, tc.source)
		}
		if sources[tc.id] != tc.source || enabled[tc.id] != tc.enabled {
			t.Fatalf("host rule %s: source=%q enabled=%t, want %q %t",
				tc.id, sources[tc.id], enabled[tc.id], tc.source, tc.enabled)
		}
	}
}
