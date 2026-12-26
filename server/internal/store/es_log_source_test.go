package store_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestESLogSourceRollback(t *testing.T) {
	const version = 20261225120000
	ctx := t.Context()
	provider, db := migrationProvider(t)
	upgrade := func() {
		t.Helper()
		if _, err := provider.UpTo(ctx, version); err != nil {
			t.Fatal(err)
		}
	}
	upgrade()
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("empty table: %v", err)
	}
	upgrade()
	if _, err := db.ExecContext(ctx, `INSERT INTO datasources (kind, url, auth_type) VALUES
		('tempo', '', 'none'), ('loki', '', 'basic'), ('prometheus', '', 'bearer')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("legacy authentication: %v", err)
	}
	var pgErr *pgconn.PgError
	if _, err := db.ExecContext(ctx, `INSERT INTO datasources (kind, url, auth_type) VALUES ('opensearch', '', 'api_key')`); !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("old authentication constraint not restored: %v", err)
	}
	for _, tc := range []struct{ name, auth, extra string }{
		{"API key only", "api_key", `{}`},
		{"settings only", "basic", `{"environment":"prod"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, db := migrationProvider(t)
			if _, err := provider.UpTo(ctx, version); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO datasources (kind, url, auth_type, extra)
				VALUES ('opensearch', '', $1, $2)`, tc.auth, tc.extra); err != nil {
				t.Fatal(err)
			}
			_, err := provider.Down(ctx)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "55000" || pgErr.Hint == "" {
				t.Fatalf("expected actionable rollback refusal, got %v", err)
			}
			if got, err := provider.GetDBVersion(ctx); err != nil || got != version {
				t.Fatalf("migration version after refusal: %d, %v", got, err)
			}
			var unchanged bool
			if err := db.QueryRowContext(ctx, `SELECT auth_type = $1 AND extra = $2::jsonb
				FROM datasources WHERE kind = 'opensearch'`, tc.auth, tc.extra).Scan(&unchanged); err != nil || !unchanged {
				t.Fatalf("settings did not survive rollback refusal: %v", err)
			}
		})
	}
}
