package incidents

import (
	"context"
	"fmt"
	"time"
)

// Query narrows a search of incidents. Empty Statuses or Severities mean any. Assignee nil means
// anyone; a pointer to "" means unassigned. A non-zero Since keeps the incidents last seen firing at
// or after it.
type Query struct {
	Statuses   []string
	Severities []string
	Assignee   *string
	Since      time.Time
}

// ActiveList is the firing and acknowledged incidents: the first few, and totals over all of them.
type ActiveList struct {
	Items        []Incident
	Total        int
	BySeverity   map[string]int // "P1".."P4", only levels that occur
	FiringAlerts int            // sum of firing alerts over all active incidents
}

func (s *Service) Active(ctx context.Context, limit int) (ActiveList, error) {
	list := ActiveList{Items: []Incident{}, BySeverity: map[string]int{}}
	rows, err := s.pool.Query(ctx, `SELECT i.severity, count(DISTINCT i.id), count(a.incident_id)
		FROM incidents i LEFT JOIN incident_alerts a ON a.incident_id = i.id AND a.status = 'firing'
		WHERE i.status IN ('firing', 'acknowledged') GROUP BY i.severity`)
	if err != nil {
		return list, fmt.Errorf("count active incidents: %w", err)
	}
	for rows.Next() {
		var severity string
		var count, firing int
		if err := rows.Scan(&severity, &count, &firing); err != nil {
			rows.Close()
			return list, fmt.Errorf("count active incidents: %w", err)
		}
		list.BySeverity[severity] = count
		list.Total += count
		list.FiringAlerts += firing
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return list, fmt.Errorf("count active incidents: %w", err)
	}
	rows, err = s.pool.Query(ctx, `SELECT `+incidentColumns+` FROM incidents i
		WHERE i.status IN ('firing', 'acknowledged')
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

// Search returns the matching incidents, most severe first and then the newest, at most limit of
// them, and how many match in all.
func (s *Service) Search(ctx context.Context, q Query, limit int) (items []Incident, total int, err error) {
	const where = ` FROM incidents i
		WHERE (COALESCE(cardinality($1::text[]), 0) = 0 OR i.status = ANY($1))
		AND (COALESCE(cardinality($2::text[]), 0) = 0 OR i.severity = ANY($2))
		AND ($3::text IS NULL OR i.assignee = $3)
		AND ($4::timestamptz IS NULL OR i.last_seen_at >= $4)`
	var since *time.Time
	if !q.Since.IsZero() {
		since = &q.Since
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+where, q.Statuses, q.Severities, q.Assignee, since).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count matching incidents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+incidentColumns+where+`
		ORDER BY i.severity, i.started_at DESC, i.id DESC LIMIT $5`, q.Statuses, q.Severities, q.Assignee, since, limit)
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
