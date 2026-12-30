package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RestoreMarker identifies a durable hold, never a runnable queue item. Empty
// args are reserved for an already confirmed installer database swap.
const RestoreMarker = "kind = 'database_restore_pending' AND run_at = 'infinity'"

var ErrRestoreHeld = errors.New("数据库回档尚未确认，已阻止启动。请用 --prepare-restore=库名 核对本次恢复编号")

// RecordRestoreBoundary leaves one non-runnable, non-personal watermark in
// the same schema as the pending marker. This works before migrations on a
// rollback target too. Audit retention cannot reactivate old approvals.
func RecordRestoreBoundary(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	if _, err := tx.Exec(ctx, "DELETE FROM public.jobs WHERE kind='database_restore_boundary'"); err != nil {
		return time.Time{}, err
	}
	var at time.Time
	err := tx.QueryRow(ctx, `INSERT INTO public.jobs (kind, args, max_attempts, run_at)
		VALUES ('database_restore_boundary', '{}', 1, 'infinity') RETURNING created_at`).Scan(&at)
	return at, err
}

func LastRestore(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (*time.Time, error) {
	var at *time.Time
	err := db.QueryRow(ctx, `SELECT max(created_at) FROM public.jobs
		WHERE kind='database_restore_boundary' AND run_at='infinity'`).Scan(&at)
	return at, err
}
