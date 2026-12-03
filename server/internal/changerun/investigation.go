package changerun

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
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', r.id, 'skill', r.skill_name,
                'component', r.component, 'from_version', r.from_version, 'to_version', r.to_version,
                'started_at', r.created_at, 'finished_at', r.finished_at, 'status', r.status,
                'result', r.reason, 'step_count', (SELECT count(*) FROM change_run_steps WHERE run_id = r.id))
            || CASE WHEN steps.items IS NOT NULL THEN jsonb_build_object('steps', steps.items) ELSE '{}'::jsonb END,
            scope.matched
        FROM (VALUES (true), (false)) AS scope(matched)
        CROSS JOIN LATERAL (
            SELECT r.id, r.skill_name, r.component, r.from_version, r.to_version, r.created_at, r.finished_at, r.status, r.reason
            FROM change_runs r
            WHERE r.created_at <= $4 AND COALESCE(r.finished_at, $4) >= $3
              AND scope.matched = (($7 AND COALESCE(lower(r.component) = ANY($6), false))
                  OR CASE WHEN cardinality($1::bigint[]) > 0 THEN EXISTS (
                      SELECT 1 FROM change_run_steps s WHERE s.run_id = r.id AND s.device_id = ANY($1)
                  ) ELSE false END)
              AND (scope.matched OR (NOT $7 AND lower(r.component) = ANY($6)) OR EXISTS (
                  SELECT 1 FROM change_run_steps s WHERE s.run_id = r.id AND lower(s.device_name) = ANY($2)
              ))
            ORDER BY r.created_at DESC, r.id DESC LIMIT $5
        ) r
        LEFT JOIN LATERAL (
            SELECT jsonb_agg(s.item ORDER BY s.seq, s.attempt) AS items FROM (
                SELECT seq, attempt, jsonb_build_object('step', plan_step, 'direction', direction,
                    'attempt', attempt, 'host', device_name, 'device_id', device_id, 'phase', phase, 'action', action,
                    'status', status, 'reason', reason, 'started_at', dispatched_at, 'finished_at', finished_at) AS item
                FROM change_run_steps WHERE run_id = r.id
                  AND CASE WHEN NOT scope.matched THEN lower(device_name) = ANY($2)
                           WHEN cardinality($1) > 0 THEN device_id = ANY($1)
                           ELSE false END
                ORDER BY seq, attempt LIMIT 20
            ) s
        ) steps ON true
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0 OR ($7 AND cardinality($6::text[]) > 0)
                   ELSE cardinality($2::text[]) > 0 OR (NOT $7 AND cardinality($6) > 0) END
        ORDER BY r.created_at DESC, r.id DESC`, deviceIDs, hostNames, start, end, limit, componentNames, componentsResolved)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
}
