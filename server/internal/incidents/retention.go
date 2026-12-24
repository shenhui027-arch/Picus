package incidents

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const retentionBatchSize = 100

const expiredIncident = `
	i.status IN ('closed', 'resolved')
	AND GREATEST(i.last_seen_at, i.resolved_at, i.closed_at) < $1
	AND NOT EXISTS (SELECT 1 FROM incident_timeline WHERE incident_id = i.id AND at >= $1)
	AND NOT EXISTS (SELECT 1 FROM postmortems WHERE incident_id = i.id)
	AND NOT EXISTS (
		SELECT 1 FROM investigation_reports r JOIN pages p ON p.report_id = r.id
		WHERE r.incident_id = i.id
	)
	AND NOT EXISTS (SELECT 1 FROM investigation_reports WHERE incident_id = i.id AND status IN ('queued', 'investigating'))`

// PurgeExpiredBatch removes one batch of expired incidents and fault group records under
// fusionLock, then runs related in a separate transaction after fusionLock is released so
// deleting historical reports, agent runs, and notification deliveries cannot block live ingestion.
func (s *Service) PurgeExpiredBatch(ctx context.Context, cutoff time.Time, related func(pgx.Tx, []int64, []int64) error) (removed, logsRemoved int64, err error) {
	f := s.fuser(ctx)
	var ids, cycleIDs []int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Follow the grouping lock, but skip busy incident rows: ingestion can hold one
		// while waiting to fuse. Reopening or changing membership cannot race the checks.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT i.id FROM incidents i WHERE `+expiredIncident+`
			AND NOT EXISTS (
				SELECT 1 FROM (
					SELECT group_id FROM fault_group_members WHERE incident_id = i.id OR related_to = i.id
					UNION ALL SELECT id FROM fault_groups WHERE primary_incident_id = i.id
					UNION ALL SELECT group_id FROM fault_group_log WHERE incident_id = i.id
					UNION ALL SELECT group_id FROM investigation_reports WHERE incident_id = i.id AND group_id <> 0
				) refs WHERE EXISTS (
					SELECT 1 FROM fault_group_members m JOIN incidents member ON member.id = m.incident_id
					WHERE m.group_id = refs.group_id AND member.status IN ('firing', 'acknowledged')
				) OR EXISTS (
					SELECT 1 FROM investigation_reports r
					WHERE r.group_id = refs.group_id AND r.group_id <> 0 AND r.status IN ('queued', 'investigating')
				)
			)
			ORDER BY GREATEST(i.last_seen_at, i.resolved_at, i.closed_at), i.id
			LIMIT $2 FOR UPDATE OF i SKIP LOCKED`, cutoff, retentionBatchSize)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(ids) == 0 {
			return err
		}
		// A new page holds a foreign key lock on its report. Skip busy reports so
		// a publication cannot block ingestion while we hold the fusion lock.
		rows, err = tx.Query(ctx, `SELECT id FROM investigation_reports WHERE incident_id = ANY($1)
			ORDER BY id FOR UPDATE SKIP LOCKED`, ids)
		if err != nil {
			return err
		}
		reports, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		// Activity or a user asset can commit just before we get a row lock.
		// Recheck with a fresh snapshot and only delete incidents whose reports we locked.
		rows, err = tx.Query(ctx, `SELECT i.id FROM incidents i WHERE i.id = ANY($2) AND `+expiredIncident+`
			AND NOT EXISTS (SELECT 1 FROM investigation_reports r
				WHERE r.incident_id = i.id AND r.id <> ALL(COALESCE($3::bigint[], '{}')))`, cutoff, ids, reports)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(ids) == 0 {
			return err
		}
		// Snapshot cycle IDs before cascading DELETE on incidents removes incident_alert_cycles.
		rows, err = tx.Query(ctx, `SELECT id FROM incident_alert_cycles WHERE incident_id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		cycleIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT DISTINCT group_id FROM fault_group_members WHERE incident_id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		groups, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT g.id FROM fault_groups g WHERE g.id = ANY($1) AND NOT EXISTS (
			SELECT 1 FROM fault_group_members m WHERE m.group_id = g.id AND m.incident_id <> ALL($2))`, groups, ids)
		if err != nil {
			return err
		}
		emptyGroups, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		logs, err := tx.Exec(ctx, `DELETE FROM fault_group_log WHERE incident_id = ANY($1) OR group_id = ANY($2)`, ids, emptyGroups)
		if err != nil {
			return err
		}
		// Foreign keys remove the incident's children and detach references kept as history.
		tag, err := tx.Exec(ctx, `DELETE FROM incidents WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM fault_groups WHERE id = ANY($1)`, emptyGroups); err != nil {
			return err
		}
		if len(emptyGroups) != len(groups) {
			rows, err := tx.Query(ctx, `SELECT id FROM fault_groups WHERE id = ANY($1)`, groups)
			if err != nil {
				return err
			}
			remaining, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			for _, id := range remaining {
				if err := s.refreshPrimary(ctx, tx, f, id); err != nil {
					return err
				}
			}
		}
		removed, logsRemoved = tag.RowsAffected(), logs.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	if len(ids) > 0 && related != nil {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return related(tx, ids, cycleIDs)
		}); err != nil {
			return removed, logsRemoved, err
		}
	}
	return removed, logsRemoved, nil
}
