package changes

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
func (m *Module) InvestigationChanges(ctx context.Context, deviceIDs []int64, hostNames, componentNames []string, componentsResolved bool, start, end time.Time, limit int) ([]investigationChange, error) {
	rows, err := m.pool.Query(ctx, `SELECT picked.item, scope.matched
        FROM (VALUES (true), (false)) AS scope(matched)
        CROSS JOIN LATERAL (
            SELECT c.id, c.created_at AS started_at, jsonb_build_object('id', c.id, 'title', c.title,
                'component', c.component, 'from_version', c.from_version, 'to_version', c.to_version,
                'started_at', c.created_at, 'finished_at', c.closed_at, 'status', c.status, 'result', c.outcome) AS item
            FROM change_records c
            WHERE c.created_at <= $4 AND COALESCE(c.closed_at, $4) >= $3
              AND scope.matched = (($7 AND COALESCE(lower(c.component) = ANY($6), false))
                  OR CASE WHEN cardinality($1::bigint[]) > 0 THEN EXISTS (
                      SELECT 1 FROM terminal_windows w WHERE w.change_id = c.id AND w.device_id = ANY($1)
                  ) OR EXISTS (
                      SELECT 1 FROM change_events e WHERE e.change_id = c.id AND e.device_id = ANY($1)
                  ) ELSE false END)
              AND (scope.matched OR (NOT $7 AND lower(c.component) = ANY($6)) OR EXISTS (
                  SELECT 1 FROM terminal_windows w WHERE w.change_id = c.id AND lower(w.device_name) = ANY($2)
              ))
            ORDER BY c.created_at DESC, c.id DESC LIMIT $5
        ) picked
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0 OR ($7 AND cardinality($6::text[]) > 0)
                   ELSE cardinality($2::text[]) > 0 OR (NOT $7 AND cardinality($6) > 0) END
        ORDER BY picked.started_at DESC, picked.id DESC`, deviceIDs, hostNames, start, end, limit, componentNames, componentsResolved)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
}
