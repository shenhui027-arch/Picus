package postmortem

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var errNotFound = errors.New("postmortem not found")

// querier is what a pool and a transaction have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const columns = `id, incident_id, status, version, summary, services, timeline, root_cause, lessons, action_items, ai_fields,
	created_by_name, created_at, updated_by_name, updated_at, confirmed_by_name, confirmed_at`

func scan(row pgx.Row) (Postmortem, error) {
	var p Postmortem
	err := row.Scan(&p.ID, &p.IncidentID, &p.Status, &p.Version, &p.Summary, &p.Services, &p.Timeline, &p.RootCause, &p.Lessons, &p.ActionItems, &p.AIFields,
		&p.CreatedByName, &p.CreatedAt, &p.UpdatedByName, &p.UpdatedAt, &p.ConfirmedByName, &p.ConfirmedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errNotFound
	}
	if err != nil {
		return p, fmt.Errorf("scan postmortem: %w", err)
	}
	if p.Services == nil {
		p.Services = []string{}
	}
	if p.Timeline == nil {
		p.Timeline = []TimelineItem{}
	}
	if p.ActionItems == nil {
		p.ActionItems = []ActionItem{}
	}
	if p.AIFields == nil {
		p.AIFields = []string{}
	}
	return p, nil
}

func get(ctx context.Context, db querier, id int64) (Postmortem, error) {
	return scan(db.QueryRow(ctx, `SELECT `+columns+` FROM postmortems WHERE id = $1`, id))
}

func getByIncident(ctx context.Context, db querier, incidentID int64) (Postmortem, error) {
	return scan(db.QueryRow(ctx, `SELECT `+columns+` FROM postmortems WHERE incident_id = $1`, incidentID))
}

// lock reads the postmortem and holds its row until the transaction ends.
func lock(ctx context.Context, tx pgx.Tx, id int64) (Postmortem, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM postmortems WHERE id = $1 FOR UPDATE`, id))
}

func insert(ctx context.Context, tx pgx.Tx, incidentID int64, services []string, timeline []TimelineItem, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`INSERT INTO postmortems (incident_id, services, timeline, created_by_name, updated_by_name)
		 VALUES ($1, $2, $3, $4, $4) RETURNING `+columns, incidentID, services, timeline, by))
}

func update(ctx context.Context, tx pgx.Tx, id int64, e Editable, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`UPDATE postmortems SET summary = $2, services = $3, timeline = $4, root_cause = $5, lessons = $6,
		        action_items = $7, ai_fields = $8, updated_by_name = $9, updated_at = now(), version = version + 1
		  WHERE id = $1 RETURNING `+columns,
		id, e.Summary, e.Services, e.Timeline, e.RootCause, e.Lessons, e.ActionItems, e.AIFields, by))
}

// confirm marks the postmortem confirmed; what is in it is now someone's own.
func confirm(ctx context.Context, tx pgx.Tx, id int64, by string) (Postmortem, error) {
	return scan(tx.QueryRow(ctx,
		`UPDATE postmortems SET status = 'confirmed', ai_fields = '{}', confirmed_by_name = $2, confirmed_at = now(),
		        updated_by_name = $2, updated_at = now(), version = version + 1
		  WHERE id = $1 RETURNING `+columns, id, by))
}

type statusItem struct {
	IncidentID int64  `json:"incident_id"`
	Status     string `json:"status"`
}

func statuses(ctx context.Context, db querier, incidentIDs []int64) ([]statusItem, error) {
	rows, err := db.Query(ctx, `SELECT incident_id, status FROM postmortems WHERE incident_id = ANY($1) ORDER BY incident_id`, incidentIDs)
	if err != nil {
		return nil, fmt.Errorf("list postmortem statuses: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[statusItem])
	if err != nil {
		return nil, fmt.Errorf("list postmortem statuses: %w", err)
	}
	if items == nil {
		items = []statusItem{}
	}
	return items, nil
}
