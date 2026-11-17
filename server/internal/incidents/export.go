package incidents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// ErrNotFound is returned by Incident for an id no incident has.
var ErrNotFound = errNotFound

// ErrGroupNotFound is returned when a fault group no longer exists.
var ErrGroupNotFound = errGroupNotFound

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
	// Read before taking any lock: reading the topology borrows another connection, and the caller's
	// transaction may already hold locks of its own.
	f := s.fuser(ctx)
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
	if err := s.fuse(ctx, tx, f, id, false); err != nil {
		return Incident{}, err
	}
	if inc, err = getIncident(ctx, tx, id); err != nil {
		return Incident{}, err
	}
	return inc, s.emit(ctx, tx, []Change{{Kind: ChangeCreated, Incident: inc}})
}

// Act runs "acknowledge" or "resolve" on an incident for a person who is not at the console (the
// IM bot). It is the console's own path: the same checks, timeline entry and audit row, and an
// acknowledge never takes an incident over from someone else. The caller has checked that user
// may operate incidents. A refusal the person can act on carries a code, see ConflictCode.
func (s *Service) Act(ctx context.Context, id int64, action string, user auth.User) error {
	if action != "acknowledge" && action != "resolve" {
		return fmt.Errorf("unknown action %q", action)
	}
	return s.act(ctx, id, action, user, "", false)
}

// ConflictCode returns the code of a refusal from Act (without the "incidents." prefix), such as
// "assigned_to_other" or "already_resolved".
func ConflictCode(err error) (string, bool) {
	var conflict conflictError
	if errors.As(err, &conflict) {
		return conflict.code, true
	}
	return "", false
}

// GroupOf returns the fault group of an incident, with all its members and its log; nil when it has none.
func (s *Service) GroupOf(ctx context.Context, incidentID int64) (*Group, error) {
	return s.groupOf(ctx, s.pool, incidentID)
}

// GroupIn is GroupOf inside a transaction: a change hook sees the group as the change left it.
func (s *Service) GroupIn(ctx context.Context, tx pgx.Tx, incidentID int64) (*Group, error) {
	return s.groupOf(ctx, tx, incidentID)
}

// Timeline returns the incident's history, newest first.
func (s *Service) Timeline(ctx context.Context, id int64) ([]TimelineEntry, error) {
	return listTimeline(ctx, s.pool, id)
}

// IncidentRef names one incident.
type IncidentRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// OpenByAlertName returns, for each alert name, the incidents that are not closed and have an alert
// of that name still firing: at most five per name, the newest first.
func (s *Service) OpenByAlertName(ctx context.Context) (map[string][]IncidentRef, error) {
	return openByAlertName(ctx, s.pool)
}
