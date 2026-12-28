package main

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"picus/internal/managed"
	"picus/internal/store"
	"picus/internal/testdb"
)

// Rollback must work before migration. Exercise each distinct schema era,
// including the oldest supported target, using the actual migration chain.
func TestRestoreWithoutMigratingTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int64
	}{
		{"v0.1.1", 20261125160000},
		{"v0.1.5", 20261224220000},
		{"v0.1.6", 20261226100000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dsn := testdb.Empty(t, "rollback")
			db, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../../internal/store/migrations"), goose.WithAllowOutofOrder(true))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := provider.UpTo(ctx, tc.version); err != nil {
				t.Fatal(err)
			}
			pool, err := pgxpool.New(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			id, err := prepareRestoredDB(ctx, pool, pool.Config().ConnConfig.Database)
			if err != nil {
				t.Fatal(err)
			}
			if started, err := store.Open(ctx, dsn); !errors.Is(err, store.ErrRestoreHeld) {
				if started != nil {
					started.Close()
				}
				t.Fatalf("startup did not stop before migration: %v", err)
			}
			if err := reconcileRestoredDB(ctx, pool, "UTC", id); err != nil {
				t.Fatal(err)
			}
			if have, err := provider.GetDBVersion(ctx); err != nil || have != tc.version {
				t.Fatalf("offline recovery changed schema version to %d: %v", have, err)
			}
		})
	}
}

func TestReconcileRestoredDB(t *testing.T) {
	ctx := t.Context()
	pool, err := store.Open(ctx, testdb.Empty(t, "restore"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(sql string, want ...string) {
		t.Helper()
		var got []string
		if err := pool.QueryRow(ctx, sql).Scan(&got); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, err %v, want %v", sql, got, err, want)
		}
	}
	exec(`INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
		VALUES ('mcp.write', '[]', 'high', 0, 'test', 'manual', 'alice', 'approved', now() + interval '10 minutes'),
		       ('service.restart', '[]', 'high', 1, 'test', 'manual', 'alice', 'running', now()),
		       ('service.restart', '[]', 'high', 1, 'test', 'manual', 'alice', 'succeeded', now()),
		       ('service.restart', '[]', 'high', 1, 'test', 'manual', 'alice', 'pending', now()),
		       ('service.restart', '[]', 'high', 1, 'test', 'change_run', 'alice', 'running', now()),
		       ('service.restart', '[]', 'high', 1, 'test', 'change_run', 'alice', 'approved', now());
		INSERT INTO users (username, password_hash, role) VALUES ('alice', 'test', 'operator');
		INSERT INTO change_skill_revisions (skill_name, revision, component, source_outcome, source_closed_at, evidence, plan, author_id)
		SELECT 'restart', 1, 'web', 'success', now(), '{}', '{}', id FROM users WHERE username = 'alice';
		INSERT INTO change_runs (revision_id, skill_name, revision, content_digest, component, from_version, to_version,
			bindings, plan, plan_digest, scope_key, status, requested_by_id, requested_by, expires_at)
		SELECT r.id, r.skill_name, 1, 'digest', r.component, 'a', 'b', '{}', '{}', 'digest', scope, 'running',
		       r.author_id, 'alice', now() + interval '1 hour'
		FROM change_skill_revisions r CROSS JOIN (VALUES ('scope1'), ('scope2'), ('scope3')) AS scopes(scope);
		INSERT INTO change_run_steps (run_id, seq, plan_step, role, device_id, phase, action, approval, request_id, op_id, status)
		VALUES (1, 1, 's1', 'web', 1, 'change', 'service.restart', 'per_step', 5, 'op-0123456789abcdef0123456789abcdef', 'dispatched'),
		       (2, 1, 's1', 'web', 1, 'change', 'service.restart', 'per_step', 6, NULL, 'approved'),
		       (3, 1, 's1', 'web', 1, 'observe', '', 'none', NULL, NULL, 'dispatched');
		INSERT INTO change_run_eligibility (scope_key, successes) VALUES ('scope1', 3);
		INSERT INTO jobs (kind, args, max_attempts) VALUES
		    ('action_execute', '{"request_id":1}', 3), ('action_execute', '{"request_id":2}', 3),
		    ('change_run_dispatch', '{"step_id":1}', 3), ('change_run_dispatch', '{"step_id":2}', 3),
		    ('change_run_advance', '{"run_id":1}', 3), ('change_run_advance', '{"run_id":3}', 3);`)
	exec(`WITH device AS (
		INSERT INTO devices (name) VALUES ('restore-target') RETURNING id
	), target AS (
		INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		SELECT 'alertmanager', id, 'alice', 'alice' FROM device RETURNING id
	), deliveries AS (
		INSERT INTO managed_deliveries
		    (target_id, sha256, size, sealed, status, "trigger", requested_by, result_code, finished_at)
		SELECT id, status, 1, CASE WHEN status <> 'applied' THEN decode('01', 'hex') END, status, 'manual', 'alice',
		       CASE WHEN status = 'applied' THEN 'unchanged' ELSE '' END,
		       CASE WHEN status = 'applied' THEN now() - interval '1 day' END
		FROM target CROSS JOIN (VALUES ('approved'), ('running'), ('pending'), ('applied')) AS states(status)
		RETURNING id, status
	)
	INSERT INTO jobs (kind, args, max_attempts)
	SELECT 'managed_execute', jsonb_build_object('delivery_id', id), 3 FROM deliveries
	WHERE status IN ('approved', 'running')
	UNION ALL
	SELECT 'managed_reconcile', jsonb_build_object('target_id', id, 'version', 1, 'actor', 'alice'), 5 FROM target;`)
	actionStates := `SELECT array_agg(status ORDER BY id) FROM action_requests`
	deliveryStates := `SELECT array_agg(status ORDER BY sha256) FROM managed_deliveries`
	exec(`INSERT INTO config_proposals(domain,title,payload,status,source,proposed_by,execution_id)
		VALUES ('silence','older backup','{}','approved','mcp','alice',gen_random_uuid()),
		       ('silence','not reviewed','{}','pending','mcp','alice',NULL),
		       ('silence','completed','{}','applied','mcp','alice',gen_random_uuid())`)
	proposalStates := `SELECT array_agg(status ORDER BY id) FROM config_proposals`
	if err := reconcileRestoredDB(ctx, pool, "UTC", ""); err != nil {
		t.Fatal(err)
	}
	check(actionStates, "approved", "running", "succeeded", "pending", "running", "approved")
	check(deliveryStates, "applied", "approved", "pending", "running")
	check(proposalStates, "approved", "pending", "applied")

	exec(`INSERT INTO jobs (kind, args, max_attempts, run_at) VALUES ('database_restore_pending', '{}', 1, 'infinity')`)
	// Compensating this snapshot would enqueue a new automatic write even after
	// deleting every queued delivery. Prove the hold survives until it is safe.
	exec(`UPDATE managed_targets SET auto_approve=true;
		INSERT INTO alertmanager_residual (sealed, report, created_by, status)
		VALUES ('', '{}', 'alice', 'applying')`)
	if err := reconcileRestoredDB(ctx, pool, "UTC", ""); err == nil {
		t.Fatal("unsafe import compensation was allowed")
	}
	check(`SELECT ARRAY[count(*)::text] FROM jobs WHERE kind='database_restore_pending'`, "1")
	check(actionStates, "approved", "running", "succeeded", "pending", "running", "approved")
	exec(`UPDATE managed_targets SET auto_approve=false`)
	for range 2 { // The second start must not write a second audit event.
		if err := reconcileRestoredDB(ctx, pool, "UTC", ""); err != nil {
			t.Fatal(err)
		}
	}
	check(actionStates, "unknown", "unknown", "succeeded", "pending", "unknown", "unknown")
	check(`SELECT array_agg(status ORDER BY id) FROM change_runs`, "unknown", "paused", "running")
	check(`SELECT array_agg(status ORDER BY id) FROM change_run_steps`, "unknown", "cancelled", "dispatched")
	check(`SELECT ARRAY[op_id] FROM change_run_steps WHERE id = 1`, "op-0123456789abcdef0123456789abcdef")
	check(`SELECT ARRAY[successes::text] FROM change_run_eligibility WHERE scope_key = 'scope1'`, "0")
	check(`SELECT array_agg(args->>'run_id') FROM jobs WHERE kind IN ('action_execute', 'change_run_dispatch', 'change_run_advance')`, "3")
	check(deliveryStates, "applied", "unknown", "pending", "unknown")
	check(proposalStates, "uncertain", "pending", "applied")
	check(`SELECT ARRAY[detail->>'config_proposals'] FROM audit_log WHERE action = 'database.restore_reconciled'`, "1")
	check(`SELECT array_agg(result_code ORDER BY sha256) FROM managed_deliveries`, "unchanged", "interrupted", "", "interrupted")
	check(`SELECT array_agg(sha256) FROM managed_deliveries WHERE sealed IS NOT NULL`, "pending")
	check(`SELECT array_agg(sha256) FROM managed_deliveries WHERE finished_at IS NULL`, "pending")
	check(`SELECT ARRAY[count(*)::text] FROM jobs WHERE kind IN ('managed_execute', 'managed_reconcile')`, "0")
	check(`SELECT ARRAY[(SELECT count(*)::text FROM jobs WHERE kind = 'database_restore_pending'),
		(SELECT count(*)::text FROM audit_log WHERE action = 'database.restore_reconciled')]`, "0", "1")
	check(`SELECT ARRAY[detail->>'managed_deliveries'] FROM audit_log WHERE action = 'database.restore_reconciled'`, "2")

	var deliveries int64
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		deliveries, err = managed.QuarantineRestored(ctx, tx)
		return err
	}); err != nil || deliveries != 0 {
		t.Fatalf("repeat managed quarantine: got %d deliveries, err %v", deliveries, err)
	}
}
