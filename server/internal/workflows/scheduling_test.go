package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/notify"
	"picus/internal/secrets"
)

// Register the real sender before workflows.New so it gets the same deadline
// lookup as the server. Only notification workers start during these tests.
func parkedNotifications(t *testing.T, hookHandler http.HandlerFunc, branches ...string) (*env, *jobs.Queue, Run, map[string]int64) {
	t.Helper()
	box, err := secrets.New(strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	var sender *jobs.Queue
	e := newEnvWith(t, func(e *env, deps *Deps) {
		sender = jobs.New(testPool, e.log)
		deps.Notifier = notify.New(testPool, nil, box, sender, config.Config{}, e.log)
	})
	hook := httptest.NewServer(hookHandler)
	t.Cleanup(hook.Close)
	sealed, err := box.Seal("notify.channel", cfg(map[string]string{"url": hook.URL}))
	if err != nil {
		t.Fatal(err)
	}
	var channelID int64
	if err := testPool.QueryRow(t.Context(), `INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ($1, 'webhook', 'loopback', $2) RETURNING id`, hook.URL, sealed).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	def := Definition{Trigger: Trigger{Type: TriggerManual}}
	for _, id := range branches {
		def.Steps = append(def.Steps, Step{ID: id, Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: channelID, Title: id, Text: "test"})})
		def.Edges = append(def.Edges, Edge{From: TriggerNode, To: id})
	}
	run := e.runManually(e.create(def))
	e.start(run.ID, RunWaiting)
	ids := map[string]int64{}
	for id, step := range e.steps(run.ID) {
		if step.wait == nil || len(step.wait.Deliveries) != 1 {
			t.Fatalf("%s not enqueued: %+v", id, step)
		}
		ids[id] = step.wait.Deliveries[0]
	}
	return e, sender, run, ids
}

func waitForNotificationJobs(t *testing.T, ctx context.Context) {
	t.Helper()
	for {
		var pending int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'notify_send'`).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkflowDeliveryClaimHonorsDeadlineBeforeSettlement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var calls atomic.Int32
	e, sender, run, ids := parkedNotifications(t, func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}, "expired", "retry", "current")
	if _, err := testPool.Exec(ctx, `UPDATE workflow_run_steps SET deadline_at = now() - interval '1 second'
		WHERE run_id = $1 AND step_id IN ('expired', 'retry')`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE notify_deliveries SET status = 'retrying', attempts = 1 WHERE id = $1`, ids["retry"]); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE jobs SET run_at = now() + interval '1 hour' WHERE kind <> 'notify_send'`); err != nil {
		t.Fatal(err)
	}
	if err := sender.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer sender.Stop(ctx)
	waitForNotificationJobs(t, ctx)
	// No workflow tick has run. The sender alone must stop the expired
	// attempts without affecting a live sibling on exactly the same channel.
	steps := e.steps(run.ID)
	expectStep(t, steps, "expired", StepRunning, "")
	expectStep(t, steps, "retry", StepRunning, "")
	if calls.Load() != 1 {
		t.Fatalf("receiver got %d requests, want only the live branch", calls.Load())
	}
	states, err := e.m.deps.Notifier.Deliveries(ctx, []int64{ids["expired"], ids["retry"], ids["current"]})
	if err != nil {
		t.Fatal(err)
	}
	byID := indexDeliveries(states)
	for _, branch := range []string{"expired", "retry"} {
		d := byID[ids[branch]]
		if d.Status != "failed" || d.ErrorCode != "notify.delivery_abandoned" || d.ErrorParams["reason"] != "step_timeout" {
			t.Fatalf("%s was not stopped at claim time: %+v", branch, d)
		}
	}
	if byID[ids["current"]].Status != "sent" {
		t.Fatalf("live branch did not send: %+v", states)
	}
	if err := e.m.settleRun(ctx, run.ID, false); err != nil {
		t.Fatal(err)
	}
	steps = e.steps(run.ID)
	expectStep(t, steps, "current", StepSucceeded, "")
	expectStep(t, steps, "expired", StepFailed, "timeout")
	expectStep(t, steps, "retry", StepFailed, "timeout")
}

func TestMarkInterruptedStopsOnlyWaitingNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var calls atomic.Int32
	e, sender, run, ids := parkedNotifications(t, func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}, "queued", "retry", "manual")
	e.m.wg.Wait()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Completing one branch wakes the run. Its explicit retry is independent
	// of the two outstanding waits when the new driver is lost.
	exec(`UPDATE notify_deliveries SET status = 'failed', attempts = 1 WHERE id = $1`, ids["manual"])
	if err := e.m.settleRun(ctx, run.ID, false); err != nil {
		t.Fatal(err)
	}
	expectStep(t, e.steps(run.ID), "manual", StepFailed, "delivery_failed")
	exec(`UPDATE notify_deliveries SET status = 'pending' WHERE id = $1`, ids["manual"])
	exec(`UPDATE notify_deliveries SET status = 'retrying', attempts = 1 WHERE id = $1`, ids["retry"])
	if ok, err := claimRun(ctx, testPool, run.ID); err != nil || !ok {
		t.Fatalf("claim resumed run: ok=%v, err=%v", ok, err)
	}
	exec(`UPDATE workflow_run_steps SET deadline_at = now() - interval '1 second' WHERE run_id = $1 AND step_id = 'retry'`, run.ID)
	if err := e.m.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE jobs SET run_at = now() + interval '1 hour' WHERE kind <> 'notify_send'`)
	if err := sender.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer sender.Stop(ctx)
	waitForNotificationJobs(t, ctx)
	states, err := e.m.deps.Notifier.Deliveries(ctx, []int64{ids["queued"], ids["retry"], ids["manual"]})
	if err != nil {
		t.Fatal(err)
	}
	byID := indexDeliveries(states)
	if calls.Load() != 1 || byID[ids["manual"]].Status != "sent" {
		t.Fatalf("only the completed branch's manual retry should send: calls=%d, deliveries=%+v", calls.Load(), states)
	}
	steps := e.steps(run.ID)
	for _, id := range []string{"queued", "retry"} {
		expectStep(t, steps, id, StepFailed, "interrupted")
		d := byID[ids[id]]
		if d.Status != "failed" || d.ErrorCode != "notify.delivery_abandoned" || d.ErrorParams["reason"] != "workflow_run_interrupted" {
			t.Fatalf("interrupted delivery %s: %+v", id, d)
		}
	}
}

func TestRevocationStopsOnlyUnsentWorkflowNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered := make(chan struct{})
	hold, release := context.WithCancel(ctx)
	defer release()
	var calls atomic.Int32
	e, sender, run, ids := parkedNotifications(t, func(http.ResponseWriter, *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-hold.Done()
	}, "queued", "retry", "manual", "sending")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE notify_deliveries SET status='retrying', attempts=1 WHERE id=$1`, ids["retry"])
	exec(`UPDATE notify_deliveries SET status='failed', error='previous failure', attempts=3 WHERE id=$1`, ids["manual"])
	exec(`INSERT INTO notify_deliveries (channel_id,event,title,message,workflow_run_id)
		SELECT channel_id,'created','ordinary','{}',workflow_run_id FROM notify_deliveries WHERE id=$1`, ids["queued"])
	exec(`UPDATE jobs SET run_at=now()+interval '1 hour' WHERE kind <> 'notify_send' OR (args->>'delivery_id')::bigint <> $1`, ids["sending"])
	if err := sender.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		release()
		if err := sender.Stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("sender never reached the receiver")
	}
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(notify.StopWorkflowDeliveriesOf)
	for _, role := range []string{"viewer", "admin"} {
		if _, err := service.UpdateUser(ctx, auth.User{ID: 3, Username: "root", Role: "admin"}, adminUser.ID, auth.UserChange{Role: &role}); err != nil {
			t.Fatal(err)
		}
	}
	release()
	exec(`UPDATE jobs SET run_at=now() WHERE kind='notify_send' AND attempt=0`)
	waitForNotificationJobs(t, ctx)
	states, err := e.m.deps.Notifier.Deliveries(ctx, []int64{ids["queued"], ids["retry"], ids["sending"]})
	if err != nil {
		t.Fatal(err)
	}
	byID := indexDeliveries(states)
	if calls.Load() != 1 || byID[ids["sending"]].Status != "sent" ||
		byID[ids["queued"]].ErrorParams["reason"] != "user_revoked" || byID[ids["retry"]].ErrorParams["reason"] != "user_revoked" {
		t.Fatalf("revoked notifications dispatched or receipt lost: %+v, calls=%d", states, calls.Load())
	}
	var previous, ordinary, audits int
	if err := testPool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM notify_deliveries WHERE id=$1 AND retry_blocked_reason='user_revoked' AND error='previous failure'),
		(SELECT count(*) FROM notify_deliveries WHERE workflow_run_id=$2 AND event='created' AND retry_blocked_reason=''),
		(SELECT count(*) FROM audit_log WHERE action='notify.delivery.abandon' AND detail->>'reason'='user_revoked')`,
		ids["manual"], run.ID).Scan(&previous, &ordinary, &audits); err != nil || previous != 1 || ordinary != 1 || audits != 1 {
		t.Fatalf("previous=%d ordinary=%d audits=%d err=%v", previous, ordinary, audits, err)
	}
}

func TestCancelRunSettlesParallelNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered := make(chan struct{})
	hold, release := context.WithCancel(ctx)
	defer release()
	var calls atomic.Int32
	e, sender, run, ids := parkedNotifications(t, func(http.ResponseWriter, *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-hold.Done()
	}, "queued", "retry", "manual", "sent", "sending", "expired")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// One timeout must leave the other branches alone. A manual retry can
	// already have lost its step wait by the time the whole run is cancelled.
	exec(`UPDATE workflow_run_steps SET deadline_at = now() - interval '1 second' WHERE run_id = $1 AND step_id = 'expired'`, run.ID)
	exec(`UPDATE notify_deliveries SET status = 'failed' WHERE id = $1`, ids["manual"])
	if err := e.m.settleRun(ctx, run.ID, false); err != nil {
		t.Fatal(err)
	}
	steps := e.steps(run.ID)
	expectStep(t, steps, "expired", StepFailed, "timeout")
	expectStep(t, steps, "manual", StepFailed, "delivery_failed")
	expectStep(t, steps, "queued", StepRunning, "")
	exec(`UPDATE notify_deliveries SET status = 'pending' WHERE id = $1`, ids["manual"])
	exec(`UPDATE notify_deliveries SET status = 'retrying', attempts = 1 WHERE id = $1`, ids["retry"])
	exec(`UPDATE notify_deliveries SET status = 'sent', sent_at = now() WHERE id = $1`, ids["sent"])
	// Allow just one real HTTP request to start. The rest of the queue
	// resumes only after cancellation has committed.
	exec(`UPDATE jobs SET run_at = now() + interval '1 hour'
		WHERE kind <> 'notify_send' OR (args->>'delivery_id')::bigint <> $1`, ids["sending"])
	if err := sender.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		release()
		if err := sender.Stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("sender never reached the receiver")
	}
	abort := errors.New("withdraw failed")
	e.m.deps.Withdraw = func(context.Context, pgx.Tx, string, string, int64, string) error { return abort }
	if _, err := e.m.cancelRequestedRun(ctx, run.WorkflowID, run.ID, "alice"); !errors.Is(err, abort) {
		t.Fatalf("cancel should have rolled back: %v", err)
	}
	states, err := e.m.deps.Notifier.Deliveries(ctx, []int64{ids["retry"]})
	if err != nil || len(states) != 1 || states[0].Status != "retrying" || e.steps(run.ID)["retry"].wait == nil {
		t.Fatalf("partial cancellation: %+v, %v", states, err)
	}
	e.m.deps.Withdraw = e.recordWithdraw
	if _, err := e.m.cancelRequestedRun(ctx, run.WorkflowID, run.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	steps = e.steps(run.ID)
	expectStep(t, steps, "sent", StepSucceeded, "")
	expectStep(t, steps, "sending", StepUnknown, "delivery_unknown")
	expectStep(t, steps, "manual", StepFailed, "delivery_failed")
	check := func(step RunStep, status, code, reason string) {
		t.Helper()
		var out struct{ Deliveries []notify.DeliveryState }
		if step.wait != nil || json.Unmarshal(step.Output, &out) != nil || len(out.Deliveries) != 1 {
			t.Fatalf("missing final receipt: %+v", step)
		}
		d := out.Deliveries[0]
		if d.ID != ids[step.StepID] || d.Status != status || d.ErrorCode != code || (reason != "" && d.ErrorParams["reason"] != reason) {
			t.Fatalf("%s receipt: %+v", step.StepID, d)
		}
	}
	for _, id := range []string{"queued", "retry"} {
		expectStep(t, steps, id, StepFailed, "cancelled")
		check(steps[id], "failed", "notify.delivery_abandoned", "workflow_cancelled")
	}
	check(steps["expired"], "failed", "notify.delivery_abandoned", "step_timeout")
	check(steps["sent"], "sent", "", "")
	check(steps["sending"], "skipped", "notify.delivery_unknown", "workflow_cancelled")
	release()
	exec(`UPDATE jobs SET run_at = now() WHERE kind = 'notify_send' AND attempt = 0`)
	waitForNotificationJobs(t, ctx)
	if calls.Load() != 1 {
		t.Fatalf("receiver got %d requests, expected only the one already in flight", calls.Load())
	}
	detail := []RunStep{steps["sending"]}
	if err := e.m.refreshDeliveryReceipts(ctx, detail); err != nil {
		t.Fatal(err)
	}
	check(detail[0], "sent", "", "")
	check(e.steps(run.ID)["sending"], "skipped", "notify.delivery_unknown", "workflow_cancelled")
}

func TestWorkflowLegacyTimeoutRefreshesUnfinishedReceipts(t *testing.T) {
	old := []notify.DeliveryState{
		{ID: 11, Status: "pending", Channel: "original", Recipient: "original@example.test"},
		{ID: 12, Status: "retrying", ErrorCode: "notify.delivery_unreachable"},
		{ID: 13, Status: "sent"},
		{ID: 14, Status: "failed", ErrorCode: "notify.delivery_failed"},
	}
	steps := []RunStep{{Type: StepNotify, Status: StepUnknown, ReasonCode: "delivery_unknown",
		Output: cfg(map[string]any{"deliveries": old})}}
	m := Module{deps: Deps{Notifier: &assertingNotifier{onDeliveries: func(_ context.Context, ids []int64) ([]notify.DeliveryState, error) {
		if !slices.Equal(ids, []int64{11, 12}) {
			t.Fatalf("legacy lookup requested %v", ids)
		}
		return []notify.DeliveryState{
			{ID: 12, Status: "failed", ErrorCode: "notify.delivery_abandoned", ErrorParams: map[string]any{"reason": "step_timeout"}},
			{ID: 11, Status: "sent", Channel: "renamed", Recipient: "new@example.test"},
		}, nil
	}}}}
	if err := m.refreshDeliveryReceipts(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	var out struct{ Deliveries []notify.DeliveryState }
	if json.Unmarshal(steps[0].Output, &out) != nil || len(out.Deliveries) != 4 {
		t.Fatalf("legacy output: %s", steps[0].Output)
	}
	got := out.Deliveries
	if steps[0].Status != StepUnknown || steps[0].ReasonCode != "delivery_unknown" ||
		got[0].Status != "sent" || got[0].Channel != old[0].Channel || got[0].Recipient != old[0].Recipient ||
		got[1].Status != "failed" || got[1].ErrorParams["reason"] != "step_timeout" ||
		got[2].Status != "sent" || got[3].Status != "failed" || got[3].ErrorCode != old[3].ErrorCode {
		t.Fatalf("legacy receipt refresh changed the original decision or missed a result: %+v", steps[0])
	}
}

func TestWorkflowDeliveryReceiptVisibility(t *testing.T) {
	// A partial cancellation must keep every recipient's actual status. Only
	// the unconfirmed recipient needs refreshing, even after a channel rename.
	o := deliveryOutcome(&waitState{Deliveries: []int64{1, 2, 3}}, indexDeliveries([]notify.DeliveryState{
		{ID: 1, Status: "sent"},
		{ID: 2, Status: "failed", ErrorCode: "notify.delivery_abandoned", ErrorParams: map[string]any{"reason": "workflow_cancelled"}},
		{ID: 3, Status: "skipped", Channel: "old", ErrorCode: "notify.delivery_unknown"},
	}), true)
	if o.status != StepUnknown || o.reasonCode != "delivery_unknown" {
		t.Fatalf("partial cancellation: %+v", o)
	}
	steps := []RunStep{{Type: StepNotify, Status: o.status, ReasonCode: o.reasonCode, Output: cfg(o.output)}}
	m := Module{deps: Deps{Notifier: &assertingNotifier{onDeliveries: func(_ context.Context, ids []int64) ([]notify.DeliveryState, error) {
		if !slices.Equal(ids, []int64{3}) {
			t.Fatalf("refreshed deliveries %v", ids)
		}
		return []notify.DeliveryState{{ID: 3, Channel: "new", Status: "failed", ErrorCode: "notify.delivery_receiver_rejected",
			Error: "private", ErrorParams: map[string]any{"detail": "private"}}}, nil
	}}}}
	if err := m.refreshDeliveryReceipts(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	var out struct{ Deliveries []notify.DeliveryState }
	if json.Unmarshal(steps[0].Output, &out) != nil || len(out.Deliveries) != 3 || out.Deliveries[2].ErrorParams["detail"] != "private" {
		t.Fatalf("full receipt: %s", steps[0].Output)
	}
	hideDetails(steps, operatorUser)
	out.Deliveries = nil
	if json.Unmarshal(steps[0].Output, &out) != nil || len(out.Deliveries) != 3 ||
		out.Deliveries[0].Status != "sent" || out.Deliveries[1].ErrorParams["reason"] != "workflow_cancelled" ||
		out.Deliveries[2].Channel != "old" || out.Deliveries[2].Status != "failed" ||
		out.Deliveries[2].Error != "" || out.Deliveries[2].ErrorParams != nil {
		t.Fatalf("operator receipt: %s", steps[0].Output)
	}
}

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
	check(`SELECT array_agg(status ORDER BY id) FROM action_requests WHERE finished_at = decided_at`, "cancelled")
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

func (n *assertingNotifier) UseWorkflowDeadline(read func(context.Context, pgx.Tx, int64, int64) (*time.Time, error)) {
	n.base.UseWorkflowDeadline(read)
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
func (n *assertingNotifier) Abandon(ctx context.Context, tx pgx.Tx, runID int64, ids []int64, reason string) ([]notify.DeliveryState, error) {
	return n.base.Abandon(ctx, tx, runID, ids, reason)
}
