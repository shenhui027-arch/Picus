package workflows

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// fireSchedules starts a run for every enabled schedule workflow that is due (next_run_at <= now,
// FOR UPDATE SKIP LOCKED, at most maxDueWorkflows), with dedupe key "schedule:<next_run_at in
// RFC 3339>", and moves next_run_at to now + interval — also when the run was skipped or deduplicated.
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
			restricted, err := delegateRestricted(ctx, tx, w.enabledByID)
			if err != nil {
				return err
			}
			if restricted {
				m.log.Warn("skip workflow schedule for restricted delegate", "workflow", id, "on_behalf_of", w.EnabledBy)
			} else {
				_, _, err = m.createRun(ctx, tx, newRun{workflow: w, def: *w.Definition, trigger: triggerPayload{Type: TriggerSchedule},
					dedupeKey: "schedule:" + w.NextRunAt.UTC().Format(time.RFC3339), onBehalfOf: w.EnabledBy, onBehalfOfID: w.enabledByID})
				if err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE workflows SET next_run_at = now() + make_interval(mins => $2) WHERE id = $1`,
				id, w.Trigger.IntervalMinutes); err != nil {
				return fmt.Errorf("schedule next workflow run: %w", err)
			}
			if err := auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.schedule", workflowTarget(id),
				map[string]any{"interval_minutes": w.Trigger.IntervalMinutes}); err != nil {
				return err
			}
		}
		return nil
	})
}

// settleWaiting looks at every parked run. For each, in one transaction that locks the run row and
// rechecks it is still "waiting", every step with a wait is checked (settle); when at least one
// ended, the run moves to "queued" in the same transaction as its advance job.
func (m *Module) settleWaiting(ctx context.Context) error {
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
		err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			var status string
			err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 FOR UPDATE`, id).Scan(&status)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("lock waiting workflow run: %w", err)
			}
			if status != RunWaiting && status != RunQueued {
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
				settled, err := m.settle(ctx, tx, id, step)
				if err != nil {
					return err
				}
				changed = changed || settled
			}
			if !changed {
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
		if err != nil {
			m.log.Error("settle workflow run", "run", id, "error", err)
			problems = append(problems, fmt.Errorf("settle workflow run %d: %w", id, err))
		}
	}
	return errors.Join(problems...)
}

// settle checks one waiting step. changed is false when it still waits.
//
//	sleep:    until has passed -> succeeded, output {"seconds"} kept.
//	approval: read the request. A pending request withdrawn at the step deadline fails the step
//	          with approval_timeout. Otherwise, settle from the request's current status. approved / running
//	          -> status running (changed only if it was waiting_approval). succeeded -> succeeded;
//	          failed -> failed action_failed; unknown -> unknown action_unknown; rejected / expired /
//	          cancelled -> failed with that reason. Output in every case: {"request_id", "status",
//	          "decided_by", "decision_note", "exit_code", "error_text"}. Raw action output is only
//	          available through action request details with operator permissions.
//	          A request that is gone: failed internal.
//	delivery: all sent -> succeeded; all ended and any failed -> failed delivery_failed; not all
//	          ended and the deadline passed -> unknown delivery_unknown. Output: {"deliveries":
//	          [{"id", "channel", "status", "error"}]}.
func (m *Module) settle(ctx context.Context, tx pgx.Tx, runID int64, s RunStep) (changed bool, err error) {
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
		req, err := m.deps.Actions.Request(callCtx, s.wait.RequestID)
		timedOut := false
		if err == nil && req.Status == actions.StatusPending && expired {
			var withdrawErr error
			timedOut, withdrawErr = m.deps.WithdrawOne(callCtx, tx, "system", actions.OriginWorkflow, runID, req.ID, "workflow_step_timeout")
			if withdrawErr != nil {
				return false, withdrawErr
			}
			if timedOut {
				req.Status, req.DecidedBy = actions.StatusCancelled, "system"
			} else {
				req, err = m.deps.Actions.Request(callCtx, s.wait.RequestID)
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
		deliveries, err := m.deps.Notifier.Deliveries(callCtx, s.wait.Deliveries)
		if err != nil {
			return false, fmt.Errorf("read workflow deliveries: %w", err)
		}
		if deliveries == nil {
			deliveries = []notify.DeliveryState{}
		}
		o.output = map[string]any{"deliveries": deliveries}
		byID := map[int64]notify.DeliveryState{}
		for _, delivery := range deliveries {
			byID[delivery.ID] = delivery
		}
		var unfinished []int64
		anyFailed := false
		for _, id := range s.wait.Deliveries {
			delivery, exists := byID[id]
			if !exists || (delivery.Status != "sent" && delivery.Status != "failed") {
				unfinished = append(unfinished, id)
			}
			anyFailed = anyFailed || delivery.Status == "failed"
		}
		allEnded := len(s.wait.Deliveries) > 0 && len(unfinished) == 0
		switch {
		case allEnded && anyFailed:
			o.status, o.reasonCode, o.wait = StepFailed, "delivery_failed", nil
		case allEnded:
			o.status, o.wait = StepSucceeded, nil
		case expired:
			if err := m.deps.Notifier.Abandon(callCtx, tx, unfinished, "step_timeout"); err != nil {
				return false, err
			}
			o.status, o.reasonCode, o.wait = StepUnknown, "delivery_unknown", nil
		}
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
		if err := saveStep(ctx, tx, runID, s.StepID, o, nil, 0); err != nil {
			return false, err
		}
	}
	return changed, nil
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

func (m *Module) interruptOrphans(ctx context.Context) error {
	readCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	// Keep drivers registered while reading the snapshot so a parked run cannot look orphaned.
	m.mu.Lock()
	rows, err := m.pool.Query(readCtx, `SELECT id FROM workflow_runs WHERE status = 'running' ORDER BY id`)
	if err != nil {
		m.mu.Unlock()
		cancel()
		return fmt.Errorf("list running workflow runs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	ids = slices.DeleteFunc(ids, func(id int64) bool { return m.drivers[id] != nil })
	m.mu.Unlock()
	cancel()
	if err != nil {
		return fmt.Errorf("list running workflow runs: %w", err)
	}
	var problems []error
	for _, id := range ids {
		if err := m.interruptRun(ctx, m.pool, id); err != nil {
			problems = append(problems, fmt.Errorf("interrupt workflow run %d: %w", id, err))
		}
	}
	return errors.Join(problems...)
}

// interruptRun ends a run as interrupted, in one transaction: steps that were running or
// waiting_approval become unknown when their type is notify or propose and failed otherwise, both
// with reason interrupted; pending steps are skipped with reason run_ended; the run gets status
// interrupted, reason interrupted, finished_at now. Pending requests filed by the run are
// withdrawn in that transaction. It does nothing to a run that is not "running".
func (m *Module) interruptRun(ctx context.Context, db interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, runID int64) error {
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
		if status != RunRunning {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE workflow_run_steps SET
			status = CASE WHEN status = 'pending' THEN 'skipped' WHEN type IN ('notify', 'propose') THEN 'unknown' ELSE 'failed' END,
			reason_code = CASE WHEN status = 'pending' THEN 'run_ended' ELSE 'interrupted' END, reason_params = '{}',
			wait = NULL, finished_at = now()
			WHERE run_id = $1 AND status IN ('pending', 'running', 'waiting_approval')`, runID); err != nil {
			return fmt.Errorf("interrupt workflow steps: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = 'interrupted', reason_code = 'interrupted',
			reason_params = '{}', finished_at = now() WHERE id = $1`, runID); err != nil {
			return fmt.Errorf("interrupt workflow run: %w", err)
		}
		if err := m.withdraw(ctx, tx, runID, "workflow_run_interrupted"); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.interrupt", runTarget(runID), map[string]any{"reason_code": "interrupted"})
	})
}
