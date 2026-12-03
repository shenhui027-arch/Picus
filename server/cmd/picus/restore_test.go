package main

import (
	"slices"
	"testing"

	"picus/internal/store"
	"picus/internal/testdb"
)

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
	actionStates := `SELECT array_agg(status ORDER BY id) FROM action_requests`
	if err := reconcileRestoredDB(ctx, pool); err != nil {
		t.Fatal(err)
	}
	check(actionStates, "approved", "running", "succeeded", "pending", "running", "approved")

	exec(`INSERT INTO jobs (kind, args, max_attempts, run_at) VALUES ('database_restore_pending', '{}', 1, 'infinity')`)
	for range 2 { // The second start must not write a second audit event.
		if err := reconcileRestoredDB(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	check(actionStates, "unknown", "unknown", "succeeded", "pending", "unknown", "unknown")
	check(`SELECT array_agg(status ORDER BY id) FROM change_runs`, "unknown", "paused", "running")
	check(`SELECT array_agg(status ORDER BY id) FROM change_run_steps`, "unknown", "cancelled", "dispatched")
	check(`SELECT ARRAY[op_id] FROM change_run_steps WHERE id = 1`, "op-0123456789abcdef0123456789abcdef")
	check(`SELECT ARRAY[successes::text] FROM change_run_eligibility WHERE scope_key = 'scope1'`, "0")
	check(`SELECT array_agg(args->>'run_id') FROM jobs WHERE kind IN ('action_execute', 'change_run_dispatch', 'change_run_advance')`, "3")
	check(`SELECT ARRAY[(SELECT count(*)::text FROM jobs WHERE kind = 'database_restore_pending'),
		(SELECT count(*)::text FROM audit_log WHERE action = 'database.restore_reconciled')]`, "0", "1")
}
