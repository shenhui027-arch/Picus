package investigate

import (
	"context"
	"fmt"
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
