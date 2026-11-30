package actions

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// InvestigationChanges returns scoped operation metadata without command, configuration or output payloads.
func (m *Module) InvestigationChanges(ctx context.Context, names []string, start, end time.Time, limit int) ([]json.RawMessage, error) {
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', id, 'action', action, 'host', device_name, 'source', source,
            'started_at', started_at, 'finished_at', finished_at, 'status', status, 'result', error_code)
        FROM action_requests WHERE lower(device_name) = ANY($1) AND started_at <= $3
          AND COALESCE(finished_at, $3) >= $2 AND action <> 'terminal.open'
        ORDER BY started_at DESC, id DESC LIMIT $4`, names, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}
