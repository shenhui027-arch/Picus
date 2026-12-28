package store_test

import "testing"

func TestNotifyDeliveryAuthorizationUpgrade(t *testing.T) {
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 20261226100000); err != nil {
		t.Fatal(err)
	}
	// Simulate a stable and an edited destination, queue audits surviving a
	// cancellation, and waits whose original queue audits have expired.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notify_channels (name, kind, enabled, target_hint, credentials, created_at, updated_at)
		VALUES ('stable','webhook',true,'stable','','2020-01-01','2020-01-01'),
		       ('edited','webhook',true,'edited','','2020-01-01','2020-01-03'),
		       ('disabled','email',false,'mail','','2020-01-01','2020-01-01');

		INSERT INTO notify_deliveries (channel_id, event, title, message, created_at)
		SELECT id, 'created', name, '{"original":true}', '2020-01-02' FROM notify_channels;

		INSERT INTO workflows (name, trigger_type) VALUES ('legacy','manual');
		INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status, triggered_by)
		SELECT w.id, 1, 'manual', v.status, v.actor FROM workflows w CROSS JOIN
			(VALUES ('cancelled','cancelled'), ('active','waiting'), ('other','waiting')) v(actor,status)
			WHERE w.name = 'legacy';

		INSERT INTO notify_deliveries (channel_id, event, title, message, status, error, created_at)
		SELECT c.id, 'workflow', v.title, '{"original":true}', v.status, v.error, '2020-01-02'
		FROM notify_channels c CROSS JOIN (VALUES
			('audit-cancel','retrying',''), ('previous-failure','failed','original failure'),
			('wait-only','pending',''), ('conflict','pending',''), ('string-id','pending',''),
			('unowned','pending',''), ('already-sent','sent',''),
			('timeout-audit','pending',''), ('timeout-output','retrying',''), ('active-sibling','pending',''),
			('failed-before-timeout','failed','original failure')
		) v(title,status,error) WHERE c.name = 'stable';

		INSERT INTO audit_log (actor, action, target, detail)
		SELECT 'picus-workflow', 'notify.delivery.queue', 'notify_delivery:' || d.id,
		       jsonb_build_object('event','workflow','origin','workflow_run:' || r.id)
		FROM notify_deliveries d CROSS JOIN workflow_runs r
		WHERE (d.title IN ('audit-cancel','previous-failure') AND r.triggered_by = 'cancelled')
		   OR (d.title IN ('timeout-audit','timeout-output','active-sibling','failed-before-timeout') AND r.triggered_by = 'active');

		-- The old retry API reset both the state and the error of an abandoned
		-- delivery. Only the audit or the saved pre-timeout receipt remains.
		INSERT INTO audit_log (actor, action, target, detail)
		SELECT 'system', 'notify.delivery.abandon', 'notify_deliveries',
		       jsonb_build_object('reason','step_timeout','delivery_ids',jsonb_agg(id))
		FROM notify_deliveries WHERE title IN ('timeout-audit','already-sent');

		INSERT INTO workflow_run_steps (run_id, step_id, seq, type, name, status, reason_code, deadline_at, finished_at, output)
		SELECT r.id, 'expired', 3, 'notify', 'Expired', 'unknown', 'delivery_unknown', '2020-01-02', '2020-01-01 23:59:59.999',
		       jsonb_build_object('deliveries',jsonb_agg(jsonb_build_object('id', d.id, 'status', d.status)))
		FROM workflow_runs r CROSS JOIN notify_deliveries d
		WHERE r.triggered_by = 'active' AND d.title IN ('timeout-output','failed-before-timeout')
		GROUP BY r.id;

		INSERT INTO workflow_run_steps (run_id, step_id, seq, type, name, status, wait)
		SELECT r.id, 'send', 1, 'notify', 'Send', 'running',
		       jsonb_build_object('kind','delivery','deliveries',jsonb_agg(d.id))
		FROM workflow_runs r CROSS JOIN notify_deliveries d
		WHERE (r.triggered_by = 'active' AND d.title IN ('wait-only','conflict'))
		   OR (r.triggered_by = 'other' AND d.title = 'conflict')
		GROUP BY r.id;

		INSERT INTO workflow_run_steps (run_id, step_id, seq, type, name, status, wait)
		SELECT r.id, 'bad', 2, 'notify', 'Bad', 'running',
		       jsonb_build_object('kind','delivery','deliveries',jsonb_build_array(d.id::text))
		FROM workflow_runs r CROSS JOIN notify_deliveries d
		WHERE r.triggered_by = 'active' AND d.title = 'string-id';`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261228110400); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		title, status, owner, blocked string
		revision                      int
	}{
		{"stable", "pending", "", "", 0},
		{"edited", "pending", "", "", -1},
		{"disabled", "pending", "", "", -1},
		{"audit-cancel", "failed", "cancelled", "workflow_cancelled", 0},
		{"previous-failure", "failed", "cancelled", "workflow_cancelled", 0},
		{"wait-only", "pending", "active", "", 0},
		{"conflict", "failed", "", "workflow_owner_unverified", 0},
		{"string-id", "failed", "", "workflow_owner_unverified", 0},
		{"unowned", "failed", "", "workflow_owner_unverified", 0},
		{"already-sent", "sent", "", "", 0},
		{"timeout-audit", "failed", "active", "step_timeout", 0},
		{"timeout-output", "failed", "active", "step_timeout", 0},
		{"active-sibling", "pending", "active", "", 0},
		{"failed-before-timeout", "failed", "active", "", 0},
	} {
		var status, owner, blocked, message, failure string
		var revision int
		err := db.QueryRowContext(ctx, `SELECT d.status, COALESCE(r.triggered_by,''), d.retry_blocked_reason,
			d.target_revision, d.message->>'original', d.error FROM notify_deliveries d
			LEFT JOIN workflow_runs r ON r.id = d.workflow_run_id WHERE d.title = $1`, tc.title).
			Scan(&status, &owner, &blocked, &revision, &message, &failure)
		if err != nil || status != tc.status || owner != tc.owner || blocked != tc.blocked || revision != tc.revision ||
			message != "true" || (tc.title == "previous-failure" || tc.title == "failed-before-timeout") && failure != "original failure" {
			t.Fatalf("%s: status=%q owner=%q blocked=%q revision=%d message=%q error=%q err=%v",
				tc.title, status, owner, blocked, revision, message, failure, err)
		}
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	var total, cancelled, preserved int
	if err := db.QueryRowContext(ctx, `SELECT count(*),
		count(*) FILTER (WHERE title = 'audit-cancel' AND status = 'failed'),
		count(*) FILTER (WHERE message->>'original' = 'true') FROM notify_deliveries`).
		Scan(&total, &cancelled, &preserved); err != nil || total != 14 || cancelled != 1 || preserved != total {
		t.Fatalf("legacy records after rollback: total=%d cancelled=%d preserved=%d err=%v", total, cancelled, preserved, err)
	}
}
