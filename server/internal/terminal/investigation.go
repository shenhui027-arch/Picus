package terminal

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// InvestigationChanges returns scoped operation metadata without command, configuration or output payloads.
func (m *Module) InvestigationChanges(ctx context.Context, names []string, start, end time.Time, limit int) ([]json.RawMessage, error) {
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', s.id, 'user', s.username, 'host', s.device_name,
            'started_at', s.started_at, 'ended_at', s.ended_at, 'status', s.status, 'change_id', w.change_id)
        FROM terminal_sessions s LEFT JOIN terminal_windows w USING (request_id)
        WHERE lower(s.device_name) = ANY($1) AND s.started_at <= $3 AND COALESCE(s.ended_at, $3) >= $2
        ORDER BY s.started_at DESC, s.id DESC LIMIT $4`, names, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}
