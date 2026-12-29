package store_test

import "testing"

func TestActionRequestFinishUpgrade(t *testing.T) {
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 20261229130900); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO action_requests
		(action, steps, risk, device_id, reason, source, requested_by, status, created_at, expires_at,
		 decided_at, decided_by, execute_by, error_code, finished_at)
		SELECT 'diag.collect', '[]', 'low', 1, name, 'manual', 'operator', state, '2025-01-01', '2025-01-03',
			CASE WHEN decided THEN timestamptz '2025-01-02' END, 'reviewer',
			CASE WHEN approved THEN timestamptz '2025-01-04' END, code,
			CASE WHEN name = 'done' THEN timestamptz '2025-01-04' END
		FROM (VALUES
			('denied', 'rejected', true, false, ''),
			('withdrawn', 'cancelled', true, false, 'workflow_step_timeout'),
			('after-approval', 'cancelled', true, true, ''),
			('only-approval', 'cancelled', true, true, 'user_revoked'),
			('swept', 'expired', false, false, ''),
			('only-deadline', 'expired', false, false, ''),
			('conflicting', 'cancelled', false, false, ''),
			('result', 'failed', true, true, ''),
			('wrong-result', 'unknown', true, true, ''),
			('done', 'succeeded', true, true, ''),
			('open', 'approved', true, true, '')
		) AS f(name, state, decided, approved, code);
		INSERT INTO audit_log (at, actor, action, target, detail)
		SELECT '2025-01-05', 'system', event, 'action_request:' || r.id, jsonb_build_object('status', outcome)
		FROM action_requests r JOIN (VALUES
			('after-approval', 'action.cancel', ''), ('swept', 'action.expire', ''),
			('only-deadline', 'action.cancel', ''), ('conflicting', 'action.cancel', ''),
			('result', 'action.result', 'failed'), ('wrong-result', 'action.result', 'failed'),
			('done', 'action.result', 'succeeded'), ('open', 'action.approve', '')
		) AS f(name, event, outcome) ON f.name = r.reason;
		INSERT INTO audit_log (at, actor, action, target)
		SELECT '2025-01-06', 'system', 'action.cancel', 'action_request:' || id
		FROM action_requests WHERE reason = 'conflicting'`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261229172500); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var mismatches string
		if err := db.QueryRowContext(ctx, `SELECT coalesce(string_agg(reason, ', '), '')
			FROM action_requests WHERE finished_at IS DISTINCT FROM CASE
				WHEN reason IN ('denied', 'withdrawn') THEN timestamptz '2025-01-02'
				WHEN reason IN ('after-approval', 'swept', 'result') THEN timestamptz '2025-01-05'
				WHEN reason = 'done' THEN timestamptz '2025-01-04' END`).Scan(&mismatches); err != nil || mismatches != "" {
			t.Fatalf("incorrect finish times for %q: %v", mismatches, err)
		}
	}
	check()
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	check()
}
