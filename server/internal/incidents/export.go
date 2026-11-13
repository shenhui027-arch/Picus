package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNotFound is returned by Incident for an id no incident has.
var ErrNotFound = errNotFound

// Incident returns one incident; the topology module draws the part of the graph it touches.
func (s *Service) Incident(ctx context.Context, id int64) (Incident, error) {
	return getIncident(ctx, s.pool, id)
}

// NewIncident is an incident raised by a person or another module rather than by an alert.
type NewIncident struct {
	GroupKey, Title, Description, Severity, Service string
	Labels                                          map[string]string
	TimelineText                                    string
}

// Open creates the incident inside tx and runs the change hooks (ChangeCreated). When an incident with
// the same group key is still open, that one is returned instead and TimelineText is added to its timeline.
func (s *Service) Open(ctx context.Context, tx pgx.Tx, in NewIncident) (Incident, error) {
	// The same lock ingestGroup takes, so an alert and an Open for one key cannot both create it.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, in.GroupKey); err != nil {
		return Incident{}, fmt.Errorf("lock group key: %w", err)
	}
	text := firstNonEmpty(in.TimelineText, "事件创建")
	inc, found, err := lockOpenIncident(ctx, tx, in.GroupKey, in.GroupKey)
	if err != nil {
		return Incident{}, err
	}
	if found {
		if err := addTimeline(ctx, tx, inc.ID, "system", "", text); err != nil {
			return Incident{}, err
		}
		return inc, nil
	}
	id, err := createIncident(ctx, tx, Incident{
		GroupKey: in.GroupKey, Title: in.Title, Description: in.Description, Severity: in.Severity,
		Service: in.Service, Labels: orEmpty(in.Labels), StartedAt: time.Now().UTC(),
	})
	if err != nil {
		return Incident{}, err
	}
	if err := addTimeline(ctx, tx, id, "system", "", text); err != nil {
		return Incident{}, err
	}
	if inc, err = getIncident(ctx, tx, id); err != nil {
		return Incident{}, err
	}
	return inc, s.emit(ctx, tx, []Change{{Kind: ChangeCreated, Incident: inc}})
}
