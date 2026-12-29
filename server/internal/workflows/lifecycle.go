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
		return err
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
	if err := m.cancelNotifications(ctx, tx, runID); err != nil {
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
	if err := m.withdraw(ctx, tx, runID, reason); err != nil {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, actor, "workflow.run.cancel", runTarget(runID), map[string]any{"reason": reason})
}

// The run lock excludes concurrent enqueue and settlement. Keep each branch's
// receipt before the general cancellation update clears the remaining waits.
func (m *Module) cancelNotifications(ctx context.Context, tx pgx.Tx, runID int64) error {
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
			return errors.New("cannot cancel workflow deliveries without notifier")
		}
		return nil
	}
	var ids []int64
	for _, b := range branches {
		ids = append(ids, b.Wait.Deliveries...)
	}
	// Include retries of previously failed steps even when no branch is waiting.
	deliveries, err := m.deps.Notifier.Abandon(ctx, tx, runID, ids, "workflow_cancelled")
	if err != nil {
		return fmt.Errorf("cancel workflow deliveries: %w", err)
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

// requeue repairs runs whose advance job finished while every driver slot was occupied, or whose
// job was lost. Waiting runs are eligible only when no step is still running or waiting approval.
func (m *Module) requeue(ctx context.Context) error {
	return m.requeueRuns(ctx, false)
}

// queueOldest passes a released driver slot to the oldest queued run, if any.
func (m *Module) queueOldest(ctx context.Context) error {
	return m.requeueRuns(ctx, true)
}

func (m *Module) requeueRuns(ctx context.Context, oldestOnly bool) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		query := `SELECT id FROM workflow_runs r WHERE status = 'queued'`
		if !oldestOnly {
			query += ` OR (status = 'waiting' AND NOT EXISTS (SELECT 1 FROM workflow_run_steps s
				WHERE s.run_id = r.id AND s.status IN ('running', 'waiting_approval')))`
		}
		query += ` ORDER BY id`
		if oldestOnly {
			query += ` LIMIT 1`
		}
		rows, err := tx.Query(ctx, query+` FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return fmt.Errorf("list workflow runs to requeue: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(ids) == 0 {
			return err
		}
		unfinished, err := m.queue.UnfinishedArgs(ctx, tx, advanceArgs{}.Kind())
		if err != nil {
			return err
		}
		queued := map[int64]bool{}
		for _, raw := range unfinished {
			var args advanceArgs
			if json.Unmarshal(raw, &args) == nil {
				queued[args.RunID] = true
			}
		}
		for _, id := range ids {
			if queued[id] {
				continue
			}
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
