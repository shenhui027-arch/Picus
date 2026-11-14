package workflows

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

func (m *Module) RecentRuns(ctx context.Context, since time.Time, limit int) ([]Run, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+runColumns+` FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		WHERE r.status NOT IN ('queued', 'skipped') AND COALESCE(r.started_at, r.created_at) >= $1
		ORDER BY COALESCE(r.started_at, r.created_at) DESC, r.id DESC LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent workflow runs: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Run, error) { return scanRun(row) })
	if err != nil {
		return nil, fmt.Errorf("list recent workflow runs: %w", err)
	}
	if items == nil {
		items = []Run{}
	}
	return items, nil
}
