package terminal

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
            SELECT s.id, s.started_at, jsonb_build_object('id', s.id, 'user', s.username, 'host', s.device_name,
                'device_id', s.device_id, 'started_at', s.started_at, 'ended_at', s.ended_at,
                'status', s.status, 'change_id', w.change_id) AS item
            FROM terminal_sessions s LEFT JOIN terminal_windows w USING (request_id)
            WHERE s.started_at <= $4 AND COALESCE(s.ended_at, $4) >= $3
              AND scope.matched = CASE WHEN cardinality($1::bigint[]) > 0 THEN s.device_id = ANY($1) ELSE false END
              AND (scope.matched OR lower(s.device_name) = ANY($2))
            ORDER BY s.started_at DESC, s.id DESC LIMIT $5
        ) picked
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0
                   ELSE cardinality($2::text[]) > 0 END
        ORDER BY picked.started_at DESC, picked.id DESC`, deviceIDs, hostNames, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
}
