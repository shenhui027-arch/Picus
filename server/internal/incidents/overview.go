package incidents

import (
	"context"
	"fmt"
)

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
