package incidents

import (
	"context"
	"time"
)

// PolicyAlert is one generation of an alert, or one legacy incident without
// alert records. Only confirmed resolution times are exposed as EndsAt.
type PolicyAlert struct {
	Alertname     string
	Severity      string
	Service       string
	Labels        map[string]string
	FiredAt       time.Time
	EndsAt        *time.Time
	activeThrough time.Time
	inactiveBy    *time.Time
}

// ActiveAt reports whether the alert was firing and whether that is known.
// A confirmed end closes [fired_at, ends_at). Supersession or reconciliation
// only says the alert was inactive by then. Absence of an end is not infinity.
func (a PolicyAlert) ActiveAt(at time.Time) (active, known bool) {
	if at.Before(a.FiredAt) {
		return false, true
	}
	if a.EndsAt != nil {
		return at.Before(*a.EndsAt), true
	}
	if a.inactiveBy != nil && !at.Before(*a.inactiveBy) {
		return false, true
	}
	if at.Equal(a.FiredAt) || !at.After(a.activeThrough) {
		return true, true
	}
	return false, false
}

// PolicyHistory visits the latest limit targets in [start, end] and, if
// requested, possible inhibition sources including those spanning start.
// The oldest evidence is visited first. The bool identifies a target.
// A read error invalidates all visited rows and the returned target count.
func (s *Service) PolicyHistory(ctx context.Context, start, end time.Time, limit int, includeSources bool, visit func(PolicyAlert, bool)) (int, error) {
	rows, err := s.pool.Query(ctx, `
		WITH history AS (
		SELECT i.id, a.fingerprint,
		       CASE WHEN a.incident_id IS NULL THEN i.severity ELSE COALESCE(a.labels->>'severity','') END AS severity,
		       COALESCE(NULLIF(a.labels->>'alertname', ''), NULLIF(i.rule, ''), i.title) AS alertname,
		       COALESCE(NULLIF(a.labels->>'service', ''), i.service) AS service,
		       COALESCE(a.labels, i.labels) AS labels,
		       COALESCE(g.starts_at, a.starts_at, i.started_at) AS fired_at,
		       CASE WHEN a.incident_id IS NULL THEN i.resolved_at
		            WHEN (g.resolved_received_at IS NOT NULL OR g.ends_at IS DISTINCT FROM g.reconciled_at)
		                 AND g.ends_at IS DISTINCT FROM g.resolved_received_at
		            THEN g.ends_at END AS ends_at,
		       COALESCE(g.superseded_at, g.reconciled_at,
		                CASE WHEN g.ends_at = g.resolved_received_at THEN g.ends_at
		                     WHEN g.starts_at IS NULL THEN a.reconciled_at END) AS inactive_by,
		       CASE WHEN (a.status = 'firing' AND COALESCE(g.starts_at, a.starts_at) = a.starts_at)
		                  OR (a.incident_id IS NULL AND i.status IN ('firing', 'acknowledged'))
		            THEN $4::timestamptz END AS active_through,
		       $1::timestamptz AS cutoff
		  FROM incidents i
		  LEFT JOIN incident_alerts a ON a.incident_id = i.id
		  LEFT JOIN incident_alert_generations g ON g.incident_id = a.incident_id AND g.fingerprint = a.fingerprint
		), ranked AS (
		    SELECT *, row_number() OVER (ORDER BY fired_at DESC, id DESC, fingerprint) AS rn,
		           count(*) FILTER (WHERE fired_at >= cutoff) OVER () AS target_total
		      FROM history
		     WHERE fired_at <= $4 AND (fired_at >= cutoff OR ($3 AND COALESCE(ends_at, inactive_by, active_through) > cutoff))
		)
		SELECT alertname, severity, service, labels, fired_at, ends_at, inactive_by, active_through,
		       fired_at >= cutoff AND rn <= $2 AS is_target, target_total
		  FROM ranked WHERE $3 OR rn <= $2 ORDER BY rn DESC`, start, limit, includeSources, end)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var total int
	for rows.Next() {
		var a PolicyAlert
		var activeThrough *time.Time
		var target bool
		if err := rows.Scan(&a.Alertname, &a.Severity, &a.Service, &a.Labels, &a.FiredAt, &a.EndsAt, &a.inactiveBy, &activeThrough, &target, &total); err != nil {
			return 0, err
		}
		if activeThrough != nil {
			a.activeThrough = *activeThrough
		}
		visit(a, target)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return total, nil
}
