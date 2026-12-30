// Package retention runs the database retention job.
package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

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
	orphans := map[string]int64{}
	if w.cfg.IncidentsDays > 0 {
		cutoff := now.AddDate(0, 0, -w.cfg.IncidentsDays)
		if err := w.purgeIncidents(ctx, cutoff, removed); err != nil {
			errs = append(errs, fmt.Errorf("purge incidents: %w", err))
		} else {
			n, err := w.purgeOrphanReports(ctx, cutoff, w.rowCap()-removed["investigation_reports"])
			orphans["investigation_reports"] = n
			removed["investigation_reports"] += n
			if err != nil {
				errs = append(errs, fmt.Errorf("purge orphan reports: %w", err))
			}
		}
	}
	if days := w.cfg.NotifyDeliveriesDays; days > 0 {
		// A previous version could lose the cycle IDs between commits. A missing
		// cycle alone is not enough to retire a delivery with a surviving owner.
		n, err := w.purgeRows(ctx, now.AddDate(0, 0, -days), "notify_deliveries", "created_at",
			`AND d.cycle_id IS NOT NULL AND `+terminalDelivery+` AND `+detachedDelivery+` AND `+idleDelivery+`
			AND NOT EXISTS (SELECT 1 FROM incident_retention_pending b
				WHERE d.incident_id = ANY(b.incident_ids) OR d.cycle_id = ANY(b.cycle_ids))`,
			w.rowCap()-removed["notify_deliveries"])
		orphans["notify_deliveries"] = n
		removed["notify_deliveries"] += n
		if err != nil {
			errs = append(errs, fmt.Errorf("purge orphan deliveries: %w", err))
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
		{"notify_deliveries", "created_at", `AND ` + terminalDelivery + ` AND ` + idleDelivery + `
			AND (EXISTS (
				SELECT 1 FROM incident_alert_cycles c WHERE c.id = d.cycle_id AND c.status = 'resolved'
			) OR (d.cycle_id IS NULL AND NOT EXISTS (
				SELECT 1 FROM incidents i WHERE i.id = d.incident_id AND i.status IN ('firing', 'acknowledged')
			)))`, w.cfg.NotifyDeliveriesDays},
		{"audit_log", "at", "", w.cfg.AuditDays},
		{"topology_presence_changes", "at", "", w.cfg.TopologyChangesDays},
		{"topology_removals", "removed_at", "", topologyRemovalsDays},
		{"edge_enrollment_tokens", "expires_at", "", enrollmentTokensDays},
		// Report results and postmortem dispositions are read live. Check owners
		// and all frozen page versions before LIMIT so they never consume a batch.
		{"action_requests", "finished_at", `AND d.finished_at IS NOT NULL
			AND d.source <> 'change_run'
			AND d.status IN ('succeeded', 'failed', 'unknown', 'rejected', 'expired', 'cancelled')
			AND NOT EXISTS (SELECT 1 FROM change_runs r WHERE r.group_request_id = d.id)
			AND NOT EXISTS (SELECT 1 FROM change_run_steps s WHERE s.request_id = d.id)
			AND NOT EXISTS (SELECT 1 FROM postmortems p WHERE p.incident_id = d.incident_id)
			AND NOT EXISTS (SELECT 1 FROM incidents i WHERE i.id = d.incident_id AND i.status IN ('firing', 'acknowledged'))
			AND (d.origin_kind <> 'investigation' OR NOT EXISTS (
				SELECT 1 FROM investigation_reports r WHERE r.id = d.origin_id
			))
			AND NOT EXISTS (SELECT 1 FROM page_versions v WHERE page_approval_ids(v.resolved) @> jsonb_build_array(d.id))
			AND (d.origin_kind <> 'workflow' OR NOT EXISTS (
				SELECT 1 FROM workflow_runs r WHERE r.id = d.origin_id AND r.status IN ('queued', 'running', 'waiting')
			))`, w.cfg.AuditDays},
		{"local_alerts", "ends_at", "AND d.done", w.cfg.LocalAlertsDays},
		// The last applied delivery is also the target's current version for display and deduplication.
		{"managed_deliveries", "finished_at", `AND d.status IN ('applied', 'failed', 'unknown', 'rejected', 'superseded', 'cancelled')
			AND NOT EXISTS (SELECT 1 FROM page_versions v WHERE page_approval_ids(v.resolved) @> jsonb_build_array(d.approval_id))
			AND (d.status <> 'applied' OR EXISTS (
				SELECT 1 FROM managed_deliveries newer WHERE newer.target_id = d.target_id AND newer.id > d.id AND newer.status = 'applied'
			))`, w.cfg.ManagedDeliveriesDays},
	} {
		if rule.days == 0 {
			continue
		}
		remaining := w.rowCap()
		if rule.table == "notify_deliveries" {
			remaining -= removed[rule.table]
		}
		count, err := w.purgeRows(ctx, now.AddDate(0, 0, -rule.days), rule.table, rule.age, rule.filter, remaining)
		removed[rule.table] += count
		if err != nil {
			errs = append(errs, fmt.Errorf("purge %s: %w", rule.table, err))
		}
	}
	w.log.Info("data retention", "deleted", removed, "orphans_deleted", orphans)
	return errors.Join(errs...)
}

func (w worker) purgeRows(ctx context.Context, cutoff time.Time, table, age, filter string, capRows int64) (int64, error) {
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
