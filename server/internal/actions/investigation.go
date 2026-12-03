package actions

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

type investigationChange = struct {
	Item    json.RawMessage
	Matched bool
}

// InvestigationChanges returns operation metadata, marking which targets the scope confirms.
func (m *Module) InvestigationChanges(ctx context.Context, deviceIDs []int64, hostNames, _ []string, _ bool, start, end time.Time, limit int) ([]investigationChange, error) {
	rows, err := m.pool.Query(ctx, `SELECT picked.item, scope.matched
        FROM (VALUES (true), (false)) AS scope(matched)
        CROSS JOIN LATERAL (
            SELECT id, started_at, jsonb_build_object('id', id, 'action', action, 'host', device_name,
                'device_id', device_id, 'source', source, 'started_at', started_at,
                'finished_at', finished_at, 'status', status, 'result', error_code) AS item
            FROM action_requests
            WHERE started_at <= $4 AND COALESCE(finished_at, $4) >= $3 AND action <> 'terminal.open'
              AND scope.matched = CASE WHEN cardinality($1::bigint[]) > 0 THEN device_id = ANY($1) ELSE false END
              AND (scope.matched OR lower(device_name) = ANY($2))
            ORDER BY started_at DESC, id DESC LIMIT $5
        ) picked
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0
                   ELSE cardinality($2::text[]) > 0 END
        ORDER BY picked.started_at DESC, picked.id DESC`, deviceIDs, hostNames, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
}
