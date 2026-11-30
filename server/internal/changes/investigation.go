package changes

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// InvestigationChanges returns scoped operation metadata without command, configuration or output payloads.
func (m *Module) InvestigationChanges(ctx context.Context, names []string, start, end time.Time, limit int) ([]json.RawMessage, error) {
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', c.id, 'title', c.title, 'component', c.component,
            'from_version', c.from_version, 'to_version', c.to_version, 'started_at', c.created_at,
            'finished_at', c.closed_at, 'status', c.status, 'result', c.outcome)
        FROM change_records c
        WHERE c.created_at <= $3 AND COALESCE(c.closed_at, $3) >= $2
          AND (lower(c.component) = ANY($1) OR EXISTS (
              SELECT 1 FROM terminal_windows w WHERE w.change_id = c.id AND lower(w.device_name) = ANY($1)))
        ORDER BY c.created_at DESC, c.id DESC LIMIT $4`, names, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}
