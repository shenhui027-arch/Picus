package incidents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/common/model"
)

// Alerts Picus detects itself (NewIncident.Alert: host security findings, abnormal restarts) take the
// same road as every other alert: Alertmanager decides whether anyone hears of them. Open still
// creates the incident at once, so the module that raised it can link to it, but holds back what
// a new incident sets going (its alert cycle, notifications, investigation) and records a local
// alert (table local_alerts) that package alertpush posts to Alertmanager. The alert carries the
// label picus_key, the incident's group key; when it comes back through the webhook (routeBack) the
// held-back changes are released. When it does not come back in time, Alertmanager was never
// configured, or posting fails, ReleaseLocal raises the incident directly; one Alertmanager
// silences, inhibits or mutes stays held until it comes back. Releasing happens at most
// once per alert: a later webhook delivery of the same alert, or the one Alertmanager makes after it
// recovers from an outage, finds the alert released and changes nothing.
//
// Picus owns the life of these alerts: a resolved notification of one is ignored (the module, or a
// person, resolved the incident already), and so is a firing one for an alert Picus does not hold.

// Labels of a local alert, besides the incident's own.
const (
	LabelPicusKey = "picus_key" // the incident's group key
	// LabelPicusIncident is the incident's id: a group key outlives a closed incident (the next one
	// takes it), the id does not, so each local alert has a fingerprint of its own.
	LabelPicusIncident = "picus_incident"
	LabelPicusSource   = "picus_source" // what found it: the incident's "source" label (host_security, restarts)
	// The incident's "source" label becomes "picus" on the alert.
	localSource = "picus"
)

// Route states of a local alert (local_alerts.route_state).
const (
	RoutePending    = "pending"
	RouteRouted     = "routed"
	RouteDirect     = "direct"
	RouteSuppressed = "suppressed"
	// RouteMuted: a time interval mutes the alert's route in Alertmanager right now (a maintenance
	// window); suppressed_by holds the interval names.
	RouteMuted   = "muted"
	RouteDropped = "dropped"
)

// Reasons a local alert was raised directly (local_alerts.route_reason, the alert_direct timeline line's {reason}).
const (
	DirectNotConfigured = "not_configured"
	DirectPushFailed    = "push_failed"
	DirectNotRoutedBack = "not_routed_back"
	DirectNoPicusRoute  = "no_picus_route" // Alertmanager's configuration routes it to no Picus receiver
	DirectStatusUnknown = "status_unknown" // its state could not be read for too long
)

// Timeline lines of a local alert's route.
const (
	TimelineAlertRouted     = "alert_routed"     // system: Alertmanager routed it back
	TimelineAlertDirect     = "alert_direct"     // system {reason}: raised without Alertmanager
	TimelineAlertSuppressed = "alert_suppressed" // system {silences, inhibitions}: counts; held until it comes back
	TimelineAlertMuted      = "alert_muted"      // system {intervals}: the time intervals' names, comma separated; held until they end
)

// AlertRoute is a local alert's route, as the incident detail shows it (field "alert_route").
type AlertRoute struct {
	State        string     `json:"state"`  // one of the Route* states
	Reason       string     `json:"reason"` // for direct, one of the Direct* reasons
	SuppressedBy []string   `json:"suppressed_by"`
	RoutedAt     *time.Time `json:"routed_at"`
	AcceptedAt   *time.Time `json:"accepted_at"` // last post an Alertmanager accepted
	PushError    string     `json:"push_error"`
	Fingerprint  string     `json:"fingerprint"`
	// Labels are the alert's labels as Alertmanager holds them: what a silence of it matches on.
	Labels map[string]string `json:"labels"`
}

// UseAlertmanager tells Open whether an Alertmanager is configured right now (alertmanager.Client.Configured)
// and how to wake the pusher once a local alert changed (alertpush.Module.Kick). Call it at startup;
// without it every local alert is raised directly.
func (s *Service) UseAlertmanager(configured func() bool, kick func()) {
	s.amConfigured, s.amKick = configured, kick
}

// AlertSeverity is the severity label a local alert carries for the incident severity P1..P4:
// critical, error, warning, info (SeverityOf maps each back).
func AlertSeverity(severity string) string {
	switch severity {
	case "P1":
		return "critical"
	case "P2":
		return "error"
	case "P4":
		return "info"
	default:
		return "warning"
	}
}

// localLabels are the labels of the local alert opened from in: the incident's labels without empty
// values, "source" replaced by localSource and its value kept in LabelPicusSource, plus alertname
// (in.AlertName, else the source, else "Picus"), severity (AlertSeverity) and LabelPicusKey.
func localLabels(in NewIncident) map[string]string {
	labels := make(map[string]string, len(in.Labels)+4)
	for k, v := range in.Labels {
		if v != "" && k != LabelPicusSource {
			labels[k] = v
		}
	}
	source := labels["source"]
	if source != "" {
		labels[LabelPicusSource] = source
	}
	labels["source"] = localSource
	labels["alertname"] = cmp.Or(in.AlertName, source, "Picus")
	labels["severity"] = AlertSeverity(in.Severity)
	labels[LabelPicusKey] = in.GroupKey
	return labels
}

// Fingerprint is Alertmanager's fingerprint of a label set (model.LabelSet.Fingerprint, as text):
// what its webhook reports for the alert.
func Fingerprint(labels map[string]string) string {
	set := make(model.LabelSet, len(labels))
	for k, v := range labels {
		set[model.LabelName(k)] = model.LabelValue(v)
	}
	return set.Fingerprint().String()
}

// recordLocalAlert stores the local alert of incident id (labels localLabels(in) and LabelPicusIncident, annotations summary =
// in.Title and description = in.Description, starts_at the incident's start, quiet in.Quiet). direct
// stores it already raised (route_state direct, reason DirectNotConfigured, routed_at now).
func recordLocalAlert(ctx context.Context, tx pgx.Tx, id int64, in NewIncident, startedAt time.Time, direct bool) error {
	labels := localLabels(in)
	labels[LabelPicusIncident] = strconv.FormatInt(id, 10)
	annotations := map[string]string{"summary": in.Title, "description": in.Description}
	state, reason := RoutePending, ""
	if direct {
		state, reason = RouteDirect, DirectNotConfigured
	}
	_, err := tx.Exec(ctx, `INSERT INTO local_alerts
		(incident_id, fingerprint, labels, annotations, starts_at, quiet, route_state, route_reason, routed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, CASE WHEN $9 THEN now() END)`,
		id, Fingerprint(labels), labels, annotations, startedAt, in.Quiet, state, reason, direct)
	if err != nil {
		return fmt.Errorf("record local alert: %w", err)
	}
	return nil
}

// release raises the held-back incident of local alert alertID, with route state state (RouteRouted or
// RouteDirect) and reason, inside tx, which holds the incident's lock (callers lock the incident, then the
// alert row). It updates the row (route_state, route_reason, routed_at) and writes the timeline line
// (TimelineAlertRouted, or TimelineAlertDirect {reason}); then, unless the incident is closed, does what
// Open does for a new incident: recordCycleTriggers with one trigger and the alert's quiet and a
// ChangeCreated change, and, when the incident is resolved already (the module ended it before it was
// routed), startCycleResolution, so the cycle settles and says so. Then emit.
func (s *Service) release(ctx context.Context, tx pgx.Tx, incidentID, alertID int64, state, reason string) error {
	var quiet bool
	if err := tx.QueryRow(ctx, `UPDATE local_alerts
		SET route_state = $2, route_reason = $3, routed_at = now(), state_at = now()
		WHERE id = $1 RETURNING quiet`, alertID, state, reason).Scan(&quiet); err != nil {
		return fmt.Errorf("release local alert: %w", err)
	}
	code := TimelineAlertRouted
	var params map[string]any
	if state == RouteDirect {
		code, params = TimelineAlertDirect, map[string]any{"reason": reason}
	}
	if err := addTimeline(ctx, tx, incidentID, "system", "", code, params, ""); err != nil {
		return err
	}
	inc, err := getIncident(ctx, tx, incidentID)
	if err != nil {
		return err
	}
	if inc.Status == StatusClosed {
		return nil
	}
	changes, err := s.recordCycleTriggers(ctx, tx, incidentID, Incident{}, 1, quiet,
		[]Change{{Kind: ChangeCreated, Incident: inc, Quiet: quiet}})
	if err != nil {
		return err
	}
	if inc.Status == StatusResolved {
		if err := s.startCycleResolution(ctx, tx, incidentID, quiet, false); err != nil {
			return err
		}
	}
	return s.emit(ctx, tx, changes)
}

// routeBack handles the local alerts of one webhook body (the alerts carrying LabelPicusKey; ingest
// has taken them out of the body). For each firing one Picus holds pending, suppressed or muted, it
// releases the incident as routed, one transaction per alert: look the alert up by fingerprint,
// lockIncident, then lock and re-check the alert row (FOR UPDATE), then release. Anything else
// (resolved notifications, alerts already released, unknown fingerprints) changes nothing.
func (s *Service) routeBack(ctx context.Context, alerts []webhookAlert) error {
	for _, alert := range alerts {
		if alert.Status != "firing" {
			continue
		}
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var id, incidentID int64
			err := tx.QueryRow(ctx, `SELECT id, incident_id FROM local_alerts
				WHERE fingerprint = $1 AND route_state IN ('pending', 'suppressed', 'muted')`, alert.Fingerprint).Scan(&id, &incidentID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("find local alert by fingerprint: %w", err)
			}
			if _, err := lockIncident(ctx, tx, incidentID); err != nil {
				if errors.Is(err, errNotFound) {
					return nil
				}
				return err
			}
			var state string
			err = tx.QueryRow(ctx, `SELECT route_state FROM local_alerts WHERE id = $1 FOR UPDATE`, id).Scan(&state)
			if err != nil {
				return fmt.Errorf("lock local alert: %w", err)
			}
			if state != RoutePending && state != RouteSuppressed && state != RouteMuted {
				return nil
			}
			return s.release(ctx, tx, incidentID, id, RouteRouted, "")
		}); err != nil {
			return err
		}
	}
	return nil
}

// ReleaseLocal raises the incident of local alert alertID directly, with reason (a Direct* reason),
// when the alert is still pending, suppressed or muted; otherwise it changes nothing. alertpush calls it.
func (s *Service) ReleaseLocal(ctx context.Context, alertID int64, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var incidentID int64
		err := tx.QueryRow(ctx, `SELECT incident_id FROM local_alerts WHERE id = $1`, alertID).Scan(&incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find local alert: %w", err)
		}
		if _, err := lockIncident(ctx, tx, incidentID); err != nil {
			if errors.Is(err, errNotFound) {
				return nil
			}
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT route_state FROM local_alerts WHERE id = $1 FOR UPDATE`, alertID).Scan(&state); err != nil {
			return fmt.Errorf("lock local alert: %w", err)
		}
		if state != RoutePending && state != RouteSuppressed && state != RouteMuted {
			return nil
		}
		return s.release(ctx, tx, incidentID, alertID, RouteDirect, reason)
	})
}

// SuppressLocal records that Alertmanager silences or inhibits local alert alertID (by: silence ids and
// inhibiting alert fingerprints; silences: how many of by are silences) while it is pending,
// suppressed or muted. When it becomes suppressed it writes TimelineAlertSuppressed.
func (s *Service) SuppressLocal(ctx context.Context, alertID int64, by []string, silences int) error {
	if by == nil {
		by = []string{}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var incidentID int64
		err := tx.QueryRow(ctx, `SELECT incident_id FROM local_alerts WHERE id = $1`, alertID).Scan(&incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find local alert: %w", err)
		}
		if _, err := lockIncident(ctx, tx, incidentID); err != nil {
			if errors.Is(err, errNotFound) {
				return nil
			}
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT route_state FROM local_alerts WHERE id = $1 FOR UPDATE`, alertID).Scan(&state); err != nil {
			return fmt.Errorf("lock local alert: %w", err)
		}
		if state != RoutePending && state != RouteSuppressed && state != RouteMuted {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE local_alerts SET route_state = 'suppressed',
			suppressed_by = $2, state_at = CASE WHEN route_state <> 'suppressed' THEN now() ELSE state_at END
			WHERE id = $1`, alertID, by); err != nil {
			return fmt.Errorf("suppress local alert: %w", err)
		}
		if state != RouteSuppressed {
			return addTimeline(ctx, tx, incidentID, "system", "", TimelineAlertSuppressed,
				map[string]any{"silences": silences, "inhibitions": len(by) - silences}, "")
		}
		return nil
	})
}

// MuteLocal records that time intervals mute local alert alertID's route in Alertmanager right now
// (intervals: their names) while it is pending, suppressed or muted: the row becomes muted with
// suppressed_by = intervals. The first time it becomes muted it writes TimelineAlertMuted. Same locking
// as SuppressLocal.
func (s *Service) MuteLocal(ctx context.Context, alertID int64, intervals []string) error {
	if intervals == nil {
		intervals = []string{}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var incidentID int64
		err := tx.QueryRow(ctx, `SELECT incident_id FROM local_alerts WHERE id = $1`, alertID).Scan(&incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find local alert: %w", err)
		}
		if _, err := lockIncident(ctx, tx, incidentID); err != nil {
			if errors.Is(err, errNotFound) {
				return nil
			}
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT route_state FROM local_alerts WHERE id = $1 FOR UPDATE`, alertID).Scan(&state); err != nil {
			return fmt.Errorf("lock local alert: %w", err)
		}
		if state != RoutePending && state != RouteSuppressed && state != RouteMuted {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE local_alerts SET route_state = 'muted',
			suppressed_by = $2, state_at = CASE WHEN route_state <> 'muted' THEN now() ELSE state_at END
			WHERE id = $1`, alertID, intervals); err != nil {
			return fmt.Errorf("mute local alert: %w", err)
		}
		if state != RouteMuted {
			return addTimeline(ctx, tx, incidentID, "system", "", TimelineAlertMuted,
				map[string]any{"intervals": strings.Join(intervals, ",")}, "")
		}
		return nil
	})
}

// endLocalAlerts ends the incident's local alerts still firing (ends_at now), inside tx, then calls
// amKick when set (it is non-blocking; a wake-up before the commit only means one more round).
// dropped also marks the ones still pending, suppressed or muted dropped: a person ended the incident, so it
// is never raised. ResolveSystem passes false, a person's resolve or close true.
func (s *Service) endLocalAlerts(ctx context.Context, tx pgx.Tx, incidentID int64, dropped bool) error {
	tag, err := tx.Exec(ctx, `UPDATE local_alerts SET ends_at = COALESCE(ends_at, now()),
		route_state = CASE WHEN $2 AND route_state IN ('pending', 'suppressed', 'muted') THEN 'dropped' ELSE route_state END,
		state_at = CASE WHEN $2 AND route_state IN ('pending', 'suppressed', 'muted') THEN now() ELSE state_at END
		WHERE incident_id = $1 AND (ends_at IS NULL OR ($2 AND route_state IN ('pending', 'suppressed', 'muted')))`,
		incidentID, dropped)
	if err != nil {
		return fmt.Errorf("end local alerts: %w", err)
	}
	if tag.RowsAffected() > 0 && s.amKick != nil {
		s.amKick()
	}
	return nil
}

// LocalRoute returns the route of the incident's latest local alert; nil when it has none.
func (s *Service) LocalRoute(ctx context.Context, incidentID int64) (*AlertRoute, error) {
	var route AlertRoute
	err := s.pool.QueryRow(ctx, `SELECT route_state, route_reason, suppressed_by, routed_at, accepted_at, push_error, fingerprint, labels
		FROM local_alerts WHERE incident_id = $1 ORDER BY id DESC LIMIT 1`, incidentID).
		Scan(&route.State, &route.Reason, &route.SuppressedBy, &route.RoutedAt, &route.AcceptedAt, &route.PushError, &route.Fingerprint, &route.Labels)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read local alert route: %w", err)
	}
	if route.SuppressedBy == nil {
		route.SuppressedBy = []string{}
	}
	return &route, nil
}
