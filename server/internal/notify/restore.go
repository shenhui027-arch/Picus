package notify

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// QuarantineRestored retires the snapshot's delivery intents, including those
// that a periodic policy or email job could recreate without a notify_send job.
// Keep the delivery record: an external receiver may already have accepted it.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	var skipped bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint
		WHERE conrelid = 'public.notify_deliveries'::regclass
		AND conname = 'notify_deliveries_status_check'
		AND strpos(pg_get_constraintdef(oid), quote_literal('skipped'::text)) > 0)`).Scan(&skipped)
	if err != nil {
		return 0, err
	}
	status := "skipped"
	if !skipped {
		status = "failed" // old rollback targets do not support skipped
	}
	tag, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = $1, error_info = NULL,
		error = '数据库已回档，原投递结果未确认，请先核对接收端'
		WHERE status IN ('pending', 'retrying', 'held', 'muted')`, status)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE notify_email_threads SET pending_since = NULL
		WHERE pending_since IS NOT NULL`); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, "DELETE FROM jobs WHERE kind = $1", (sendArgs{}).Kind())
	return tag.RowsAffected(), err
}
