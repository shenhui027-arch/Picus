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

// IncidentIn returns one incident as visible inside tx.
func (s *Service) IncidentIn(ctx context.Context, tx pgx.Tx, id int64) (Incident, error) {
	return getIncident(ctx, tx, id)
}

// NewIncident is an incident raised by a person or another module rather than by an alert.
type NewIncident struct {
	GroupKey, Title, Description, Severity, Service string
	TitleTranslation
	Labels         map[string]string
	TimelineCode   string
	TimelineParams map[string]any
	// Quiet keeps the creation off the notification channels (Change.Quiet); the incident is
	// otherwise like any other.
	Quiet bool
	// Alert sends this detected alert to Alertmanager before starting the incident's alert cycle.
	Alert bool
	// AlertName is the alertname label sent to Alertmanager.
	AlertName string
}

// Open creates the incident inside tx. It starts its alert cycle and runs the change hooks at once
// unless a configured Alertmanager must route the local alert first. When an incident with the same
// group key is still open, that one is returned instead. Either way the timeline gets the caller's
// code and parameters, or a TimelineCreated entry if no code was supplied.
func (s *Service) Open(ctx context.Context, tx pgx.Tx, in NewIncident) (Incident, error) {
	// The caller already holds a connection: leave topology relations unknown.
	f := fuser{cfg: s.fusion, delays: s.cachedRuleDelays()}
	// The same lock ingestGroup takes, so an alert and an Open for one key cannot both create it.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, in.GroupKey); err != nil {
		return Incident{}, fmt.Errorf("lock group key: %w", err)
	}
	code, params := in.TimelineCode, in.TimelineParams
	if code == "" {
		code, params = TimelineCreated, nil
	}
	inc, found, err := lockOpenIncident(ctx, tx, in.GroupKey)
	if err != nil {
		return Incident{}, err
	}
	if found {
		if err := addTimeline(ctx, tx, inc.ID, "system", "", code, params, ""); err != nil {
			return Incident{}, err
		}
		return inc, nil
	}
	id, err := createIncident(ctx, tx, Incident{
		GroupKey: in.GroupKey, Title: in.Title, TitleTranslation: in.TitleTranslation, Description: in.Description, Severity: in.Severity,
		Service: in.Service, Labels: orEmpty(in.Labels), StartedAt: time.Now().UTC(),
	})
	if err != nil {
		return Incident{}, err
	}
	if err := addTimeline(ctx, tx, id, "system", "", code, params, ""); err != nil {
		return Incident{}, err
	}
	if err := s.fuse(ctx, tx, f, id, false); err != nil {
		return Incident{}, err
	}
	if inc, err = getIncident(ctx, tx, id); err != nil {
		return Incident{}, err
	}
	if in.Alert {
		direct := s.amConfigured == nil || !s.amConfigured()
		if err := recordLocalAlert(ctx, tx, id, in, inc.StartedAt, direct); err != nil {
			return Incident{}, err
		}
		if !direct {
			if s.amKick != nil {
				s.amKick()
			}
			return inc, nil
		}
		if err := addTimeline(ctx, tx, id, "system", "", TimelineAlertDirect, map[string]any{"reason": DirectNotConfigured}, ""); err != nil {
			return Incident{}, err
		}
	}
	changes, err := s.recordCycleTriggers(ctx, tx, id, Incident{}, 1, in.Quiet,
		[]Change{{Kind: ChangeCreated, Incident: inc, Quiet: in.Quiet}})
	if err != nil {
		return Incident{}, err
	}
	return inc, s.emit(ctx, tx, changes)
}

// ResolveSystem marks a firing or acknowledged incident resolved inside tx on the system's behalf,
// adds a timeline entry with the given code and parameters (kind "system"), and runs the change
// hooks (ChangeResolved, Quiet as given). An incident already resolved or closed is left as it is.
func (s *Service) ResolveSystem(ctx context.Context, tx pgx.Tx, id int64, code string, params map[string]any, quiet bool) error {
	inc, err := lockIncident(ctx, tx, id)
	if err != nil {
		return err
	}
	if inc.Status != StatusFiring && inc.Status != StatusAcknowledged {
		return nil
	}
	// Not the alerts ending it: the episode does not tell how long the condition lasts.
	if err := endEpisode(ctx, tx, id, time.Time{}, endedByManual); err != nil {
		return err
	}
	if err := setStatus(ctx, tx, id, StatusResolved); err != nil {
		return err
	}
	if err := s.endLocalAlerts(ctx, tx, id, false); err != nil {
		return err
	}
	if err := s.startCycleResolution(ctx, tx, id, quiet, false); err != nil {
		return err
	}
	if err := addTimeline(ctx, tx, id, "system", "", code, params, ""); err != nil {
		return err
	}
	inc, err = getIncident(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.emit(ctx, tx, []Change{{Kind: ChangeResolved, Incident: inc, Quiet: quiet}})
}

// NoteIn adds a line of another module to the incident's timeline inside tx (kind "system"): code is
// one registered with RegisterTimelineLine, params its parameters.
func (s *Service) NoteIn(ctx context.Context, tx pgx.Tx, id int64, code string, params map[string]any) error {
	return addTimeline(ctx, tx, id, "system", "", code, params, "")
}

// Act runs "acknowledge" or "resolve" on an incident for a person who is not at the console (the
// IM bot). It is the console's own path: the same checks, timeline entry and audit row, and an
// acknowledge never takes an incident over from someone else. The caller has checked that user
// may operate incidents. A refusal the person can act on carries a code, see ConflictCode.
// A cycle ID under AlertCycle{} in ctx limits the action to that unfinished cycle.
func (s *Service) Act(ctx context.Context, id int64, action string, user auth.User) error {
	if action != "acknowledge" && action != "resolve" {
		return fmt.Errorf("unknown action %q", action)
	}
	return s.act(ctx, id, action, user, "", false, false)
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
	TitleTranslation
}

// OpenByAlertName returns, for each alert name, the incidents that are not closed and have an alert
// of that name still firing: at most five per name, the newest first.
func (s *Service) OpenByAlertName(ctx context.Context) (map[string][]IncidentRef, error) {
	return openByAlertName(ctx, s.pool)
}

// OnHost lists the incidents about a host that are still going on or ended at or after since,
// newest first, at most 20: those whose object is the host or whose alert labels name it.
func (s *Service) OnHost(ctx context.Context, host string, since time.Time) ([]Incident, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+incidentColumns+` FROM incidents i
		WHERE ((i.object_kind = 'host' AND lower(i.object) = lower($1)) OR lower(i.labels->>'host') = lower($1))
		  AND (i.status IN ('firing', 'acknowledged') OR i.resolved_at >= $2)
		ORDER BY i.id DESC LIMIT 20`, host, since)
	if err != nil {
		return nil, fmt.Errorf("list incidents on host: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Incident, error) { return scanIncident(row) })
	if err != nil {
		return nil, fmt.Errorf("list incidents on host: %w", err)
	}
	return found, nil
}
