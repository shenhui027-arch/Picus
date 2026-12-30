package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
)

// lockActor takes the user lock before any workflow lock, as revocation does.
func lockActor(ctx context.Context, tx pgx.Tx, user auth.User, role string) error {
	ok, err := user.CanDelegate(ctx, tx, role)
	if err != nil {
		return err
	}
	if !ok {
		return apiError(http.StatusForbidden, "on_behalf_restricted", "账号的委托权限已失效，请刷新后重试")
	}
	return nil
}

// DisableEnabledBy runs inside the transaction revoking the account's authority. A
// trigger cannot remain enabled on the strength of a confirmation by that account.
func DisableEnabledBy(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `UPDATE workflows SET enabled = false, next_run_at = NULL,
		updated_by = $2, updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
		WHERE id IN (SELECT id FROM workflows WHERE enabled AND
			(enabled_by_id = (SELECT id FROM users WHERE username=$1) OR (enabled_by_id IS NULL AND enabled_by=$1))
			ORDER BY id FOR UPDATE) RETURNING id, name, version`, username, actor)
	if err != nil {
		return fmt.Errorf("disable workflows of revoked enabler: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Workflow, error) {
		var w Workflow
		err := row.Scan(&w.ID, &w.Name, &w.Version)
		return w, err
	})
	if err != nil {
		return fmt.Errorf("disable workflows of revoked enabler: %w", err)
	}
	for _, w := range items {
		if err := auth.AuditDetailIn(ctx, tx, actor, "workflow.disable", workflowTarget(w.ID),
			map[string]any{"name": w.Name, "version": w.Version, "reason": "enabler_revoked"}); err != nil {
			return err
		}
	}
	return nil
}

// lockRunning serializes a step write or notification with cancellation and deletion.
func lockRunning(ctx context.Context, tx pgx.Tx, runID int64) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 FOR UPDATE`, runID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRunNotFound
	}
	if err != nil {
		return fmt.Errorf("lock workflow run: %w", err)
	}
	if status != RunRunning {
		return errRunNotFound
	}
	return nil
}

// withdraw ends only pending requests filed by this run. The system actor is part of the
// actions withdrawal contract; workflow state changes use workflowUser or the calling person.
func (m *Module) withdraw(ctx context.Context, tx pgx.Tx, runID int64, reason string) error {
	if m.deps.Withdraw == nil {
		return nil
	}
	return m.deps.Withdraw(ctx, tx, "system", actions.OriginWorkflow, runID, reason)
}

// cancelRequestedRun also checks the workflow in the URL. Acquire proposalMu before opening the
// transaction so an in-flight proposal can finish using the pool, then cancel the driver after commit.
func (m *Module) cancelRequestedRun(ctx context.Context, workflowID, runID int64, actor string) (Run, error) {
	m.proposalMu.Lock()
	defer m.proposalMu.Unlock()
	var result Run
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := getRun(ctx, tx, workflowID, runID); errors.Is(err, errRunNotFound) {
			return apiError(http.StatusConflict, "run_not_cancellable", "运行不存在或已经结束，不能取消")
		} else if err != nil {
			return err
		}
		if err := m.cancelRun(ctx, tx, runID, actor, "workflow_run_cancelled"); err != nil {
			return err
		}
		var err error
		result, err = getRun(ctx, tx, workflowID, runID)
		if err != nil {
			return err
		}
		// Cancelling a queued run can free a reservation before its job runs.
		return m.queueReady(ctx, tx)
	})
	if err == nil {
		m.cancelDriver(runID)
	}
	return result, err
}

// cancelRun locks and cancels an unfinished run, its steps, notifications and pending action
// requests in tx. The caller cancels its in-memory driver only after the transaction commits.
// The caller must hold proposalMu exclusively before beginning tx.
func (m *Module) cancelRun(ctx context.Context, tx pgx.Tx, runID int64, actor, reason string) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM workflow_runs WHERE id = $1 FOR UPDATE`, runID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != RunQueued && status != RunRunning && status != RunWaiting) {
		return apiError(http.StatusConflict, "run_not_cancellable", "运行不存在或已经结束，不能取消")
	}
	if err != nil {
		return fmt.Errorf("lock workflow run to cancel: %w", err)
	}
	if err := m.stopNotifications(ctx, tx, runID, "workflow_cancelled"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE workflow_run_steps SET
		status = CASE WHEN status = 'pending' THEN 'skipped' ELSE 'failed' END,
		reason_code = CASE WHEN status = 'pending' THEN 'run_ended' ELSE 'cancelled' END,
		reason_params = '{}', wait = NULL, finished_at = now()
		WHERE run_id = $1 AND status IN ('pending', 'running', 'waiting_approval')`, runID); err != nil {
		return fmt.Errorf("cancel workflow steps: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = 'cancelled', reason_code = 'cancelled',
		reason_params = '{}', finished_at = now() WHERE id = $1`, runID); err != nil {
		return fmt.Errorf("cancel workflow run: %w", err)
	}
	if status == RunQueued {
		if _, err := tx.Exec(ctx, `DELETE FROM jobs WHERE kind = $1 AND args->>'run_id' = $2`,
			advanceArgs{}.Kind(), fmt.Sprint(runID)); err != nil {
			return fmt.Errorf("cancel workflow advance: %w", err)
		}
	}
	if err := m.withdraw(ctx, tx, runID, reason); err != nil {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, actor, "workflow.run.cancel", runTarget(runID), map[string]any{"reason": reason})
}

// The run lock excludes concurrent enqueue and settlement. Keep each branch's
// receipt before cancellation or interruption clears the remaining waits.
func (m *Module) stopNotifications(ctx context.Context, tx pgx.Tx, runID int64, reason string) error {
	rows, err := tx.Query(ctx, `SELECT step_id, wait FROM workflow_run_steps
		WHERE run_id = $1 AND type = 'notify' AND status = 'running' AND wait->>'kind' = 'delivery'
		ORDER BY seq`, runID)
	if err != nil {
		return fmt.Errorf("read workflow notification waits: %w", err)
	}
	type branch struct {
		StepID string
		Wait   waitState
	}
	branches, err := pgx.CollectRows(rows, pgx.RowToStructByPos[branch])
	if err != nil {
		return fmt.Errorf("read workflow notification waits: %w", err)
	}
	if m.deps.Notifier == nil {
		if len(branches) > 0 {
			return errors.New("cannot stop workflow deliveries without notifier")
		}
		return nil
	}
	var ids []int64
	for _, b := range branches {
		ids = append(ids, b.Wait.Deliveries...)
	}
	// Explicit cancellation also stops manual retries of completed steps.
	// A lost driver owns only the deliveries it was still waiting for.
	owner := runID
	if reason == "workflow_run_interrupted" {
		if len(ids) == 0 {
			return nil
		}
		owner = 0
	}
	deliveries, err := m.deps.Notifier.Abandon(ctx, tx, owner, ids, reason)
	if err != nil {
		return fmt.Errorf("stop workflow deliveries: %w", err)
	}
	byID := indexDeliveries(deliveries)
	for _, b := range branches {
		o := deliveryOutcome(&b.Wait, byID, true)
		if err := saveLockedStep(ctx, tx, runID, b.StepID, o, nil, 0); err != nil {
			return err
		}
	}
	return nil
}

// Only recovery needs to look for runs left parked without a live wait. Restore
// their place in the backlog even if every repair tick finds all drivers busy.
func (m *Module) requeue(ctx context.Context) error {
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE workflow_runs SET status = 'queued' WHERE id IN (
			SELECT r.id FROM workflow_runs r WHERE r.status = 'waiting' AND NOT EXISTS (
				SELECT 1 FROM workflow_run_steps s WHERE s.run_id = r.id AND s.status IN ('running', 'waiting_approval'))
			ORDER BY r.id LIMIT $1 FOR UPDATE SKIP LOCKED) RETURNING id`, maxDriving)
		if err != nil {
			return fmt.Errorf("recover parked workflow runs: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.requeue", runTarget(id), nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return m.fillSlots(ctx)
}

// Admission can hold other workflow locks and still need more in the same
// trigger transaction. Never wait for the dispatcher while holding those locks.
// A contended admission remains queued for the next release or repair.
func (m *Module) queueReady(ctx context.Context, tx pgx.Tx) error {
	if len(m.slots) == cap(m.slots) {
		return nil
	}
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('workflow.dispatch', 0))`).Scan(&locked); err != nil {
		return fmt.Errorf("try workflow dispatch lock: %w", err)
	}
	if !locked {
		return nil
	}
	_, err := m.enqueueReady(ctx, tx)
	return err
}

// Concurrent releases serialize their capacity snapshots through commit. No
// driver mutex is held over SQL and no worker waits for a driver to finish.
func (m *Module) fillSlots(ctx context.Context) error {
	if len(m.slots) == cap(m.slots) {
		return nil
	}
	var added bool
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('workflow.dispatch', 0))`); err != nil {
			return fmt.Errorf("lock workflow dispatch: %w", err)
		}
		var err error
		added, err = m.enqueueReady(ctx, tx)
		return err
	})
	if err == nil && added {
		m.queue.Wake()
	}
	return err
}

// A queued run with a live job (including a lease or retry) already has a
// reservation. Count each ID only once across the handoff to a local driver.
// An old job for a cancelled, parked or finished run owns no capacity.
func (m *Module) enqueueReady(ctx context.Context, tx pgx.Tx) (bool, error) {
	m.mu.Lock()
	free := cap(m.slots) - len(m.slots)
	active := make([]int64, 0, len(m.drivers))
	for id := range m.drivers {
		active = append(active, id)
	}
	m.mu.Unlock()
	if free == 0 || m.ctx.Err() != nil {
		return false, nil
	}
	unfinished, err := m.queue.UnfinishedArgs(ctx, tx, advanceArgs{}.Kind())
	if err != nil {
		return false, err
	}
	reserved := make([]int64, 0, len(unfinished))
	for _, raw := range unfinished {
		var args advanceArgs
		if json.Unmarshal(raw, &args) == nil {
			reserved = append(reserved, args.RunID)
		}
	}
	rows, err := tx.Query(ctx, `SELECT id FROM workflow_runs WHERE status = 'queued'
		AND id <> ALL($1::bigint[]) AND id <> ALL($2::bigint[]) ORDER BY id
		LIMIT GREATEST(0, $3::int
			- (SELECT count(*) FROM workflow_runs WHERE status = 'running' AND id <> ALL($1::bigint[]))
			- (SELECT count(*) FROM workflow_runs WHERE status = 'queued' AND id = ANY($2::bigint[]) AND id <> ALL($1::bigint[])))
		FOR UPDATE SKIP LOCKED`, active, reserved, free)
	if err != nil {
		return false, fmt.Errorf("select ready workflow runs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if err := m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, nil); err != nil {
			return false, err
		}
	}
	return len(ids) > 0, nil
}
