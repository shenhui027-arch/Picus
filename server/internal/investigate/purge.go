package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/jobs"
)

// The process of a long investigation runs to thousands of steps and megabytes of tool output, and
// is read only while the incident is fresh. After the retention period it is deleted; the report
// stays whole: its text, and the calls its evidence and candidates point at.
const (
	defaultRetention = 90 * 24 * time.Hour
	purgeInterval    = time.Hour
	purgeLimit       = 20 // reports read at a time
)

type purgeArgs struct{}

func (purgeArgs) Kind() string { return "investigation_process_purge" }

type purgeWorker struct{ m *Module }

func (w purgeWorker) Work(ctx context.Context, _ *jobs.Job[purgeArgs]) error { return w.m.purge(ctx) }

func (m *Module) purge(ctx context.Context) error {
	for {
		n, err := m.purgeBatch(ctx)
		if err != nil || n < purgeLimit {
			return err
		}
	}
}

func (m *Module) purgeBatch(ctx context.Context) (int, error) {
	rows, err := m.pool.Query(ctx, `SELECT id, run_id, earlier_runs, evidence FROM investigation_reports
		WHERE process_purged_at IS NULL AND (run_id IS NOT NULL OR cardinality(earlier_runs) > 0) AND finished_at < now() - make_interval(secs => $1)
		ORDER BY id LIMIT $2`, m.retention.Seconds(), purgeLimit)
	if err != nil {
		return 0, fmt.Errorf("list investigations to purge: %w", err)
	}
	type due struct {
		ID          int64
		RunID       *int64
		EarlierRuns []int64
		Evidence    []byte
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return 0, fmt.Errorf("list investigations to purge: %w", err)
	}
	for _, r := range list {
		// Earlier attempts are gone whole: nothing of the report points into them.
		for _, run := range r.EarlierRuns {
			if _, err := m.runner.PruneSteps(ctx, run, nil); err != nil {
				return 0, err
			}
		}
		if r.RunID == nil {
			if err := m.markPurged(ctx, r.ID); err != nil {
				return 0, err
			}
			continue
		}
		var evidence []Evidence
		if err := json.Unmarshal(r.Evidence, &evidence); err != nil {
			return 0, fmt.Errorf("read evidence of investigation %d: %w", r.ID, err)
		}
		var keep []int64
		for _, e := range evidence {
			if e.StepID > 0 {
				keep = append(keep, e.StepID)
			}
		}
		// The candidates the report shows are read from the run's last successful candidates call.
		candidates, err := m.runner.FindSteps(ctx, *r.RunID, agent.StepQuery{Tool: candidatesTool, Limit: 1})
		if err != nil {
			return 0, err
		}
		for _, s := range candidates.Items {
			keep = append(keep, s.ID)
		}
		if _, err := m.runner.PruneSteps(ctx, *r.RunID, keep); err != nil {
			return 0, err
		}
		if err := m.markPurged(ctx, r.ID); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

func (m *Module) markPurged(ctx context.Context, id int64) error {
	if _, err := m.pool.Exec(ctx, `UPDATE investigation_reports SET process_purged_at = now() WHERE id = $1`, id); err != nil {
		return fmt.Errorf("mark investigation %d purged: %w", id, err)
	}
	return nil
}
