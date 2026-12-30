package managed

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestQuarantineRestoredLegacySchema(t *testing.T) {
	for _, tc := range []struct {
		name        string
		ddl         string
		unsupported bool
	}{
		{"v0.1.1 status constraint", `ALTER TABLE managed_deliveries DROP CONSTRAINT managed_deliveries_status_check,
			ADD CONSTRAINT managed_deliveries_status_check CHECK (
				status IN ('pending', 'approved', 'running', 'applied', 'failed', 'rejected', 'superseded', 'cancelled'));`, false},
		{"missing result column", `DROP VIEW approval_requests;
			ALTER TABLE managed_deliveries DROP COLUMN result_code;`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testDB(t)
			ctx := t.Context()
			if _, err := pool.Exec(ctx, tc.ddl+`
				WITH device AS (
					INSERT INTO devices (name) VALUES ('restore-target') RETURNING id
				), target AS (
					INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
					SELECT 'alertmanager', id, 'alice', 'alice' FROM device RETURNING id
				), delivery AS (
					INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by)
					SELECT id, 'digest', 1, 'approved', 'manual', 'alice' FROM target RETURNING id
				)
				INSERT INTO jobs (kind, args, max_attempts)
				SELECT 'managed_execute', jsonb_build_object('delivery_id', id), 3 FROM delivery`); err != nil {
				t.Fatal(err)
			}
			var count int64
			err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				var err error
				count, err = QuarantineRestored(ctx, tx)
				return err
			})
			wantStatus, wantCount := StatusFailed, int64(1)
			if tc.unsupported {
				wantStatus, wantCount = StatusApproved, 0 // Refuse to consume a marker when quarantine is impossible.
			}
			if (err != nil) != tc.unsupported || count != wantCount {
				t.Fatalf("legacy managed quarantine: got %d deliveries, err %v", count, err)
			}
			var status string
			var queued bool
			if err := pool.QueryRow(ctx, `SELECT d.status, EXISTS (
				SELECT 1 FROM jobs j WHERE j.kind = 'managed_execute' AND j.args->>'delivery_id' = d.id::text
			) FROM managed_deliveries d`).Scan(&status, &queued); err != nil || status != wantStatus || queued != tc.unsupported {
				t.Fatalf("legacy delivery: status %q, queued %t, err %v", status, queued, err)
			}
			if !tc.unsupported {
				var reason string
				if err := pool.QueryRow(ctx, "SELECT result_code FROM managed_deliveries").Scan(&reason); err != nil || reason != "no_answer" {
					t.Fatalf("legacy reason %q, err %v", reason, err)
				}
			}
		})
	}
}
