package store_test

import (
	"context"
	"database/sql"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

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

// The baseline seeds a fresh database, runs once, and refuses rollback.
func TestBaseline(t *testing.T) {
	ctx := context.Background()
	provider, db := migrationProvider(t)
	if _, err := provider.Up(ctx); err != nil {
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

	applied, err := provider.Up(ctx)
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
