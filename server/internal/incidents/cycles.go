package incidents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// activeCycle locks the unfinished cycle while the caller holds its incident's lock.
func activeCycle(ctx context.Context, tx pgx.Tx, incidentID int64) (id int64, due bool, err error) {
	err = tx.QueryRow(ctx, `SELECT id, COALESCE(resolve_after <= statement_timestamp(), false)
		FROM incident_alert_cycles WHERE incident_id = $1 AND status <> 'resolved' FOR UPDATE`, incidentID).
		Scan(&id, &due)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read active alert cycle: %w", err)
	}
	return id, due, nil
}

// recordCycleTriggers applies only newly accepted firings, after the incident has been grouped.
func (s *Service) recordCycleTriggers(ctx context.Context, tx pgx.Tx, incidentID int64, before Incident, count int, quiet bool, changes []Change) ([]Change, error) {
	id, due, err := activeCycle(ctx, tx, incidentID)
	if err != nil {
		return nil, err
	}
	if due {
		change, err := settleCycle(ctx, tx, id, before)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
		id = 0
	}
	if id != 0 {
		_, err := tx.Exec(ctx, `UPDATE incident_alert_cycles
			SET status = 'firing', trigger_count = trigger_count + $2, last_triggered_at = statement_timestamp(),
			    resolve_after = NULL, quiet = false, manual_resolve_while_firing = false WHERE id = $1`, id, count)
		if err != nil {
			return nil, fmt.Errorf("count alert cycle triggers: %w", err)
		}
		inc, err := CardIncident(ctx, tx, incidentID, id)
		if err != nil {
			return nil, err
		}
		return append(changes, Change{Kind: ChangeCycleTriggered, Incident: inc, Cycle: inc.Activity, Quiet: quiet,
			Escalated: before.ID == inc.ID && inc.Severity < before.Severity}), nil
	}

	if err := tx.QueryRow(ctx, `INSERT INTO incident_alert_cycles
		(incident_id, status, trigger_count, opened_at, last_triggered_at)
		VALUES ($1, 'firing', $2, statement_timestamp(), statement_timestamp()) RETURNING id`, incidentID, count).Scan(&id); err != nil {
		return nil, fmt.Errorf("open alert cycle: %w", err)
	}
	inc, err := CardIncident(ctx, tx, incidentID, id)
	if err != nil {
		return nil, err
	}
	// The opening snapshot represents the first firing, even if a webhook carried several.
	inc.Activity.TriggerCount = 1
	return append(changes, Change{Kind: ChangeCycleOpened, Incident: inc, Cycle: inc.Activity, Quiet: quiet}), nil
}

func (s *Service) startCycleResolution(ctx context.Context, tx pgx.Tx, incidentID int64, quiet, manualResolveWhileFiring bool) error {
	_, err := tx.Exec(ctx, `UPDATE incident_alert_cycles
		SET status = 'resolving', resolve_after = statement_timestamp() + make_interval(secs => $2), quiet = $3,
		    manual_resolve_while_firing = $4
		WHERE incident_id = $1 AND status <> 'resolved'`, incidentID, s.cfg.Notifications.ResolveStabilityWindow.Seconds(), quiet, manualResolveWhileFiring)
	if err != nil {
		return fmt.Errorf("start alert cycle resolution: %w", err)
	}
	return nil
}

func closeCycle(ctx context.Context, tx pgx.Tx, incidentID int64) error {
	_, err := tx.Exec(ctx, `UPDATE incident_alert_cycles SET status = 'resolved', resolved_at = now(), resolve_after = NULL
		WHERE incident_id = $1 AND status <> 'resolved'`, incidentID)
	if err != nil {
		return fmt.Errorf("close alert cycle: %w", err)
	}
	return nil
}

func settleCycle(ctx context.Context, tx pgx.Tx, id int64, inc Incident) (Change, error) {
	var cycle AlertCycle
	var quiet bool
	// When a new trigger settles the old cycle, inc is the snapshot from before that trigger.
	err := tx.QueryRow(ctx, `UPDATE incident_alert_cycles
		SET status = 'resolved', resolved_at = resolve_after,
		    manual_resolve_while_firing = manual_resolve_while_firing AND $2
		WHERE id = $1
		RETURNING id, status, trigger_count, opened_at, last_triggered_at, resolve_after, resolved_at, quiet, manual_resolve_while_firing`, id, inc.FiringCount > 0).
		Scan(&cycle.ID, &cycle.Status, &cycle.TriggerCount, &cycle.OpenedAt, &cycle.LastTriggeredAt,
			&cycle.ResolveAfter, &cycle.ResolvedAt, &quiet, &cycle.ManualResolveWhileFiring)
	if err != nil {
		return Change{}, fmt.Errorf("settle alert cycle: %w", err)
	}
	return Change{Kind: ChangeCycleSettled, Incident: inc, Cycle: &cycle, Quiet: quiet}, nil
}

// SettleCycles finishes due cycles and queues their notifications in the same transaction.
func (s *Service) SettleCycles(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, incident_id FROM incident_alert_cycles
			WHERE status = 'resolving' AND resolve_after <= statement_timestamp()
			ORDER BY id FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return fmt.Errorf("lock due alert cycles: %w", err)
		}
		due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ ID, IncidentID int64 }])
		if err != nil {
			return fmt.Errorf("read due alert cycles: %w", err)
		}
		for _, item := range due {
			// Writers lock incidents before cycles. Read the incident without taking its lock.
			inc, err := getIncident(ctx, tx, item.IncidentID)
			if err != nil {
				return err
			}
			change, err := settleCycle(ctx, tx, item.ID, inc)
			if err != nil {
				return err
			}
			if err := s.emit(ctx, tx, []Change{change}); err != nil {
				return err
			}
		}
		return nil
	})
}

const cycleIncidentJSON = `to_jsonb(i) || jsonb_build_object(
	'firing_count', (SELECT count(*) FROM incident_alerts a WHERE a.incident_id = i.id AND a.status = 'firing'),
	'suppressed', ` + fullySuppressed + `, 'silenced_by', ` + silenceIDs + `,
	'group_id', COALESCE(m.group_id, 0), 'activity', to_jsonb(c), 'related_fault', to_jsonb(fault))`

const cycleIncidentJoins = ` JOIN incidents i ON i.id = c.incident_id
	LEFT JOIN fault_group_members m ON m.incident_id = i.id
	LEFT JOIN LATERAL (
		SELECT g.id AS group_id, p.title, r.id AS report_id, r.incident_id AS report_incident_id
		FROM fault_groups g
		JOIN incidents p ON p.id = g.primary_incident_id
		JOIN investigation_reports r ON r.group_id = g.id OR (r.group_id = 0 AND EXISTS (
			SELECT 1 FROM fault_group_members fm WHERE fm.group_id = g.id AND fm.incident_id = r.incident_id))
		WHERE g.id = m.group_id AND r.status IN ('awaiting_review', 'confirmed', 'rejected', 'inconclusive')
		ORDER BY (r.group_id = g.id) DESC, r.id DESC LIMIT 1
	) fault ON true`

const firingCycle = `c.status = 'firing'`

// CardIncident reads the specified cycle, including ones that have already ended.
func CardIncident(ctx context.Context, q db, incidentID, cycleID int64) (Incident, error) {
	var inc Incident
	err := q.QueryRow(ctx, `SELECT `+cycleIncidentJSON+` FROM incident_alert_cycles c`+cycleIncidentJoins+`
		WHERE c.incident_id = $1 AND c.id = $2`, incidentID, cycleID).Scan(&inc)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, errNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("read alert cycle incident: %w", err)
	}
	inc.RunbookURL, err = Runbook(ctx, q, incidentID)
	if err != nil {
		return Incident{}, fmt.Errorf("read runbook: %w", err)
	}
	return inc, nil
}

// ActiveAlerts lists unfinished cycles and their incidents, newest trigger first.
func (s *Service) ActiveAlerts(ctx context.Context, severities []string, limit, offset int) ([]Incident, int, error) {
	return activeAlerts(ctx, s.pool, severities, limit, offset, `c.status <> 'resolved'`)
}

func activeAlerts(ctx context.Context, q db, severities []string, limit, offset int, condition string) ([]Incident, int, error) {
	var items []Incident
	var total int
	err := q.QueryRow(ctx, `WITH active AS (
		SELECT c.id, c.last_triggered_at FROM incident_alert_cycles c
		JOIN incidents i ON i.id = c.incident_id
		WHERE `+condition+` AND ($1::text[] IS NULL OR i.severity = ANY($1))
	), page AS (
		SELECT id, last_triggered_at FROM active ORDER BY last_triggered_at DESC, id DESC LIMIT $2 OFFSET $3
	)
	SELECT (SELECT count(*) FROM active),
		COALESCE(jsonb_agg(`+cycleIncidentJSON+` ORDER BY page.last_triggered_at DESC, page.id DESC), '[]'::jsonb)
	FROM page JOIN incident_alert_cycles c ON c.id = page.id`+cycleIncidentJoins, severities, limit, offset).Scan(&total, &items)
	if err != nil {
		return nil, 0, fmt.Errorf("list active alerts: %w", err)
	}
	return items, total, nil
}
