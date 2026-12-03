package workflows

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// RunsForIncident returns the runs triggered by an incident, oldest first, at most 100.
func (m *Module) RunsForIncident(ctx context.Context, incidentID int64) ([]Run, error) {
	return runsForIncident(ctx, m.pool, incidentID)
}

// RunsForIncidentIn lists the incident's runs inside the caller's transaction.
func (m *Module) RunsForIncidentIn(ctx context.Context, tx pgx.Tx, incidentID int64) ([]Run, error) {
	return runsForIncident(ctx, tx, incidentID)
}

func runsForIncident(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, incidentID int64) ([]Run, error) {
	rows, err := q.Query(ctx, `SELECT `+runColumns+` FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		WHERE r.trigger->'incident'->>'id' = $1 ORDER BY r.created_at, r.id LIMIT 100`, strconv.FormatInt(incidentID, 10))
	if err != nil {
		return nil, fmt.Errorf("list incident workflow runs: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Run, error) { return scanRun(row) })
	if err != nil {
		return nil, fmt.Errorf("list incident workflow runs: %w", err)
	}
	return items, nil
}
