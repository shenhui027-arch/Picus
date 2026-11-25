package terminal

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/jobs"
)

const purgeLimit = 100 // sessions purged in one transaction

type purgeArgs struct{}

func (purgeArgs) Kind() string { return "terminal_purge" }

type purgeWorker struct{ m *Module }

func (w purgeWorker) Work(ctx context.Context, _ *jobs.Job[purgeArgs]) error { return w.m.purge(ctx) }

// purge deletes the recordings kept longer than the retention period. The session's row stays, as
// the record that it happened; each purge is audited in the transaction that makes it.
func (m *Module) purge(ctx context.Context) error {
	for {
		n, err := m.purgeBatch(ctx)
		if err != nil {
			return err
		}
		if n < purgeLimit {
			break
		}
	}
	if m.changes != nil {
		if err := m.changes.Purge(ctx, time.Now()); err != nil {
			return fmt.Errorf("purge change records: %w", err)
		}
	}
	return nil
}

func (m *Module) purgeBatch(ctx context.Context) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// Only recorded windows have anything to purge.
		rows, err := tx.Query(ctx, `SELECT `+sessionColumns+sessionFrom+`
			WHERE s.status = 'ended' AND s.recording_purged_at IS NULL AND s.ended_at < now() - make_interval(secs => $1)
			AND coalesce(w.recorded, TRUE) ORDER BY s.id LIMIT $2 FOR UPDATE OF s SKIP LOCKED`, m.opts.RecordingRetention.Seconds(), purgeLimit)
		if err != nil {
			return fmt.Errorf("list recordings to purge: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Session, error) { return scanSession(row) })
		if err != nil {
			return fmt.Errorf("list recordings to purge: %w", err)
		}
		for _, s := range list {
			if _, err := tx.Exec(ctx, `DELETE FROM terminal_recording_chunks WHERE session_id = $1`, s.ID); err != nil {
				return fmt.Errorf("delete recording: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE terminal_sessions SET recording_purged_at = now() WHERE id = $1`, s.ID); err != nil {
				return fmt.Errorf("mark recording purged: %w", err)
			}
			if err := auth.AuditDetailIn(ctx, tx, actorSystem, "terminal.recording.purge", target(s.ID),
				map[string]any{"device": s.DeviceName, "device_id": s.DeviceID, "username": s.Username, "recording_bytes": s.RecordingBytes}); err != nil {
				return err
			}
		}
		n = len(list)
		return nil
	})
	return n, err
}
