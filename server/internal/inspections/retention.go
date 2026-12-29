package inspections

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// Every completed run publishes a page that cites itself. Its own projection expires
// with the run, but a retained version, report selection, subscription or delivery needs
// that evidence to remain readable. Incident IDs are soft links and can be stale.
const unreferencedRun = `
	NOT EXISTS (
		SELECT FROM inspection_results res JOIN incidents i ON i.id = res.incident_id
		WHERE res.run_id = r.id AND res.incident_id IS NOT NULL
	)
	AND NOT EXISTS (
		SELECT FROM page_versions v JOIN pages p ON p.id = v.page_id
		WHERE jsonb_path_query_array((v.resolved->'sources')::jsonb, '$[*] ? (@.source_type == "inspection_run").source_id')
			@> jsonb_build_array(r.id)
		  AND p.inspection_run_id IS DISTINCT FROM r.id
	)
	AND NOT EXISTS (
		SELECT FROM pages p WHERE p.inspection_run_id = r.id AND (
			EXISTS (SELECT FROM page_subscriptions s WHERE s.page_id = p.id)
			OR EXISTS (SELECT FROM notify_deliveries d WHERE d.event = 'page_published' AND d.page_id = p.id)
			OR EXISTS (
				SELECT FROM page_versions v JOIN assistant_messages m
				  ON m.page_context @? '$.selections[*].ref.report'
				 AND jsonb_path_query_array(m.page_context, '$.selections[*].ref.report')
					@> jsonb_build_array(jsonb_build_object('id', v.page_id, 'version', v.version))
				WHERE v.page_id = p.id
			)
		)
	)`

func purgeExpired(ctx context.Context, tx pgx.Tx) error {
	// Most ticks have no work. Probe the two cutoff indexes before any reference joins.
	var due bool
	if err := tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT FROM inspection_runs WHERE finished_at < now() - make_interval(days => $1))
		OR EXISTS (SELECT FROM inspection_tasks WHERE archived_at < now() - make_interval(days => $1))`,
		retainFinishedRuns).Scan(&due); err != nil {
		return fmt.Errorf("check expired inspections: %w", err)
	}
	if !due {
		return nil
	}
	// Filter before LIMIT so protected records cannot permanently crowd out the next batch.
	rows, err := tx.Query(ctx, `SELECT r.id FROM inspection_runs r
		WHERE r.finished_at < now() - make_interval(days => $1) AND r.status IN ('done', 'failed')
		  AND `+unreferencedRun+`
		ORDER BY r.finished_at, r.id LIMIT $2 FOR UPDATE OF r SKIP LOCKED`, retainFinishedRuns, deleteBatch)
	if err != nil {
		return fmt.Errorf("lock expired inspection runs: %w", err)
	}
	runs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(runs) > 0 {
		// Subscriptions and fixed-version selections lock the page. Incident conversion and
		// source resolution lock the run. Recheck both on a fresh snapshot to catch racing commits.
		rows, err = tx.Query(ctx, `SELECT inspection_run_id FROM pages
			WHERE inspection_run_id = ANY($1) FOR UPDATE SKIP LOCKED`, runs)
		if err != nil {
			return fmt.Errorf("lock expired inspection pages: %w", err)
		}
		lockedPages, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `DELETE FROM inspection_runs r WHERE r.id = ANY($1)
			AND (r.id = ANY($2) OR NOT EXISTS (SELECT FROM pages WHERE inspection_run_id = r.id))
			AND `+unreferencedRun+` RETURNING r.id`, runs, lockedPages)
		if err != nil {
			return fmt.Errorf("purge expired inspection runs: %w", err)
		}
		runs, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
	}
	// Never rely on the task's cascade: even one queued, active or retained run pins it.
	rows, err = tx.Query(ctx, `WITH expired AS (
		SELECT t.id FROM inspection_tasks t WHERE t.archived_at < now() - make_interval(days => $1)
			AND NOT EXISTS (SELECT FROM inspection_runs r WHERE r.task_id = t.id)
		ORDER BY t.archived_at, t.id LIMIT $2 FOR UPDATE OF t SKIP LOCKED
	) DELETE FROM inspection_tasks t USING expired e WHERE t.id = e.id RETURNING t.id`, retainFinishedRuns, deleteBatch)
	if err != nil {
		return fmt.Errorf("purge archived inspection tasks: %w", err)
	}
	tasks, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(runs)+len(tasks) == 0 {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, "system", "inspection.purge", "inspections",
		map[string]any{"retention_days": retainFinishedRuns, "run_ids": runs, "task_ids": tasks})
}
