package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Query narrows a search of incidents. Empty Statuses or Severities mean any. Assignee nil means
// anyone; a pointer to "" means unassigned. A non-zero Since keeps the incidents last seen firing at
// or after it.
type Query struct {
	Statuses   []string
	Severities []string
	Assignee   *string
	Since      time.Time
	Keyword    string
}

// ActiveList is the firing and acknowledged incidents: the first few, and totals over all of them.
type ActiveList struct {
	Items      []Incident
	Total      int
	BySeverity map[string]int // "P1".."P4", only levels that occur
}

const ongoingIncident = `i.status IN ('firing', 'acknowledged')`

const activeIncidentRows = ` FROM incidents i WHERE ` + ongoingIncident

const activeGroupMembers = ` FROM fault_group_members m JOIN incidents i ON i.id = m.incident_id
	WHERE ` + ongoingIncident

// Each group that matches the default incident list has one representative on the homepage:
// its most severe active member, or the newest one at that severity.
const activeGroupRows = ` FROM incidents i JOIN (
	SELECT DISTINCT ON (m.group_id) i.id` + activeGroupMembers + `
	ORDER BY m.group_id, i.severity, i.started_at DESC, i.id DESC
) representative ON representative.id = i.id`

func (s *Service) Active(ctx context.Context, limit int) (ActiveList, error) {
	return activeIncidents(ctx, s.pool, limit, incidentColumns, activeIncidentRows)
}

func (s *Service) ActiveGroupCount(ctx context.Context) (int, error) {
	var total int
	err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT m.group_id)`+activeGroupMembers).Scan(&total)
	return total, err
}

func activeIncidents(ctx context.Context, q db, limit int, columns, from string) (ActiveList, error) {
	list := ActiveList{Items: []Incident{}, BySeverity: map[string]int{}}
	rows, err := q.Query(ctx, `SELECT i.severity, count(*)`+from+` GROUP BY i.severity`)
	if err != nil {
		return list, fmt.Errorf("count active incidents: %w", err)
	}
	for rows.Next() {
		var severity string
		var count int
		if err := rows.Scan(&severity, &count); err != nil {
			rows.Close()
			return list, fmt.Errorf("count active incidents: %w", err)
		}
		list.BySeverity[severity] = count
		list.Total += count
	}
	rows.Close()
	if err := rows.Err(); err != nil || limit == 0 {
		return list, err
	}
	rows, err = q.Query(ctx, `SELECT `+columns+from+`
		ORDER BY i.severity, i.started_at DESC, i.id DESC LIMIT $1`, limit)
	if err != nil {
		return list, fmt.Errorf("list active incidents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		inc, err := scanIncident(rows)
		if err != nil {
			return list, err
		}
		list.Items = append(list.Items, inc)
	}
	return list, rows.Err()
}

// Overview 是首页同一快照下的进行中故障组（每组一个活跃事件）和触发中告警周期。
type Overview struct {
	ActiveList
	Alerts, Unmerged []Incident
	AlertTotal       int
}

func (s *Service) Overview(ctx context.Context, incidentLimit, alertLimit int) (Overview, error) {
	// 周期可以独立于指纹明细存在。事件行也按周期计数，且不受告警列表上限影响。
	const columns = incidentColumnsBeforeFiringCount + `(SELECT count(*) FROM incident_alert_cycles c
		WHERE c.incident_id = i.id AND ` + firingCycle + `)` + incidentColumnsAfterFiringCount
	var out Overview
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out.ActiveList, err = activeIncidents(ctx, tx, incidentLimit, columns, activeGroupRows)
		if err != nil {
			return err
		}
		out.Alerts, out.AlertTotal, err = activeAlerts(ctx, tx, nil, alertLimit, 0, firingCycle)
		if err != nil {
			return err
		}
		out.Unmerged, _, err = activeAlerts(ctx, tx, nil, alertLimit, 0, firingCycle+` AND NOT (`+ongoingIncident+`
			AND EXISTS (SELECT 1 FROM fault_group_members m WHERE m.incident_id = i.id))`)
		for i := range out.Alerts {
			out.Alerts[i].FiringCount = 1
		}
		for i := range out.Unmerged {
			out.Unmerged[i].FiringCount = 1
		}
		return err
	})
	return out, err
}

// Search returns the matching incidents, most severe first and then the newest, at most limit of
// them, and how many match in all.
func (s *Service) Search(ctx context.Context, q Query, limit int) (items []Incident, total int, err error) {
	const where = ` FROM incidents i
		WHERE (COALESCE(cardinality($1::text[]), 0) = 0 OR i.status = ANY($1))
		AND (COALESCE(cardinality($2::text[]), 0) = 0 OR i.severity = ANY($2))
		AND ($3::text IS NULL OR i.assignee = $3)
		AND ($4::timestamptz IS NULL OR i.last_seen_at >= $4)
		AND ($5::text = '' OR i.id::text = $5 OR strpos(lower(i.title), lower($5)) > 0
			OR strpos(lower(i.service), lower($5)) > 0 OR strpos(lower(i.object), lower($5)) > 0)`
	var since *time.Time
	if !q.Since.IsZero() {
		since = &q.Since
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+where, q.Statuses, q.Severities, q.Assignee, since, q.Keyword).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count matching incidents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+incidentColumns+where+`
		ORDER BY i.severity, i.started_at DESC, i.id DESC LIMIT $6`, q.Statuses, q.Severities, q.Assignee, since, q.Keyword, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list matching incidents: %w", err)
	}
	defer rows.Close()
	items = []Incident{}
	for rows.Next() {
		inc, err := scanIncident(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, inc)
	}
	return items, total, rows.Err()
}
