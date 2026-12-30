package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"picus/internal/edgeproto"
	"picus/internal/store"
	"picus/internal/testdb"
)

// migrationDatabase creates an empty database for a migration test.
func migrationDatabase(t *testing.T) (string, *sql.DB) {
	t.Helper()
	databaseURL := testdb.Empty(t, "store")
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return databaseURL, db
}

// migrationProvider returns goose over an empty database of this package's own.
func migrationProvider(t *testing.T) (*goose.Provider, *sql.DB) {
	t.Helper()
	_, db := migrationDatabase(t)
	return providerForDatabase(t, db), db
}

func providerForDatabase(t *testing.T, db *sql.DB) *goose.Provider {
	t.Helper()
	files, err := fs.Sub(store.EmbeddedMigrationsForTest, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, files, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func TestActionRequestOpIDUpgrade(t *testing.T) {
	const beforeOpID = 20261205100000
	const withOpID = 20261206100000
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, beforeOpID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
		SELECT 'files.cleanup', '[]', 'low', 1, 'legacy', 'manual', 'operator', 'pending', now() FROM generate_series(1, 5)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, withOpID); err != nil {
		t.Fatal(err)
	}
	var total, distinct, matching int
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT op_id), count(*) FILTER (WHERE op_id ~ $1)
		FROM action_requests`, edgeproto.OpIDPattern).Scan(&total, &distinct, &matching); err != nil || total != 5 || distinct != total || matching != total {
		t.Fatalf("backfilled IDs: %d total, %d distinct, %d matching, %v", total, distinct, matching, err)
	}
	_, err := db.ExecContext(ctx, `UPDATE action_requests SET op_id = (SELECT op_id FROM action_requests ORDER BY id LIMIT 1)
		WHERE id = (SELECT max(id) FROM action_requests)`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("duplicate operation id accepted: %v", err)
	}
}

// Reports of the retired follow-up investigations stay readable as system-started ones.
func TestFollowupTriggerUpgrade(t *testing.T) {
	const beforeTriggers = 20261206100000
	const withTriggers = 20261206110000
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, beforeTriggers); err != nil {
		t.Fatal(err)
	}
	var incident int64
	if err := db.QueryRowContext(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, rule)
		VALUES ('followup-upgrade', 'Follow-up upgrade', 'P3', 'resolved', now(), now(), 'followup-upgrade') RETURNING id`).Scan(&incident); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES
		($1, 'auto', 'confirmed'), ($1, 'followup', 'confirmed'), ($1, 'manual', 'confirmed')`, incident); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, withTriggers); err != nil {
		t.Fatal(err)
	}
	var auto, manual, total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE trigger = 'auto'), count(*) FILTER (WHERE trigger = 'manual'), count(*)
		FROM investigation_reports`).Scan(&auto, &manual, &total); err != nil || auto != 2 || manual != 1 || total != 3 {
		t.Fatalf("triggers after upgrade: %d auto, %d manual, %d total, %v", auto, manual, total, err)
	}
}

// The baseline seeds a fresh database, runs once, and refuses rollback.
func TestBaseline(t *testing.T) {
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 1); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		t.Fatalf("read migration version: %v", err)
	}
	if version != 1 {
		t.Fatalf("migration version = %d, want 1", version)
	}

	seeds := []struct {
		table string
		query string
	}{
		{"investigation_settings", `SELECT count(*), count(*) FILTER (WHERE id = 1) FROM investigation_settings`},
		{"site_notes", `SELECT count(*), count(*) FILTER (WHERE id = 1) FROM site_notes`},
		{"host_security_tasks", `SELECT count(*), count(*) FILTER (WHERE
			name = '全部主机 · 全部规则' AND interval_minutes = 30 AND created_by = 'system' AND enabled = true)
			FROM host_security_tasks`},
	}
	for _, seed := range seeds {
		var total, matching int
		if err := db.QueryRowContext(ctx, seed.query).Scan(&total, &matching); err != nil {
			t.Fatalf("read %s seed rows: %v", seed.table, err)
		}
		if total != 1 || matching != 1 {
			t.Errorf("%s has %d rows and %d matching seed rows, want one of each", seed.table, total, matching)
		}
	}

	applied, err := provider.UpTo(ctx, 1)
	if err != nil {
		t.Fatalf("apply baseline again: %v", err)
	}
	if len(applied) != 0 {
		t.Errorf("second Up applied %d migrations, want 0", len(applied))
	}

	const rollbackMessage = "baseline cannot be rolled back"
	if _, err := provider.Down(ctx); err == nil || !strings.Contains(err.Error(), rollbackMessage) {
		t.Errorf("Down error = %v, want an error containing %q", err, rollbackMessage)
	}
	var usersExists bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('users') IS NOT NULL`).Scan(&usersExists); err != nil {
		t.Fatalf("check users table after Down: %v", err)
	}
	if !usersExists {
		t.Error("users table is missing after Down")
	}
}

func TestPageArtifactsUpgrade(t *testing.T) {
	const pageVersion = 20261124120000
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var reportID int64
	err := db.QueryRowContext(ctx, `WITH inc AS (
		INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('upgrade', 'legacy', 'P2', 'closed', now(), now()) RETURNING id
	) INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, refutation)
		SELECT id, 'manual', 'confirmed', 'legacy cause', 'legacy check' FROM inc RETURNING id`).Scan(&reportID)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := provider.UpTo(ctx, pageVersion)
	if err != nil || len(applied) != 1 {
		t.Fatalf("upgrade applied %d migrations: %v", len(applied), err)
	}
	if version, err := provider.GetDBVersion(ctx); err != nil || version != pageVersion {
		t.Fatalf("upgrade version = %d, error = %v", version, err)
	}
	var root, previous, headline string
	var checks int
	err = db.QueryRowContext(ctx, `SELECT root_cause, refutation, headline, jsonb_array_length(refutation_checks)
		FROM investigation_reports WHERE id = $1`, reportID).Scan(&root, &previous, &headline, &checks)
	if err != nil || root != "legacy cause" || previous != "legacy check" || headline != "" || checks != 0 {
		t.Fatalf("legacy report changed: %q / %q / %q / %d: %v", root, previous, headline, checks, err)
	}
	if applied, err := provider.UpTo(ctx, pageVersion); err != nil || len(applied) != 0 {
		t.Fatalf("repeated upgrade applied %d migrations: %v", len(applied), err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("rollback page artifacts: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT refutation FROM investigation_reports WHERE id = $1`, reportID).
		Scan(&previous); err != nil || previous != "legacy check" {
		t.Fatalf("legacy refutation missing after rollback: %q: %v", previous, err)
	}
}

func TestDailyHealthWorkflowNameUpgrade(t *testing.T) {
	const beforePresetKeys = 20261125100000
	const renameVersion = 20261126132000
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, beforePresetKeys); err != nil {
		t.Fatal(err)
	}
	testCases := []struct {
		name, want      string
		enabled, preset bool
		id, runID       int64
	}{
		{name: "每日健康简报", want: "每日健康简报"},
		{name: "每日健康简报", preset: true},
		{name: "每日健康简报", want: "每日基础设施健康简报", enabled: true, preset: true},
		{name: "自定义日报", want: "自定义日报", preset: true},
	}
	for i := range testCases {
		tc := &testCases[i]
		if err := db.QueryRowContext(ctx, `INSERT INTO workflows (name, trigger_type, enabled) VALUES ($1, 'schedule', $2) RETURNING id`,
			tc.name, tc.enabled).Scan(&tc.id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition) VALUES ($1, 1,
			'{"trigger":{"type":"schedule"},"steps":[{"type":"page","config":{"template_key":"daily-health-brief"}}]}')`, tc.id); err != nil {
			t.Fatal(err)
		}
		if tc.preset {
			if _, err := db.ExecContext(ctx, `INSERT INTO audit_log (actor, action, target, at)
				SELECT 'admin', 'workflow.enable', 'workflow:' || id, created_at FROM workflows WHERE id = $1`, tc.id); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.QueryRowContext(ctx, `INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
			VALUES ($1, 1, 'schedule', 'succeeded') RETURNING id`, tc.id).Scan(&tc.runID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := provider.UpTo(ctx, renameVersion); err != nil {
		t.Fatal(err)
	}
	for _, tc := range testCases {
		var name, key, status string
		var enabled bool
		var version int
		err := db.QueryRowContext(ctx, `SELECT w.name, COALESCE(w.preset_key, ''), w.enabled, v.version, r.status
			FROM workflows w JOIN workflow_versions v ON v.workflow_id = w.id AND v.version = w.version
			JOIN workflow_runs r ON r.workflow_id = w.id AND r.version = v.version WHERE w.id = $1 AND r.id = $2`, tc.id, tc.runID).
			Scan(&name, &key, &enabled, &version, &status)
		want := tc.want
		if want == "" {
			want = fmt.Sprintf("每日健康简报（预设副本 #%d）", tc.id)
		}
		if err != nil || name != want || (key == "daily-health-brief") != tc.preset || enabled != tc.enabled || version != 1 || status != "succeeded" {
			t.Errorf("workflow %d and run %d: %q, %q, enabled=%v, v%d, %q, err=%v; want %q", tc.id, tc.runID, name, key, enabled, version, status, err, want)
		}
	}
}

// createGooseVersionTable creates the initial goose history left by a failed baseline transaction.
func createGooseVersionTable(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE public.goose_db_version (
		id integer PRIMARY KEY GENERATED BY DEFAULT AS IDENTITY,
		version_id bigint NOT NULL,
		is_applied boolean NOT NULL,
		tstamp timestamp NOT NULL DEFAULT now()
	)`); err != nil {
		t.Fatalf("create goose version table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO public.goose_db_version (version_id, is_applied) VALUES (0, true)`); err != nil {
		t.Fatalf("insert goose version zero: %v", err)
	}
}

func TestOpenDatabaseLineage(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"empty", "version_zero"} {
		t.Run(name, func(t *testing.T) {
			databaseURL, db := migrationDatabase(t)
			if name == "version_zero" {
				createGooseVersionTable(t, db)
			}
			for attempt := 1; attempt <= 2; attempt++ {
				pool, err := store.Open(ctx, databaseURL)
				if err != nil {
					t.Fatalf("Open attempt %d: %v", attempt, err)
				}
				var total, matching int
				err = pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE lineage = $1)
					FROM public.schema_lineage`, store.Lineage).Scan(&total, &matching)
				pool.Close()
				if err != nil {
					t.Fatalf("read lineage: %v", err)
				}
				if total != 1 || matching != 1 {
					t.Fatalf("schema_lineage has %d rows and %d matching %q, want one of each", total, matching, store.Lineage)
				}
			}
		})
	}
}

func TestOpenWithMaxConns(t *testing.T) {
	databaseURL := testdb.Empty(t, "store_max_conns")
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("pool_max_conns", "8")
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got := pool.Config().MaxConns; got != 8 {
		t.Fatalf("pool max connections = %d, want 8", got)
	}
	var lineage string
	if err := pool.QueryRow(ctx, `SELECT lineage FROM public.schema_lineage`).Scan(&lineage); err != nil || lineage != store.Lineage {
		t.Fatalf("read migrated schema from pool: lineage=%q, err=%v", lineage, err)
	}
}

func TestConcurrentOpenFromV015(t *testing.T) {
	url, db := migrationDatabase(t)
	provider := providerForDatabase(t, db)
	const previous = 20261224220000
	if _, err := provider.UpTo(t.Context(), previous); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `WITH owner AS (
		INSERT INTO users(username, password_hash, role) VALUES ('author', 'unused', 'viewer') RETURNING id)
		INSERT INTO page_templates(owner_id, name, template_key, template_version, bindings)
		SELECT id, 'legacy', 'analysis', 1, '{"chart":"old"}' FROM owner;
		INSERT INTO mcp_tokens(name, token_hash, created_by) VALUES ('legacy', 'fixture', 'author')`); err != nil {
		t.Fatal(err)
	}

	// A cancelled waiter must not start the upgrade or block the next attempt.
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", lock.DefaultLockID); err != nil {
		t.Fatal(err)
	}
	wait, stop := context.WithTimeout(ctx, time.Second)
	pool, err := store.Open(wait, url)
	stop()
	if pool != nil {
		pool.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("migration did not wait for the other instance: %v", err)
	}
	if got, err := provider.GetDBVersion(ctx); err != nil || got != previous {
		t.Fatalf("cancelled waiter changed schema: version=%d err=%v", got, err)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			pool, err := store.Open(ctx, url)
			if pool != nil {
				pool.Close()
			}
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	var ok bool
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) = 5 AND count(DISTINCT version_id) = 5 FROM goose_db_version
		 WHERE version_id > $1 AND version_id <= 20261226100000 AND is_applied)
		AND EXISTS (SELECT FROM page_templates WHERE name='legacy' AND scope='personal' AND bindings='{"chart":"old"}')
		AND EXISTS (SELECT FROM mcp_tokens WHERE name='legacy' AND scopes=ARRAY['read_only'])`, int64(previous)).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("unexpected migration history, template or token scope: %v", err)
	}
}

func TestDatabaseReadiness(t *testing.T) {
	url, db := migrationDatabase(t)
	ctx := t.Context()
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ready := store.DatabaseReadiness(pool)
	check := func(state string, want bool) {
		t.Helper()
		if err := ready(ctx); (err == nil) != want {
			t.Fatalf("%s: readiness error = %v, want ready=%t", state, err, want)
		}
	}
	check("after startup", true)
	readOnlyConfig := pool.Config()
	readOnlyConfig.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	readOnly, err := pgxpool.NewWithConfig(ctx, readOnlyConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	if err := readOnly.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if store.DatabaseReadiness(readOnly)(ctx) == nil {
		t.Fatal("read-only database reported ready")
	}
	migrating, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer migrating.Rollback()
	if _, err := migrating.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", lock.DefaultLockID); err != nil {
		t.Fatal(err)
	}
	check("migration in progress", false)
	if err := migrating.Rollback(); err != nil {
		t.Fatal(err)
	}
	check("migration finished", true)
	for _, step := range []struct {
		sql   string
		ready bool
	}{
		{`UPDATE public.goose_db_version SET is_applied = false WHERE version_id = 1`, false},
		{`UPDATE public.goose_db_version SET is_applied = true WHERE version_id = 1`, true},
		{`INSERT INTO public.jobs (kind, args, max_attempts, run_at)
			VALUES ('database_restore_pending', '{}', 1, 'infinity')`, false},
		{`DELETE FROM public.jobs WHERE ` + store.RestoreMarker, true},
	} {
		if _, err := db.ExecContext(ctx, step.sql); err != nil {
			t.Fatal(err)
		}
		check(step.sql, step.ready)
	}
	pool.Close()
	check("lost pool", false)
}

func TestOpenRejectsDevelopmentBaseline(t *testing.T) {
	ctx := context.Background()
	databaseURL, db := migrationDatabase(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("testdata/dev-0001"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("apply development baseline: %v", err)
	}

	pool, err := store.Open(ctx, databaseURL)
	if pool != nil {
		pool.Close()
	}
	if !errors.Is(err, store.ErrForeignLineage) {
		t.Fatalf("Open error = %v, want %v", err, store.ErrForeignLineage)
	}

	var lineageExists, usersExists bool
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('public.schema_lineage') IS NOT NULL,
		(SELECT max(version_id) FROM public.goose_db_version),
		to_regclass('public.users') IS NOT NULL`).Scan(&lineageExists, &version, &usersExists); err != nil {
		t.Fatalf("read development database after Open: %v", err)
	}
	if lineageExists || version != 1 || !usersExists {
		t.Errorf("development database changed: schema_lineage exists = %t, version = %d, users exists = %t", lineageExists, version, usersExists)
	}
}

func TestOpenRejectsTimestampedDevelopmentDatabase(t *testing.T) {
	databaseURL, db := migrationDatabase(t)
	createGooseVersionTable(t, db)
	if _, err := db.Exec(`INSERT INTO public.goose_db_version (version_id, is_applied) VALUES (20261231200000, true)`); err != nil {
		t.Fatalf("insert development migration version: %v", err)
	}
	pool, err := store.Open(context.Background(), databaseURL)
	if pool != nil {
		pool.Close()
	}
	if !errors.Is(err, store.ErrForeignLineage) {
		t.Fatalf("Open error = %v, want %v", err, store.ErrForeignLineage)
	}
}

func TestInstallerLineage(t *testing.T) {
	if !testdb.Enabled() {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	script, err := os.ReadFile("../../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "'"+store.Lineage+"'") {
		t.Errorf("install.sh is missing lineage %q", store.Lineage)
	}
}

func TestEmailReservationUpgrade(t *testing.T) {
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 20261219180000); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRowContext(ctx, `WITH channel AS (
		INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('legacy', 'email', 'legacy', '') RETURNING id
	) INSERT INTO notify_deliveries (channel_id, event, title, message)
		SELECT id, 'created', 'legacy', '{}' FROM channel RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261220001000); err != nil {
		t.Fatal(err)
	}
	var unreserved bool
	if err := db.QueryRowContext(ctx, `SELECT email_reserved_until IS NULL FROM notify_deliveries WHERE id=$1`, id).Scan(&unreserved); err != nil || !unreserved {
		t.Fatalf("legacy delivery reserved after upgrade: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRowContext(ctx, `SELECT status FROM notify_deliveries WHERE id=$1`, id).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("legacy delivery after rollback: %q, %v", status, err)
	}
}
