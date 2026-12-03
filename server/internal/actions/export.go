package actions

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ForIncident returns the requests filed for an incident, oldest first, at most 100.
func (m *Module) ForIncident(ctx context.Context, incidentID int64) ([]Request, error) {
	return forIncident(ctx, m.pool, incidentID)
}

// ForIncidentIn lists the incident's requests inside the caller's transaction.
func (m *Module) ForIncidentIn(ctx context.Context, tx pgx.Tx, incidentID int64) ([]Request, error) {
	return forIncident(ctx, tx, incidentID)
}

func forIncident(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, incidentID int64) ([]Request, error) {
	rows, err := q.Query(ctx, `SELECT `+selectColumns(false)+` FROM action_requests WHERE incident_id = $1 ORDER BY created_at, id LIMIT 100`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list incident action requests: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row) })
	if err != nil {
		return nil, fmt.Errorf("list incident action requests: %w", err)
	}
	return items, nil
}

// RecentForIncident returns the latest requests filed for an incident, newest first, at most limit,
// without their output; terminal windows are left out.
func (m *Module) RecentForIncident(ctx context.Context, incidentID int64, limit int) ([]Request, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+selectColumns(false)+` FROM action_requests
		WHERE incident_id = $1 AND action <> $2 ORDER BY created_at DESC, id DESC LIMIT $3`, incidentID, ActionTerminal, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent incident action requests: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row) })
	if err != nil {
		return nil, fmt.Errorf("list recent incident action requests: %w", err)
	}
	return items, nil
}
