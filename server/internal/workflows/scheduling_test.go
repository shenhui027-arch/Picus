package workflows

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/notify"
)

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
