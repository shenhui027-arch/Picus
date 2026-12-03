package managed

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
            SELECT d.id, d.requested_at AS started_at, jsonb_build_object('id', d.id, 'kind', t.kind,
                'host', dev.name, 'device_id', t.device_id, 'requested_at', d.requested_at,
                'finished_at', d.finished_at, 'status', d.status, 'result', d.result_code) AS item
            FROM managed_deliveries d JOIN managed_targets t ON t.id = d.target_id JOIN devices dev ON dev.id = t.device_id
            WHERE d.requested_at <= $4 AND COALESCE(d.finished_at, $4) >= $3 AND d.status IN ('running', 'applied', 'failed', 'unknown')
              AND scope.matched = CASE WHEN cardinality($1::bigint[]) > 0 THEN t.device_id = ANY($1) ELSE false END
              AND (scope.matched OR lower(dev.name) = ANY($2))
            ORDER BY d.requested_at DESC, d.id DESC LIMIT $5
        ) picked
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0
                   ELSE cardinality($2::text[]) > 0 END
        ORDER BY picked.started_at DESC, picked.id DESC`, deviceIDs, hostNames, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
}
