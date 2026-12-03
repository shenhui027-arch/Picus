package changerun

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// QuarantineRestored blocks dispatch from restored approvals and retains the ledger IDs of writes in flight.
// During rollback the new binary runs this against the old schema. Keep it compatible with v0.1.1 and later.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int, error) {
	var supported bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.change_run_steps') IS NOT NULL`).Scan(&supported); err != nil || !supported {
		return 0, err // A rollback can restore a schema from before change runs.
	}
	rows, err := tx.Query(ctx, `WITH affected AS (
		UPDATE change_run_steps s
		SET status = CASE WHEN s.status = 'dispatched' THEN $1::text ELSE $2::text END,
		    reason = CASE WHEN s.status = 'dispatched' THEN $3::text ELSE $4::text END,
		    finished_at = COALESCE(s.finished_at, now())
		FROM change_runs r WHERE r.id = s.run_id AND s.phase = 'change' AND s.action <> ''
		AND (s.status = 'dispatched' OR (s.status = 'approved' AND r.status IN ('running','rolling_back')))
		RETURNING s.id, s.run_id, s.status
	), removed AS (
		DELETE FROM jobs j WHERE
		(j.kind = $5 AND j.args->>'step_id' IN (SELECT id::text FROM affected)) OR
		(j.kind IN ($6, $7) AND j.args->>'run_id' IN (SELECT run_id::text FROM affected))
	)
	SELECT a.run_id, r.scope_key, r.status, bool_or(a.status = $1)
	FROM affected a JOIN change_runs r ON r.id = a.run_id
	GROUP BY a.run_id, r.scope_key, r.status ORDER BY a.run_id`,
		StepUnknown, StepCancelled, ReasonNoAnswer, ReasonApprovalCancelled,
		(dispatchArgs{}).Kind(), (advanceArgs{}).Kind(), (precheckArgs{}).Kind())
	if err != nil {
		return 0, err
	}
	type affectedRun struct {
		ID         int64
		ScopeKey   string
		Status     string
		Dispatched bool
	}
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[affectedRun])
	if err != nil {
		return 0, err
	}
	for _, run := range runs {
		// Approved steps have no Edge operation ID yet in the snapshot. Resuming a cancelled step
		// requires a fresh precheck and approval; dispatched steps can use the normal ledger review.
		status, reason := RunPaused, ReasonApprovalCancelled
		if run.Dispatched {
			status, reason = RunUnknown, ReasonNoAnswer
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return 0, err
			}
			if run.Status == RunCancelled {
				reason = ReasonApprovalCancelled
			}
		}
		if err := setRunStatus(ctx, tx, run.ID, status, reason, "system", false); err != nil {
			return 0, err
		}
	}
	return len(runs), nil
}
