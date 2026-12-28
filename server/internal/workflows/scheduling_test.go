package workflows

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/notify"
)

func TestQuarantineRestored(t *testing.T) {
	newEnv(t)
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Exercise the rollback path without newer columns, in a transaction that restores the test schema.
	if _, err := tx.Exec(ctx, `ALTER TABLE workflows DROP COLUMN preset_key;
		ALTER TABLE workflow_run_steps DROP COLUMN attempt, DROP COLUMN duration_ms;
		INSERT INTO workflows (name, trigger_type, enabled, next_run_at) VALUES
			('interval', 'schedule', true, now() - interval '1 day'),
			('cron', 'schedule', true, now()),
			('future', 'schedule', true, now() + interval '2 days'),
			('disabled', 'schedule', false, now() - interval '1 day');
		INSERT INTO workflow_versions (workflow_id, version, definition) VALUES
			(1, 1, '{"trigger":{"type":"schedule","interval_minutes":15}}'),
			(2, 1, '{"trigger":{"type":"schedule","cron":"15 9 * * *"}}');
		INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status) VALUES
			(1, 1, 'manual', 'queued'), (1, 1, 'manual', 'waiting'),
			(2, 1, 'schedule', 'running'), (2, 1, 'schedule', 'succeeded');
		INSERT INTO workflow_run_steps (run_id, step_id, seq, type, status, wait) VALUES
			(1, 'a', 1, 'query', 'pending', NULL),
			(2, 'b', 1, 'propose', 'waiting_approval', '{"request_id":1}'),
			(3, 'c', 1, 'notify', 'running', '{"deliveries":[1]}'),
			(3, 'd', 2, 'query', 'running', NULL),
			(3, 'e', 3, 'query', 'succeeded', NULL),
			(4, 'f', 1, 'query', 'succeeded', NULL);
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by,
			status, expires_at, origin_kind, origin_id)
		SELECT 'service.restart', '[]', 'high', 1, 'test', 'workflow', 'alice', 'pending', now(), kind, id
		FROM (VALUES ('workflow', 2), ('conversation', 2), ('workflow', 4)) AS origins(kind, id);
		INSERT INTO jobs (kind, args, max_attempts) VALUES
			('workflow_advance', '{"run_id":1}', 3), ('workflow_tick', '{}', 3), ('other', '{"run_id":1}', 3)`); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{3, 0} {
		if got, err := QuarantineRestored(ctx, tx, "Asia/Shanghai"); err != nil || got != want {
			t.Fatalf("quarantined %d runs, want %d, err %v", got, want, err)
		}
	}
	check := func(sql string, want ...string) {
		t.Helper()
		var got []string
		if err := tx.QueryRow(ctx, sql).Scan(&got); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v, err %v", sql, got, want, err)
		}
	}
	check(`SELECT array_agg(status ORDER BY id) FROM workflow_runs`, "interrupted", "interrupted", "interrupted", "succeeded")
	check(`SELECT array_agg(status || ':' || reason_code ORDER BY step_id) FROM workflow_run_steps WHERE wait IS NULL`,
		"skipped:run_ended", "unknown:interrupted", "unknown:interrupted", "failed:interrupted", "succeeded:", "succeeded:")
	check(`SELECT array_agg(status || ':' || error_code ORDER BY id) FROM action_requests`,
		"cancelled:workflow_run_interrupted", "pending:", "pending:")
	check(`SELECT array_agg(kind ORDER BY id) FROM jobs`, "workflow_tick", "other")
	check(`SELECT array_agg(action ORDER BY action) FROM audit_log`, "action.cancel", "workflow.interrupt", "workflow.interrupt", "workflow.interrupt")
	check(`SELECT array_agg(name ORDER BY id) FROM workflows WHERE
		(name = 'interval' AND enabled AND next_run_at = now() + interval '15 minutes') OR
		(name = 'cron' AND enabled AND next_run_at > now() AND next_run_at <= now() + interval '1 day'
			AND (next_run_at AT TIME ZONE 'Asia/Shanghai')::time = time '09:15') OR
		(name = 'future' AND enabled AND next_run_at = now() + interval '2 days') OR
		(name = 'disabled' AND NOT enabled AND next_run_at = now() - interval '1 day')`, "interval", "cron", "future", "disabled")
}

func TestSettleWaitingPreloadsOutsideTransaction(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	// Create a workflow waiting on an approval and a delivery, and verify that settleWaiting
	// never invokes Actions.Request or Notifier.Deliveries while holding a row lock on workflow_runs.
	var wfID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO workflows (name, trigger_type, enabled, version)
		VALUES ('preload-test', 'manual', true, 1) RETURNING id`).Scan(&wfID); err != nil {
		t.Fatal(err)
	}
	var runID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
		VALUES ($1, 1, 'manual', 'waiting') RETURNING id`, wfID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO workflow_run_steps (run_id, step_id, seq, type, name, status, wait)
		VALUES ($1, 's1', 0, 'propose', 'Approve', 'waiting_approval', '{"kind":"approval","request_id":42}'),
		       ($1, 's2', 1, 'notify', 'Notify', 'running', '{"kind":"delivery","deliveries":[77]}')`, runID); err != nil {
		t.Fatal(err)
	}

	assertRunRowUnlocked := func(where string) {
		t.Helper()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var got int64
		if err := tx.QueryRow(ctx, `SELECT id FROM workflow_runs WHERE id = $1 FOR UPDATE NOWAIT`, runID).Scan(&got); err != nil {
			t.Fatalf("%s called while workflow_runs row %d was locked FOR UPDATE: %v", where, runID, err)
		}
	}

	e.m.deps.Actions = &assertingActions{
		base: e.acts,
		onRequest: func(_ context.Context, id int64) (actions.Request, error) {
			assertRunRowUnlocked("Actions.Request")
			return actions.Request{ID: id, Status: actions.StatusSucceeded}, nil
		},
	}
	e.m.deps.Notifier = &assertingNotifier{
		base: e.notifier,
		onDeliveries: func(_ context.Context, ids []int64) ([]notify.DeliveryState, error) {
			assertRunRowUnlocked("Notifier.Deliveries")
			return []notify.DeliveryState{{ID: ids[0], Status: "sent"}}, nil
		},
	}

	if err := e.m.settleWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	var runStatus string
	if err := testPool.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1`, runID).Scan(&runStatus); err != nil {
		t.Fatal(err)
	}
	if runStatus != RunQueued {
		t.Fatalf("run status = %q, want %q", runStatus, RunQueued)
	}
}

func TestInterruptOrphansDoesNotHoldMuDuringQuery(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	var wfID, runID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO workflows (name, trigger_type, enabled, version)
		VALUES ('orphan-test', 'manual', true, 1) RETURNING id`).Scan(&wfID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
		VALUES ($1, 1, 'manual', 'running') RETURNING id`, wfID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	// Register an active driver for runID; interruptRun must leave it untouched.
	e.m.mu.Lock()
	e.m.drivers[runID] = &runDriver{}
	e.m.mu.Unlock()
	if err := e.m.interruptOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1`, runID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != RunRunning {
		t.Fatalf("active run status = %q, want %q", status, RunRunning)
	}
	// Removing the driver makes it an orphan; interruptOrphans interrupts it.
	e.m.mu.Lock()
	delete(e.m.drivers, runID)
	e.m.mu.Unlock()
	if err := e.m.interruptOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1`, runID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != RunInterrupted {
		t.Fatalf("orphaned run status = %q, want %q", status, RunInterrupted)
	}
}

type assertingActions struct {
	base      Actions
	onRequest func(context.Context, int64) (actions.Request, error)
}

func (a *assertingActions) Catalog() []actioncatalog.Action { return a.base.Catalog() }
func (a *assertingActions) ProposeFromWorkflow(ctx context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	return a.base.ProposeFromWorkflow(ctx, p, o)
}
func (a *assertingActions) Request(ctx context.Context, id int64) (actions.Request, error) {
	return a.onRequest(ctx, id)
}

type assertingNotifier struct {
	base         Notifier
	onDeliveries func(context.Context, []int64) ([]notify.DeliveryState, error)
}

func (n *assertingNotifier) Channels(ctx context.Context) ([]notify.ChannelRef, error) {
	return n.base.Channels(ctx)
}
func (n *assertingNotifier) LockChannelStates(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	return n.base.LockChannelStates(ctx, tx, ids)
}
func (n *assertingNotifier) SendTo(ctx context.Context, tx pgx.Tx, out notify.Outgoing) ([]int64, error) {
	return n.base.SendTo(ctx, tx, out)
}
func (n *assertingNotifier) Deliveries(ctx context.Context, ids []int64) ([]notify.DeliveryState, error) {
	return n.onDeliveries(ctx, ids)
}
func (n *assertingNotifier) Abandon(ctx context.Context, tx pgx.Tx, ids []int64, reason string) error {
	return n.base.Abandon(ctx, tx, ids, reason)
}
