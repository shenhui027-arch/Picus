package investigate

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Brief is where the newest investigation of an incident stands.
type Brief struct{ Status, RootCause, NoFault string }

func (m *Module) Latest(ctx context.Context, incidentIDs []int64) (map[int64]Brief, error) {
	items := map[int64]Brief{}
	if len(incidentIDs) == 0 {
		return items, nil
	}
	rows, err := m.pool.Query(ctx, `SELECT DISTINCT ON (incident_id) incident_id, status, root_cause, no_fault
		FROM investigation_reports WHERE incident_id = ANY($1) ORDER BY incident_id, id DESC`, incidentIDs)
	if err != nil {
		return nil, fmt.Errorf("list latest investigations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var b Brief
		if err := rows.Scan(&id, &b.Status, &b.RootCause, &b.NoFault); err != nil {
			return nil, fmt.Errorf("list latest investigations: %w", err)
		}
		items[id] = b
	}
	return items, rows.Err()
}

type ReportMatch struct {
	ID, IncidentID int64
	Title          string
}

// SearchReports 检索有可读结论的事件调查，沿用事件详情中的报告可见范围。limit 为 0 时只统计总数。
func (m *Module) SearchReports(ctx context.Context, keyword string, limit int) ([]ReportMatch, int, error) {
	const where = ` FROM investigation_reports r JOIN incidents i ON i.id = r.incident_id
		WHERE r.status IN ('awaiting_review', 'confirmed', 'rejected', 'inconclusive')
		AND ($1::text = '' OR r.id::text = $1 OR strpos(lower(i.title), lower($1)) > 0
			OR strpos(lower(r.root_cause), lower($1)) > 0)`
	var total int
	if err := m.pool.QueryRow(ctx, `SELECT count(*)`+where, keyword).Scan(&total); err != nil || limit == 0 {
		return nil, total, err
	}
	rows, err := m.pool.Query(ctx, `SELECT r.id, i.id, i.title`+where+` ORDER BY r.id DESC LIMIT $2`, keyword, limit)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ReportMatch])
	return items, total, err
}
