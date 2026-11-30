package managed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// InvestigationChanges returns scoped operation metadata without command, configuration or output payloads.
func (m *Module) InvestigationChanges(ctx context.Context, names []string, start, end time.Time, limit int) ([]json.RawMessage, error) {
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', d.id, 'kind', t.kind, 'host', dev.name, 'requested_at', d.requested_at,
            'finished_at', d.finished_at, 'status', d.status, 'result', d.result_code)
        FROM managed_deliveries d JOIN managed_targets t ON t.id = d.target_id JOIN devices dev ON dev.id = t.device_id
        WHERE lower(dev.name) = ANY($1) AND d.requested_at <= $3
          AND COALESCE(d.finished_at, $3) >= $2 AND d.status IN ('running', 'applied', 'failed')
        ORDER BY d.requested_at DESC, d.id DESC LIMIT $4`, names, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}
