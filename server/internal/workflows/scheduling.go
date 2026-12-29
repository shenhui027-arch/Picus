package workflows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/notify"
)

// tick is the periodic job. Each part is independent; an error in one is logged and the others still run.
//  1. fireSchedules.
//  2. settleWaiting.
//  3. Requeue runs that have no advance job and are ready to be driven.
//  4. Finished runs older than retainRuns days are deleted, deleteBatch at a time.
//  5. Interrupt running runs that have no driver.
func (m *Module) tick(ctx context.Context) error {
	var problems []error
	if err := m.fireSchedules(ctx); err != nil {
		m.log.Error("fire workflow schedules", "error", err)
		problems = append(problems, err)
	}
	if err := m.settleWaiting(ctx); err != nil {
		m.log.Error("settle waiting workflows", "error", err)
		problems = append(problems, err)
	}
	if err := m.requeue(ctx); err != nil {
		m.log.Error("requeue workflow runs", "error", err)
		problems = append(problems, err)
	}
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM workflow_runs WHERE id IN
			(SELECT id FROM workflow_runs WHERE finished_at < now() - make_interval(days => $1)
			ORDER BY finished_at, id LIMIT $2 FOR UPDATE SKIP LOCKED) RETURNING id`, retainRuns, deleteBatch)
		if err != nil {
			return fmt.Errorf("delete expired workflow runs: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("delete expired workflow runs: %w", err)
		}
		for _, id := range ids {
			if err := auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.run.delete", runTarget(id),
				map[string]any{"reason": "retention"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.log.Error("retain workflow runs", "error", err)
		problems = append(problems, err)
	}
	if err := m.interruptOrphans(ctx); err != nil {
		m.log.Error("interrupt orphaned workflow runs", "error", err)
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// nextScheduleTime returns the next UTC trigger instant for a schedule trigger, supporting both
// standard 5-field Cron (evaluated in trigger.Timezone or site timezone / UTC) and IntervalMinutes.
func (m *Module) nextScheduleTime(t Trigger, now time.Time) (*time.Time, error) {
	if t.Type != TriggerSchedule {
		return nil, nil
	}
	if expr := strings.TrimSpace(t.Cron); expr != "" {
		loc, _, err := resolveLocation(t.Timezone, m.deps.Timezone)
		if err != nil {
			return nil, fmt.Errorf("resolve schedule timezone: %w", err)
		}
		sched, err := ParseCron(expr)
		if err != nil {
			return nil, fmt.Errorf("parse schedule cron: %w", err)
		}
		next, err := sched.Next(now, loc)
		if err != nil {
			return nil, fmt.Errorf("compute next cron run: %w", err)
		}
		utc := next.UTC()
		return &utc, nil
	}
	if t.IntervalMinutes <= 0 {
		return nil, fmt.Errorf("schedule trigger requires cron or positive interval_minutes")
	}
	next := now.UTC().Add(time.Duration(t.IntervalMinutes) * time.Minute)
	return &next, nil
}

// fireSchedules starts a run for every enabled schedule workflow that is due (next_run_at <= now,
// FOR UPDATE SKIP LOCKED, at most maxDueWorkflows), with dedupe key "schedule:<next_run_at in
// RFC 3339>", and advances next_run_at using cron or interval — also when skipped or deduplicated.
func (m *Module) fireSchedules(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM workflows WHERE enabled AND trigger_type = 'schedule' AND next_run_at <= now()
			ORDER BY next_run_at, id LIMIT $1 FOR UPDATE SKIP LOCKED`, maxDueWorkflows)
		if err != nil {
			return fmt.Errorf("find due workflows: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("find due workflows: %w", err)
		}
		for _, id := range ids {
			w, err := getWorkflow(ctx, tx, id, false)
			if err != nil {
				return err
			}
			if w.NextRunAt == nil {
				continue
			}
			epoch, allowed, err := enablerEpoch(ctx, tx, w)
			if err != nil {
				return err
			}
			if !allowed {
				m.log.Warn("skip workflow schedule for restricted delegate", "workflow", id, "on_behalf_of", w.EnabledBy)
			} else {
				_, _, err = m.createRun(ctx, tx, newRun{workflow: w, def: *w.Definition, trigger: triggerPayload{Type: TriggerSchedule},
					dedupeKey: "schedule:" + w.NextRunAt.UTC().Format(time.RFC3339), onBehalfOf: w.EnabledBy, onBehalfOfID: w.enabledByID, delegationEpoch: epoch})
				if err != nil {
					return err
				}
			}
			nextAt, err := m.nextScheduleTime(w.Trigger, time.Now())
			if err != nil {
				return fmt.Errorf("compute next workflow run: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE workflows SET next_run_at = $2 WHERE id = $1`, id, nextAt); err != nil {
				return fmt.Errorf("schedule next workflow run: %w", err)
			}
			detail := map[string]any{"interval_minutes": w.Trigger.IntervalMinutes}
			if strings.TrimSpace(w.Trigger.Cron) != "" {
				detail = map[string]any{"cron": w.Trigger.Cron, "timezone": w.Trigger.Timezone}
			}
			if err := auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.schedule", workflowTarget(id), detail); err != nil {
				return err
			}
		}
		return nil
	})
}

type approvalSnapshot struct {
	req actions.Request
	err error
}

type deliverySnapshot struct {
	deliveries []notify.DeliveryState
	err        error
}

type settleSnapshot struct {
	approvals  map[int64]approvalSnapshot
	deliveries map[string]deliverySnapshot
}

var errSettleReload = errors.New("reload workflow wait snapshot")

// Active drivers check their own waits so settlement cannot race a decision to park.
// External approval and delivery states are always loaded before taking row locks.
func (m *Module) settleWaiting(ctx context.Context) error {
	m.mu.Lock()
	for _, driver := range m.drivers {
		select {
		case driver.tick <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()
	rows, err := m.pool.Query(ctx, `SELECT id FROM workflow_runs WHERE status IN ('waiting', 'queued') ORDER BY id`)
	if err != nil {
		return fmt.Errorf("list waiting workflow runs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("list waiting workflow runs: %w", err)
	}
	var problems []error
	for _, id := range ids {
		if err := m.settleRun(ctx, id, false); err != nil {
			m.log.Error("settle workflow run", "run", id, "error", err)
			problems = append(problems, fmt.Errorf("settle workflow run %d: %w", id, err))
		}
	}
	return errors.Join(problems...)
}

func (m *Module) preloadSettle(ctx context.Context, runID int64) (settleSnapshot, error) {
	snap := settleSnapshot{
		approvals:  map[int64]approvalSnapshot{},
		deliveries: map[string]deliverySnapshot{},
	}
	steps, err := runSteps(ctx, m.pool, runID)
	if err != nil {
		return snap, err
	}
	callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	for _, step := range steps {
		if step.wait == nil || stepEnded(step.Status) {
			continue
		}
		switch step.wait.Kind {
		case "approval":
			if m.deps.Actions != nil {
				if _, seen := snap.approvals[step.wait.RequestID]; !seen {
					req, reqErr := m.deps.Actions.Request(callCtx, step.wait.RequestID)
					snap.approvals[step.wait.RequestID] = approvalSnapshot{req: req, err: reqErr}
				}
			}
		case "delivery":
			if m.deps.Notifier != nil && (step.deadline == nil || time.Now().Before(*step.deadline)) {
				deliveries, delErr := m.deps.Notifier.Deliveries(callCtx, step.wait.Deliveries)
				snap.deliveries[step.StepID] = deliverySnapshot{deliveries: deliveries, err: delErr}
			}
		}
	}
	return snap, nil
}

func (m *Module) settleRun(ctx context.Context, id int64, driving bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("workflow wait check panicked (%T)", v)
		}
	}()
	for attempt := range 2 {
		snap, err := m.preloadSettle(ctx, id)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			var status string
			err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 FOR UPDATE`, id).Scan(&status)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("lock waiting workflow run: %w", err)
			}
			if (driving && status != RunRunning) || (!driving && status != RunWaiting && status != RunQueued) {
				return nil
			}
			steps, err := runSteps(ctx, tx, id)
			if err != nil {
				return err
			}
			changed := false
			for _, step := range steps {
				if step.wait == nil || stepEnded(step.Status) {
					continue
				}
				settled, err := m.settle(ctx, tx, id, step, snap, attempt == 0)
				if err != nil {
					return err
				}
				changed = changed || settled
			}
			// Active drivers recheck the graph themselves. If a different wait
			// already queued this run, settle without enqueuing a second job.
			if driving || !changed || status == RunQueued {
				return nil
			}
			after, err := runSteps(ctx, tx, id)
			if err != nil {
				return err
			}
			previous := map[string]string{}
			for _, step := range steps {
				previous[step.StepID] = step.Status
			}
			for _, step := range after {
				if !stepEnded(previous[step.StepID]) && stepEnded(step.Status) {
					if _, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = 'queued' WHERE id = $1 AND status = 'waiting'`, id); err != nil {
						return fmt.Errorf("queue settled workflow run: %w", err)
					}
					if err := m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, nil); err != nil {
						return err
					}
					return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.requeue", runTarget(id), nil)
				}
			}
			return nil
		})
		if errors.Is(err, errSettleReload) && attempt == 0 {
			continue
		}
		return err
	}
	return nil
}

// settle checks one waiting step using preloaded snapshots so no extra pool connection is acquired inside tx.
func (m *Module) settle(ctx context.Context, tx pgx.Tx, runID int64, s RunStep, snap settleSnapshot, allowReload bool) (changed bool, err error) {
	if s.wait == nil || stepEnded(s.Status) {
		return false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	o := outcome{status: s.Status, output: s.Output, cut: s.cut, reasonCode: s.ReasonCode, reasonParams: s.ReasonParams, wait: s.wait}
	expired := s.deadline != nil && !time.Now().Before(*s.deadline)
	switch s.wait.Kind {
	case "sleep":
		if time.Now().Before(s.wait.Until) {
			return false, nil
		}
		o.status, o.wait = StepSucceeded, nil
	case "approval":
		if m.deps.Actions == nil {
			o = failed("internal", nil)
			break
		}
		pre, ok := snap.approvals[s.wait.RequestID]
		if !ok {
			if allowReload {
				return false, errSettleReload
			}
			return false, nil
		}
		req, err := pre.req, pre.err
		timedOut := false
		if err == nil && req.Status == actions.StatusPending && expired {
			var withdrawErr error
			timedOut, withdrawErr = m.deps.WithdrawOne(callCtx, tx, "system", actions.OriginWorkflow, runID, req.ID, "workflow_step_timeout")
			if withdrawErr != nil {
				return false, withdrawErr
			}
			if timedOut {
				req.Status, req.DecidedBy = actions.StatusCancelled, "system"
			} else if allowReload {
				return false, errSettleReload
			} else {
				return false, nil
			}
		}
		if errors.Is(err, actions.ErrNotFound) {
			o = failed("internal", nil)
			break
		}
		if err != nil {
			return false, fmt.Errorf("read workflow approval: %w", err)
		}
		o.output = map[string]any{"request_id": req.ID, "status": req.Status, "decided_by": req.DecidedBy,
			"decision_note": req.DecisionNote, "exit_code": req.ExitCode, "error_text": req.ErrorText}
		switch req.Status {
		case actions.StatusPending:
		case actions.StatusApproved, actions.StatusRunning:
			o.status = StepRunning
		case actions.StatusSucceeded:
			o.status, o.wait = StepSucceeded, nil
		case actions.StatusFailed:
			o.status, o.reasonCode, o.wait = StepFailed, "action_failed", nil
		case actions.StatusUnknown:
			o.status, o.reasonCode, o.wait = StepUnknown, "action_unknown", nil
		case actions.StatusRejected, actions.StatusExpired, actions.StatusCancelled:
			o.status, o.reasonCode, o.wait = StepFailed, req.Status, nil
			if timedOut {
				o.reasonCode = "approval_timeout"
			}
		default:
			o.status, o.reasonCode, o.wait = StepFailed, "internal", nil
		}
	case "delivery":
		if m.deps.Notifier == nil {
			o = outcome{status: StepUnknown, reasonCode: "delivery_unknown"}
			break
		}
		// On timeout the locked result supersedes any earlier snapshot. A
		// sender may have completed or claimed the delivery since preload.
		if expired {
			deliveries, err := m.deps.Notifier.Abandon(callCtx, tx, 0, s.wait.Deliveries, "step_timeout")
			if err != nil {
				return false, err
			}
			o = deliveryOutcome(s.wait, indexDeliveries(deliveries), true)
			break
		}
		pre, ok := snap.deliveries[s.StepID]
		if !ok {
			if allowReload {
				return false, errSettleReload
			}
			return false, nil
		}
		if pre.err != nil {
			return false, fmt.Errorf("read workflow deliveries: %w", pre.err)
		}
		o = deliveryOutcome(s.wait, indexDeliveries(pre.deliveries), false)
	default:
		o = failed("internal", nil)
	}
	changed = o.status != s.Status
	raw, cut, err := encodeOutput(o.output)
	if err != nil {
		return false, fmt.Errorf("encode settled workflow output: %w", err)
	}
	cut = mergeCutPaths(cut, o.cut)
	cutChanged := !slices.EqualFunc(cut, s.cut, func(a, b []string) bool { return slices.Equal(a, b) })
	if changed || string(raw) != string(s.Output) || cutChanged || o.reasonCode != s.ReasonCode {
		if err := saveLockedStep(ctx, tx, runID, s.StepID, o, nil, 0); err != nil {
			return false, err
		}
	}
	return changed, nil
}

// The sender already holds the delivery lock. Never lock the run here:
// cancellation takes those locks in the opposite order. A manual retry of
// a completed step has no active wait and keeps its own retry policy.
func deliveryDeadline(ctx context.Context, tx pgx.Tx, runID, deliveryID int64) (*time.Time, error) {
	var deadline *time.Time
	err := tx.QueryRow(ctx, `SELECT deadline_at FROM workflow_run_steps
		WHERE run_id = $1 AND type = 'notify' AND status = 'running'
			AND wait->'deliveries' @> jsonb_build_array($2::bigint)`, runID, deliveryID).Scan(&deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workflow delivery deadline: %w", err)
	}
	return deadline, nil
}

func indexDeliveries(deliveries []notify.DeliveryState) map[int64]notify.DeliveryState {
	byID := make(map[int64]notify.DeliveryState, len(deliveries))
	for _, d := range deliveries {
		byID[d.ID] = d
	}
	return byID
}

// A cancellation or deadline stops retries, but cannot recall a send that
// already started. Each step records only its own recipients, in queue order.
func deliveryOutcome(wait *waitState, byID map[int64]notify.DeliveryState, stopped bool) outcome {
	deliveries := make([]notify.DeliveryState, 0, len(wait.Deliveries))
	unfinished, unknown := len(wait.Deliveries) == 0, false
	reason := ""
	for _, id := range wait.Deliveries {
		d, ok := byID[id]
		if !ok {
			unfinished = true
			continue
		}
		deliveries = append(deliveries, d)
		switch {
		case d.Status == "sent":
		case d.ErrorCode == "notify.delivery_unknown":
			unknown = true
		case d.Status == "failed" || d.Status == "skipped":
			if reason == "" {
				reason = "delivery_failed"
			}
			if d.ErrorCode == "notify.delivery_abandoned" {
				switch d.ErrorParams["reason"] {
				case "workflow_cancelled":
					reason = "cancelled"
				case "step_timeout":
					reason = "timeout"
				}
			}
		default:
			unfinished = true
		}
	}
	o := outcome{status: StepSucceeded, output: map[string]any{"deliveries": deliveries}}
	switch {
	case unfinished && !stopped:
		o.status, o.wait = StepRunning, wait
	case unfinished || unknown:
		o.status, o.reasonCode = StepUnknown, "delivery_unknown"
	case reason != "":
		o.status, o.reasonCode = StepFailed, reason
	}
	return o
}

// MarkInterrupted is called once at startup, after the queue started. It interrupts runs without a
// driver and queues an advance job for each queued run. Waiting runs are queued too: a branch that
// became ready while no driver slot was free may have lost its wake-up, and a driver that finds
// nothing ready parks the run again.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	if err := m.interruptOrphans(ctx); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = 'queued' WHERE status = 'waiting'`); err != nil {
			return fmt.Errorf("queue waiting workflow runs: %w", err)
		}
		rows, err := tx.Query(ctx, `SELECT id FROM workflow_runs WHERE status = 'queued' ORDER BY id FOR UPDATE`)
		if err != nil {
			return fmt.Errorf("list queued workflow runs: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("list queued workflow runs: %w", err)
		}
		for _, id := range ids {
			if err := m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, nil); err != nil {
				return err
			}
			if err := auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.requeue", runTarget(id), nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Module) hasDriver(runID int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.drivers[runID] != nil
}

func (m *Module) interruptOrphans(ctx context.Context) error {
	// Snapshot running runs without holding m.mu across SQL; interruptRun rechecks m.drivers
	// after locking the run row FOR UPDATE so a concurrently started/parked driver cannot race.
	readCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	rows, err := m.pool.Query(readCtx, `SELECT id FROM workflow_runs WHERE status = 'running' ORDER BY id`)
	if err != nil {
		cancel()
		return fmt.Errorf("list running workflow runs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	cancel()
	if err != nil {
		return fmt.Errorf("list running workflow runs: %w", err)
	}
	m.mu.Lock()
	ids = slices.DeleteFunc(ids, func(id int64) bool { return m.drivers[id] != nil })
	m.mu.Unlock()
	var problems []error
	for _, id := range ids {
		if err := m.interruptRun(ctx, m.pool, id, true); err != nil {
			problems = append(problems, fmt.Errorf("interrupt workflow run %d: %w", id, err))
		}
	}
	return errors.Join(problems...)
}

const interruptStepsSQL = `UPDATE workflow_run_steps SET
	status = CASE WHEN status = 'pending' THEN 'skipped' WHEN type IN ('notify', 'propose') THEN 'unknown' ELSE 'failed' END,
	reason_code = CASE WHEN status = 'pending' THEN 'run_ended' ELSE 'interrupted' END, reason_params = '{}',
	wait = NULL, finished_at = now()
	WHERE status IN ('pending', 'running', 'waiting_approval')`

const interruptRunsSQL = `UPDATE workflow_runs SET status = 'interrupted', reason_code = 'interrupted',
	reason_params = '{}', finished_at = now()`

// QuarantineRestored runs only in the confirmed restore transaction, before workers start.
// Unlike a normal restart, a restored queue or parked run may already have produced effects.
// Keep the queries compatible with rollback to v0.1.1.
func QuarantineRestored(ctx context.Context, tx pgx.Tx, timezone string) (int64, error) {
	var count int64
	err := tx.QueryRow(ctx, `WITH affected AS (
		`+interruptRunsSQL+` WHERE status IN ('queued', 'waiting', 'running') RETURNING id
	), steps AS (
		`+interruptStepsSQL+` AND run_id IN (SELECT id FROM affected)
	), withdrawn AS (
		UPDATE action_requests SET status = 'cancelled', decided_by = 'system',
			decided_at = now(), error_code = 'workflow_run_interrupted'
		WHERE status = 'pending' AND origin_kind = $2 AND origin_id IN (SELECT id FROM affected)
		RETURNING id, action, requested_by, origin_kind, origin_id, error_code
	), audited AS (
		INSERT INTO audit_log (actor, action, target, detail)
		SELECT $1::text, 'workflow.interrupt', 'workflow_run:' || id, '{"reason_code":"interrupted"}'::jsonb FROM affected
		UNION ALL
		SELECT 'system', 'action.cancel', 'action_request:' || id, jsonb_build_object('reason', error_code,
			'action', action, 'requested_by', requested_by, 'origin_kind', origin_kind, 'origin_id', origin_id) FROM withdrawn
	), removed AS (
		DELETE FROM jobs WHERE kind = $3
	)
	SELECT count(*) FROM affected`, workflowUser.Username, actions.OriginWorkflow, (advanceArgs{}).Kind()).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("interrupt restored workflows: %w", err)
	}

	// Read only the trigger of the current version. A rollback target may lack newer
	// workflow columns. Skip missed fires without creating a run or changing the definition.
	rows, err := tx.Query(ctx, `SELECT w.id, v.definition->'trigger', now() FROM workflows w
		LEFT JOIN workflow_versions v ON v.workflow_id = w.id AND v.version = w.version
		WHERE w.enabled AND w.trigger_type = 'schedule' AND w.next_run_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("list restored schedules: %w", err)
	}
	m := Module{deps: Deps{Timezone: timezone}}
	var id int64
	var trigger Trigger
	var now time.Time
	var ids []int64
	var times []time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &trigger, &now}, func() error {
		next, err := m.nextScheduleTime(trigger, now)
		if err != nil {
			return fmt.Errorf("schedule restored workflow %d: %w", id, err)
		}
		if next == nil || !next.After(now) {
			return fmt.Errorf("restored workflow %d has no future schedule", id)
		}
		ids = append(ids, id)
		times = append(times, *next)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("read restored schedules: %w", err)
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE workflows w SET next_run_at = s.next_at
			FROM unnest($1::bigint[], $2::timestamptz[]) AS s(id, next_at) WHERE w.id = s.id`, ids, times); err != nil {
			return 0, fmt.Errorf("advance restored schedules: %w", err)
		}
	}
	return count, nil
}

// interruptRun ends a run as interrupted, in one transaction: steps that were running or
// waiting_approval become unknown when their type is notify or propose and failed otherwise, both
// with reason interrupted; pending steps are skipped with reason run_ended; the run gets status
// interrupted, reason interrupted, finished_at now. Pending requests filed by the run are
// withdrawn in that transaction. The orphan sweep must recheck ownership after locking.
// A driver interrupting its own run is still registered until this transaction ends.
func (m *Module) interruptRun(ctx context.Context, db interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, runID int64, orphanOnly bool) error {
	m.proposalMu.Lock()
	defer m.proposalMu.Unlock()
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 FOR UPDATE`, runID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock interrupted workflow run: %w", err)
		}
		if status != RunRunning || (orphanOnly && m.hasDriver(runID)) {
			return nil
		}
		if _, err := tx.Exec(ctx, interruptStepsSQL+` AND run_id = $1`, runID); err != nil {
			return fmt.Errorf("interrupt workflow steps: %w", err)
		}
		if _, err := tx.Exec(ctx, interruptRunsSQL+` WHERE id = $1`, runID); err != nil {
			return fmt.Errorf("interrupt workflow run: %w", err)
		}
		if err := m.withdraw(ctx, tx, runID, "workflow_run_interrupted"); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.interrupt", runTarget(runID), map[string]any{"reason_code": "interrupted"})
	})
}
