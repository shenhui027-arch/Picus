package changerun

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// InvestigationChanges returns scoped operation metadata without command, configuration or output payloads.
func (m *Module) InvestigationChanges(ctx context.Context, names []string, start, end time.Time, limit int) ([]json.RawMessage, error) {
	rows, err := m.pool.Query(ctx, `SELECT jsonb_build_object('id', r.id, 'skill', r.skill_name, 'component', r.component,
            'from_version', r.from_version, 'to_version', r.to_version, 'started_at', r.created_at,
            'finished_at', r.finished_at, 'status', r.status, 'result', r.reason, 'steps', steps.items,
            'step_count', steps.total)
        FROM change_runs r
        LEFT JOIN LATERAL (
            SELECT COALESCE(jsonb_agg(s.item ORDER BY s.seq, s.attempt), '[]'::jsonb) AS items,
                COALESCE(max(s.total), 0) AS total FROM (
                SELECT seq, attempt, count(*) OVER () AS total, jsonb_build_object('step', plan_step, 'direction', direction,
                    'attempt', attempt, 'host', device_name, 'phase', phase, 'action', action,
                    'status', status, 'reason', reason, 'started_at', dispatched_at, 'finished_at', finished_at) AS item
                FROM change_run_steps WHERE run_id = r.id
                ORDER BY seq, attempt LIMIT 20
            ) s
        ) steps ON true
        WHERE r.created_at <= $3 AND COALESCE(r.finished_at, $3) >= $2
          AND (lower(r.component) = ANY($1) OR EXISTS (
              SELECT 1 FROM change_run_steps s WHERE s.run_id = r.id AND lower(s.device_name) = ANY($1)))
        ORDER BY r.created_at DESC, r.id DESC LIMIT $4`, names, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}
