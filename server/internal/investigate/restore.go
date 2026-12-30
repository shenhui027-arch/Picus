package investigate

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// QuarantineRestored runs in the restore transaction before workers start.
// Even a manually requested report would resume without further user input.
// Keep the run IDs, evidence and retries for review. Use only baseline columns.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	// The persistence worker can start an investigation without a queued job.
	// Retire only the skipped report for the still-open episode it watches.
	var count int64
	err := tx.QueryRow(ctx, `WITH interrupted AS (
		UPDATE investigation_reports SET status = 'failed', reason_code = 'interrupted',
			reason = '数据库已回档，调查中断，可重新分析', retry_at = NULL, finished_at = now()
		WHERE status IN ('queued', 'investigating') RETURNING id
	), deferred AS (
		UPDATE investigation_reports r
		SET reason_params = r.reason_params || '{"persist_checked":"restored"}'::jsonb
		FROM incidents i WHERE i.id = r.incident_id AND i.status IN ('firing', 'acknowledged')
			AND r.trigger = 'auto' AND r.status = 'skipped' AND r.reason_code = 'severity_off'
			AND NOT r.reason_params ? 'persist_checked'
			AND (r.reason_params->>'episode_started_at')::timestamptz = COALESCE(
				(SELECT started_at FROM incident_episodes WHERE incident_id = i.id ORDER BY id DESC LIMIT 1), i.started_at)
		RETURNING r.id
	), removed AS (
		DELETE FROM jobs WHERE kind IN ($1, $2)
	)
	SELECT (SELECT count(*) FROM interrupted) + (SELECT count(*) FROM deferred)`,
		(runArgs{}).Kind(), (groupNoteArgs{}).Kind()).Scan(&count)
	return count, err
}
