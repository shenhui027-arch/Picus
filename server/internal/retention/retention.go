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

type worker struct {
	pool      *pgxpool.Pool
	log       *slog.Logger
	cfg       config.Retention
	incidents *incidents.Service
	changes   *changerun.Module
	agent     *agent.Engine
}

func Register(queue *jobs.Queue, pool *pgxpool.Pool, log *slog.Logger, cfg config.Retention, incidents *incidents.Service, changes *changerun.Module, agent *agent.Engine) {
	jobs.AddWorker[args](queue, worker{pool, log, cfg, incidents, changes, agent})
	queue.AddPeriodic(time.Hour, args{})
}

func (w worker) Timeout() time.Duration { return 15 * time.Minute }

func (w worker) Work(ctx context.Context, _ *jobs.Job[args]) error {
	return w.purge(ctx, time.Now().UTC())
}

func (w worker) purge(ctx context.Context, now time.Time) error {
	removed := map[string]int64{
		"incidents": 0, "fault_group_log": 0, "investigation_reports": 0, "notify_deliveries": 0,
		"audit_log": 0, "topology_presence_changes": 0, "local_alerts": 0, "managed_deliveries": 0,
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
	const limit = 500
	// The table, age column and filter are fixed by the rule list, never read from configuration.
	query := fmt.Sprintf(`DELETE FROM %[1]s WHERE id IN (
		SELECT d.id FROM %[1]s d WHERE d.%[2]s < $1 %[3]s
		ORDER BY d.%[2]s, d.id LIMIT $2 FOR UPDATE OF d SKIP LOCKED)`, table, age, filter)
	var count int64
	for {
		tag, err := w.pool.Exec(ctx, query, cutoff, limit)
		if err != nil {
			return count, err
		}
		count += tag.RowsAffected()
		if tag.RowsAffected() < limit {
			return count, nil
		}
	}
}

func (w worker) purgeIncidents(ctx context.Context, cutoff time.Time, removed map[string]int64) error {
	for {
		var reports, deliveries int64
		count, logs, err := w.incidents.PurgeExpiredBatch(ctx, cutoff, func(tx pgx.Tx, ids []int64) error {
			// Reports and notification deliveries have soft links to incidents. Delete them
			// in the same transaction as the incidents, before the alert cycles disappear.
			// A surviving incident keeps its own reports even if their recorded group is gone.
			rows, err := tx.Query(ctx, `DELETE FROM investigation_reports
				WHERE incident_id = ANY($1)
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
			tag, err := tx.Exec(ctx, `DELETE FROM notify_deliveries WHERE incident_id = ANY($1) OR cycle_id IN (
				SELECT id FROM incident_alert_cycles WHERE incident_id = ANY($1))`, ids)
			deliveries = tag.RowsAffected()
			return err
		})
		if err != nil || count == 0 {
			return err
		}
		removed["incidents"] += count
		removed["fault_group_log"] += logs
		removed["investigation_reports"] += reports
		removed["notify_deliveries"] += deliveries
	}
}
