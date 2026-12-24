// Package retention runs the database retention job.
package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/changerun"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

type args struct{}

func (args) Kind() string { return "data_retention" }

const (
	deleteBatchSize          = 500
	defaultMaxRowsPerTable   = 50_000
	defaultMaxIncidentsRun   = 5_000
	defaultBatchPause        = 50 * time.Millisecond
	topologyRemovalsMinDays  = 30
	enrollmentTokenGraceDays = 30
)

type worker struct {
	pool      *pgxpool.Pool
	log       *slog.Logger
	cfg       config.Retention
	incidents *incidents.Service
	changes   *changerun.Module
	agent     *agent.Engine

	maxRowsPerTable int64
	maxIncidentsRun int64
	batchPause      time.Duration
}

func Register(queue *jobs.Queue, pool *pgxpool.Pool, log *slog.Logger, cfg config.Retention, incidents *incidents.Service, changes *changerun.Module, agent *agent.Engine) {
	jobs.AddWorker[args](queue, worker{pool: pool, log: log, cfg: cfg, incidents: incidents, changes: changes, agent: agent})
	queue.AddPeriodic(time.Hour, args{})
}

func (w worker) Timeout() time.Duration { return 15 * time.Minute }

func (w worker) Work(ctx context.Context, _ *jobs.Job[args]) error {
	return w.purge(ctx, time.Now().UTC())
}

func (w worker) rowCap() int64 {
	if w.maxRowsPerTable > 0 {
		return w.maxRowsPerTable
	}
	return defaultMaxRowsPerTable
}

func (w worker) incidentCap() int64 {
	if w.maxIncidentsRun > 0 {
		return w.maxIncidentsRun
	}
	return defaultMaxIncidentsRun
}

func (w worker) pause(ctx context.Context) error {
	delay := w.batchPause
	if delay == 0 {
		delay = defaultBatchPause
	}
	if delay < 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (w worker) purge(ctx context.Context, now time.Time) error {
	removed := map[string]int64{
		"incidents": 0, "fault_group_log": 0, "investigation_reports": 0, "notify_deliveries": 0,
		"audit_log": 0, "topology_presence_changes": 0, "topology_removals": 0,
		"edge_enrollment_tokens": 0, "action_requests": 0, "local_alerts": 0, "managed_deliveries": 0,
	}
	var errs []error
	if w.cfg.IncidentsDays > 0 {
		if err := w.purgeIncidents(ctx, now.AddDate(0, 0, -w.cfg.IncidentsDays), removed); err != nil {
			errs = append(errs, fmt.Errorf("purge incidents: %w", err))
		}
	}
	count, err := w.changes.Purge(ctx, now, w.cfg.AuditDays > 0)
	removed["audit_log"] += count
	if err != nil {
		errs = append(errs, fmt.Errorf("purge change runs: %w", err))
	}
	topologyRemovalsDays := 0
	if w.cfg.TopologyChangesDays > 0 {
		topologyRemovalsDays = max(w.cfg.TopologyChangesDays, topologyRemovalsMinDays)
	}
	enrollmentTokensDays := 0
	if w.cfg.AuditDays > 0 {
		enrollmentTokensDays = min(w.cfg.AuditDays, enrollmentTokenGraceDays)
	}
	for _, rule := range []struct {
		table, age, filter string
		days               int
	}{
		{"notify_deliveries", "created_at", `AND d.status IN ('sent', 'failed', 'digested')
			AND (EXISTS (
				SELECT 1 FROM incident_alert_cycles c WHERE c.id = d.cycle_id AND c.status = 'resolved'
			) OR (d.cycle_id IS NULL AND NOT EXISTS (
				SELECT 1 FROM incidents i WHERE i.id = d.incident_id AND i.status IN ('firing', 'acknowledged')
			)))`, w.cfg.NotifyDeliveriesDays},
		{"audit_log", "at", "", w.cfg.AuditDays},
		{"topology_presence_changes", "at", "", w.cfg.TopologyChangesDays},
		{"topology_removals", "removed_at", "", topologyRemovalsDays},
		{"edge_enrollment_tokens", "expires_at", "", enrollmentTokensDays},
		{"action_requests", "finished_at", `AND d.finished_at IS NOT NULL
			AND d.source <> 'change_run'
			AND d.status IN ('succeeded', 'failed', 'unknown', 'rejected', 'expired', 'cancelled')
			AND NOT EXISTS (SELECT 1 FROM change_runs r WHERE r.group_request_id = d.id)
			AND NOT EXISTS (SELECT 1 FROM change_run_steps s WHERE s.request_id = d.id)
			AND (d.origin_kind <> 'workflow' OR NOT EXISTS (
				SELECT 1 FROM workflow_runs r WHERE r.id = d.origin_id AND r.status IN ('queued', 'running', 'waiting')
			))`, w.cfg.AuditDays},
		{"local_alerts", "ends_at", "AND d.done", w.cfg.LocalAlertsDays},
		// The last applied delivery is also the target's current version for display and deduplication.
		{"managed_deliveries", "finished_at", `AND d.status IN ('applied', 'failed', 'unknown', 'rejected', 'superseded', 'cancelled')
			AND (d.status <> 'applied' OR EXISTS (
				SELECT 1 FROM managed_deliveries newer WHERE newer.target_id = d.target_id AND newer.id > d.id AND newer.status = 'applied'
			))`, w.cfg.ManagedDeliveriesDays},
	} {
		if rule.days == 0 {
			continue
		}
		count, err := w.purgeRows(ctx, now.AddDate(0, 0, -rule.days), rule.table, rule.age, rule.filter)
		removed[rule.table] += count
		if err != nil {
			errs = append(errs, fmt.Errorf("purge %s: %w", rule.table, err))
		}
	}
	w.log.Info("data retention", "deleted", removed)
	return errors.Join(errs...)
}

func (w worker) purgeRows(ctx context.Context, cutoff time.Time, table, age, filter string) (int64, error) {
	capRows := w.rowCap()
	// The table, age column and filter are fixed by the rule list, never read from configuration.
	query := fmt.Sprintf(`DELETE FROM %[1]s WHERE id IN (
		SELECT d.id FROM %[1]s d WHERE d.%[2]s < $1 %[3]s
		ORDER BY d.%[2]s, d.id LIMIT $2 FOR UPDATE OF d SKIP LOCKED)`, table, age, filter)
	var count int64
	for count < capRows {
		batch := min(int64(deleteBatchSize), capRows-count)
		tag, err := w.pool.Exec(ctx, query, cutoff, batch)
		if err != nil {
			return count, err
		}
		count += tag.RowsAffected()
		if tag.RowsAffected() < batch || count >= capRows {
			return count, nil
		}
		if err := w.pause(ctx); err != nil {
			return count, err
		}
	}
	return count, nil
}

func (w worker) purgeIncidents(ctx context.Context, cutoff time.Time, removed map[string]int64) error {
	capIncidents := w.incidentCap()
	var total int64
	for total < capIncidents {
		var reports, deliveries int64
		count, logs, err := w.incidents.PurgeExpiredBatch(ctx, cutoff, func(tx pgx.Tx, ids, cycleIDs []int64) error {
			// Reports and notification deliveries have soft links to incidents. Delete them
			// in a follow-up transaction after fusionLock is released; recheck pages so a
			// report published concurrently is never cascade-deleted.
			rows, err := tx.Query(ctx, `DELETE FROM investigation_reports r
				WHERE r.incident_id = ANY($1)
				  AND NOT EXISTS (SELECT 1 FROM pages p WHERE p.report_id = r.id)
				RETURNING array_remove(array_append(earlier_runs, run_id), NULL)`, ids)
			if err != nil {
				return err
			}
			var runs []int64
			var reportRuns []int64
			reportTag, err := pgx.ForEachRow(rows, []any{&reportRuns}, func() error {
				runs = append(runs, reportRuns...)
				return nil
			})
			if err != nil {
				return err
			}
			reports = reportTag.RowsAffected()
			if err := w.agent.DeleteRuns(ctx, tx, runs); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `DELETE FROM notify_deliveries
				WHERE incident_id = ANY($1) OR cycle_id = ANY($2)`, ids, cycleIDs)
			deliveries = tag.RowsAffected()
			return err
		})
		if err != nil || count == 0 {
			return err
		}
		total += count
		removed["incidents"] += count
		removed["fault_group_log"] += logs
		removed["investigation_reports"] += reports
		removed["notify_deliveries"] += deliveries
		if total < capIncidents {
			if err := w.pause(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}
