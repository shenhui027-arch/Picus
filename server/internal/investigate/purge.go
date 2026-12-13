package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/jobs"
)

// The process of a long investigation runs to thousands of steps and megabytes of tool output, and
// is read only while the incident is fresh. After the retention period it is deleted; the report
// stays whole: its text and the calls behind its evidence, candidates and similar incidents.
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
	rows, err := m.pool.Query(ctx, `SELECT id, run_id, earlier_runs, evidence, refutation_checks FROM investigation_reports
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
		Checks      []RefutationCheck
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return 0, fmt.Errorf("list investigations to purge: %w", err)
	}
	for _, r := range list {
		var keep []int64
		if r.RunID != nil {
			var evidence []Evidence
			if err := json.Unmarshal(r.Evidence, &evidence); err != nil {
				return 0, fmt.Errorf("read evidence of investigation %d: %w", r.ID, err)
			}
			var pagedEvidence []Evidence
			for _, e := range evidence {
				if e.StepID > 0 {
					keep = append(keep, e.StepID)
					if e.Tool == "read_result" {
						pagedEvidence = append(pagedEvidence, e)
					}
				}
			}
			if len(r.Checks) > 0 || len(pagedEvidence) > 0 {
				steps, err := m.runner.Steps(ctx, *r.RunID)
				if err != nil {
					return 0, err
				}
				byRef := make(map[string]agent.Step)
				for _, step := range steps {
					if step.RunID == *r.RunID && step.Citable() {
						byRef[step.Ref] = step
					}
				}
				for _, e := range pagedEvidence {
					step, ok := byRef[e.Ref]
					if !ok || step.ID != e.StepID || step.Name != e.Tool {
						continue
					}
					if path, ok := agent.EvidencePath(step, byRef); ok {
						keep = append(keep, path[1:]...)
					}
				}
				for _, c := range r.Checks {
					for _, ref := range c.Refs {
						if step, ok := byRef[ref]; ok {
							keep = append(keep, step.ID)
							if source, ok := origin(step, byRef); ok && source.ID != step.ID {
								keep = append(keep, source.ID)
							}
						}
					}
				}
			}
			for _, tool := range []string{candidatesTool, agenttools.SimilarIncidentsName} {
				steps, err := m.runner.FindSteps(ctx, *r.RunID, agent.StepQuery{Tool: tool, Limit: 1})
				if err != nil {
					return 0, err
				}
				for _, step := range steps.Items {
					keep = append(keep, step.ID)
				}
			}
		}
		// Earlier attempts are gone whole: nothing of the report points into them.
		for _, run := range r.EarlierRuns {
			if _, err := m.runner.PruneSteps(ctx, run, nil); err != nil {
				return 0, err
			}
		}
		if r.RunID != nil {
			if _, err := m.runner.PruneSteps(ctx, *r.RunID, keep); err != nil {
				return 0, err
			}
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
