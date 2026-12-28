// Package alertpush posts the alerts Picus detects itself (incidents' local alerts, table local_alerts)
// to Alertmanager, keeps posting them while they fire, posts their end, and raises directly the ones
// Alertmanager does not route back in time (incidents.ReleaseLocal). The table is the retry queue: a
// post that fails is simply made again next round, so nothing is lost while Alertmanager is down.
package alertpush

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/config"
	"picus/internal/incidents"
)

// Incidents is the part of incidents.Service the pusher calls.
type Incidents interface {
	ReleaseLocal(ctx context.Context, alertID int64, reason string) error
	SuppressLocal(ctx context.Context, alertID int64, by []string, silences int) error
	MuteLocal(ctx context.Context, alertID int64, intervals []string) error
}

// Alertmanager is the part of alertmanager.Client the pusher calls.
type Alertmanager interface {
	Configured() bool
	PostAlerts(ctx context.Context, alerts []alertmanager.Alert) error
	Groups(ctx context.Context, matchers []alertmanager.Matcher) ([]alertmanager.Group, alertmanager.Coverage, error)
	Routing(ctx context.Context) (*alertmanager.Routing, error)
}

const (
	// batchSize bounds one post.
	batchSize = 500
	// kickDelay lets the transaction that kicked commit before the round reads the table.
	kickDelay = time.Second
	// giveUpAfter: an end that some address still has not taken this long after the alert ended is
	// not posted any more (that member has been down for long; it resolves the alert on its own).
	giveUpAfter = time.Hour
	// horizon: each post says the alert ends this many resend intervals later unless posted again.
	horizon = 4
	// routeMargin is added to a Picus route's group_wait + group_interval: the webhook call and this
	// round's own lag.
	routeMargin = 30 * time.Second
)

// routeCheck works out, for every local alert Alertmanager has not routed back yet, which of four
// things is going on, and acts only on a definite failure:
//
//  1. Accepted and waiting: Alertmanager holds it and its Picus route has not flushed yet. A new group
//     waits group_wait; an alert joining a group already notified waits up to group_interval (5m by
//     default). Nothing is done until the wait is over.
//  2. Held on purpose: a silence or an inhibition (SuppressLocal), or a time interval that mutes its
//     route right now — mute_time_intervals, or outside active_time_intervals (MuteLocal, read from
//     the group's mutedBy). Held for as long as that lasts, past any wait; when it ends the row goes
//     back to pending with state_at = now, so the webhook gets a full wait to bring it, and is
//     released once when it does.
//  3. Definite failure: never accepted by any member for a whole wait (DirectPushFailed); the running
//     configuration routes it to no Picus receiver (DirectNoPicusRoute, at once once accepted); a wait
//     over, every member answered and none holds it in a Picus group (DirectNotRoutedBack); or a member holds it active
//     in a Picus group, unmuted, for two whole waits (DirectNotRoutedBack: the webhook is not getting through).
//  4. Unknown: the status calls fail, the group shows no flag either way, or the alert is missing only
//     from the members that answered while others did not (Coverage not complete: the silent member may
//     be the one holding it). Never taken for a routing failure on its own: the row waits until two
//     whole waits are over, then DirectStatusUnknown. "Missing" (DirectNotRoutedBack) needs every member
//     to have answered; a hold any answering member reports is acted on at once.
//
// The wait of an alert is, when the running configuration can be read (Routing), the largest
// group_wait + group_interval of the Picus routes its labels match, plus routeMargin; otherwise
// alerting.route_timeout. Its clock starts at state_at.
//
// The configuration is read once per round. Groups are asked per row with the matcher
// picus_incident = its incident, across every member (any member that mutes or suppresses it wins).
// A group counts as a Picus group when its receiver is a Picus receiver of the configuration; with
// no configuration at hand, any group counts.
//
// Rows checked: pending ones (whatever their state_at: a row still within its wait is still asked
// about, so a muted or silenced one is shown as such at once), and suppressed or muted ones still firing
// (one that ended stays as it is: its end is posted, and nobody is told).
type alertGroupState struct {
	present     bool
	active      bool
	suppressed  bool
	silencedBy  []string
	inhibitedBy []string
	mutedBy     []string
}

func indexAlertGroups(groups []alertmanager.Group, routing *alertmanager.Routing) map[string]alertGroupState {
	byFP := make(map[string]alertGroupState)
	for _, group := range groups {
		if routing != nil {
			if _, picus := routing.PicusReceivers[group.Receiver]; !picus {
				continue
			}
		}
		for _, status := range group.Alerts {
			if status.Fingerprint == "" {
				continue
			}
			st := byFP[status.Fingerprint]
			st.present = true
			st.active = st.active || status.State == "active"
			st.suppressed = st.suppressed || status.State == "suppressed"
			for _, id := range status.SilencedBy {
				if !slices.Contains(st.silencedBy, id) {
					st.silencedBy = append(st.silencedBy, id)
				}
			}
			for _, id := range status.InhibitedBy {
				if !slices.Contains(st.inhibitedBy, id) {
					st.inhibitedBy = append(st.inhibitedBy, id)
				}
			}
			for _, name := range status.MutedBy {
				if !slices.Contains(st.mutedBy, name) {
					st.mutedBy = append(st.mutedBy, name)
				}
			}
			byFP[status.Fingerprint] = st
		}
	}
	return byFP
}

func (m *Module) routeCheck(ctx context.Context, now time.Time) error {
	var routingLoaded bool
	var routing *alertmanager.Routing
	var groupsLoaded bool
	var byFP map[string]alertGroupState
	var coverage alertmanager.Coverage
	var groupErr error

	for after := int64(0); ; {
		rows, err := m.pool.Query(ctx, `SELECT id, incident_id, fingerprint, labels, route_state, state_at, accepted_at, ends_at
			FROM local_alerts
			WHERE id > $1 AND (route_state = 'pending' OR (route_state IN ('suppressed', 'muted') AND ends_at IS NULL))
			ORDER BY id LIMIT $2`, after, batchSize)
		if err != nil {
			return fmt.Errorf("list local alert routes to check: %w", err)
		}
		routes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			ID, IncidentID int64
			Fingerprint    string
			Labels         map[string]string
			RouteState     string
			StateAt        time.Time
			AcceptedAt     *time.Time
			EndsAt         *time.Time
		}])
		if err != nil {
			return fmt.Errorf("read local alert routes to check: %w", err)
		}
		if len(routes) == 0 {
			return nil
		}
		after = routes[len(routes)-1].ID

		if !routingLoaded {
			routingLoaded = true
			var routeErr error
			routing, routeErr = m.am.Routing(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if routeErr != nil {
				if !errors.Is(routeErr, alertmanager.ErrNotConfigured) && m.log != nil {
					m.log.Warn("read alertmanager routing", "error", routeErr)
				}
				routing = nil
			}
		}

		for _, alert := range routes {
			var picusWait time.Duration
			if routing != nil {
				for _, hit := range routing.Match(alert.Labels) {
					if hit.Picus {
						picusWait = max(picusWait, hit.GroupWait+hit.GroupInterval+routeMargin)
					}
				}
			}
			wait := m.cfg.RouteTimeout
			if picusWait > 0 {
				wait = picusWait
			}
			elapsed := now.Sub(alert.StateAt)
			if alert.AcceptedAt == nil {
				if elapsed >= wait {
					if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectPushFailed); err != nil {
						return err
					}
				}
				continue
			}
			if routing != nil && picusWait == 0 {
				if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectNoPicusRoute); err != nil {
					return err
				}
				continue
			}

			if !groupsLoaded {
				groupsLoaded = true
				var groups []alertmanager.Group
				groups, coverage, groupErr = m.am.Groups(ctx, nil)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				byFP = indexAlertGroups(groups, routing)
			}

			fp := alert.Fingerprint
			if fp == "" {
				fp = incidents.Fingerprint(alert.Labels)
			}
			st := byFP[fp]

			var reason string
			switch {
			case len(st.mutedBy) > 0:
				if err := m.incidents.MuteLocal(ctx, alert.ID, st.mutedBy); err != nil {
					return err
				}
			case st.suppressed:
				by := slices.Concat(st.silencedBy, st.inhibitedBy)
				if err := m.incidents.SuppressLocal(ctx, alert.ID, by, len(st.silencedBy)); err != nil {
					return err
				}
			case groupErr != nil && alert.RouteState != incidents.RoutePending:
				// Held on purpose last time it was seen: one failed look does not end that.
			case groupErr != nil || (st.present && !st.active):
				if elapsed >= 2*wait {
					reason = incidents.DirectStatusUnknown
				}
			case !coverage.Complete() && alert.RouteState != incidents.RoutePending:
				// The members that answered show no hold, but one that did not may be the one holding it.
			case alert.RouteState != incidents.RoutePending:
				if _, err := m.pool.Exec(ctx, `UPDATE local_alerts SET route_state = 'pending', state_at = $2
					WHERE id = $1 AND route_state IN ('suppressed','muted')`, alert.ID, now); err != nil {
					return fmt.Errorf("wait for local alert to be routed again: %w", err)
				}
			case !st.present && !coverage.Complete():
				// Absent only from the members that answered: not known to be absent.
				if elapsed >= 2*wait {
					reason = incidents.DirectStatusUnknown
				}
			case !st.present && elapsed >= wait, st.active && elapsed >= 2*wait:
				reason = incidents.DirectNotRoutedBack
			}
			if reason != "" {
				if err := m.incidents.ReleaseLocal(ctx, alert.ID, reason); err != nil {
					return err
				}
			}
		}
		if len(routes) < batchSize {
			break
		}
	}
	return nil
}

type Module struct {
	pool      *pgxpool.Pool
	am        Alertmanager
	incidents Incidents
	cfg       config.Alerting
	publicURL string // console address for each alert's generatorURL; may be empty
	log       *slog.Logger
	kick      chan struct{}
	now       func() time.Time // tests move time
}

// QuarantineRestored retires only ends already recorded in the snapshot.
// A pending end would otherwise be posted as firing or raised by the direct
// fallback. Mark the held route dropped too so a late webhook cannot release it.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE local_alerts SET done = true,
		route_state = CASE WHEN route_state IN ('pending', 'suppressed', 'muted') THEN 'dropped' ELSE route_state END,
		state_at = CASE WHEN route_state IN ('pending', 'suppressed', 'muted') THEN now() ELSE state_at END
		WHERE ends_at IS NOT NULL AND (NOT done OR route_state IN ('pending', 'suppressed', 'muted'))`)
	return tag.RowsAffected(), err
}

func New(pool *pgxpool.Pool, am Alertmanager, incs Incidents, cfg config.Alerting, publicURL string, log *slog.Logger) *Module {
	return &Module{pool: pool, am: am, incidents: incs, cfg: cfg, publicURL: publicURL, log: log,
		kick: make(chan struct{}, 1), now: time.Now}
}

// Kick asks for a round soon; it never blocks.
func (m *Module) Kick() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Run makes a round every resend interval and kickDelay after each Kick, until ctx ends. A failed
// round is logged and the next one tries again.
func (m *Module) Run(ctx context.Context) {
	ticker := time.NewTicker(m.cfg.ResendInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := m.Round(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("push local alerts", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.kick:
			timer := time.NewTimer(kickDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// Round posts every local alert not done and checks the route of the pending ones. Exported for tests.
//
//   - Alertmanager not configured: every pending, suppressed or muted alert is released directly
//     (incidents.DirectNotConfigured); every ended alert is marked done (there is nobody to tell);
//     nothing is posted.
//   - Posting: rows not done, by id, in batches of batchSize. An alert's endsAt is its ends_at when it
//     has ended and its route_state is not pending (a pending alert that ended is posted firing until
//     it is routed or raised directly, so whoever routes it still hears of it once); otherwise
//     now + horizon × resend interval. GeneratorURL is <publicURL>/incidents/<incident id> when publicURL
//     is set. After each batch: when at least one address accepted, accepted_at = now; push_error = the
//     joined error text ("" on full success); ended alerts whose end every address accepted, or that
//     ended more than giveUpAfter ago and some address accepted, become done.
//   - Route check (routeCheck): see there.
func (m *Module) Round(ctx context.Context) error {
	now := m.now()
	configured := m.am.Configured()
	firingUntil := now.Add(horizon * m.cfg.ResendInterval)
	for after := int64(0); ; {
		rows, err := m.pool.Query(ctx, `SELECT id, incident_id, labels, annotations, starts_at, ends_at,
			route_state, state_at, accepted_at, done FROM local_alerts
			WHERE id > $1 AND ((NOT done AND ($3 OR ends_at IS NOT NULL))
				OR (NOT $3 AND route_state IN ('pending', 'suppressed', 'muted')))
			ORDER BY id LIMIT $2`, after, batchSize, configured)
		if err != nil {
			return fmt.Errorf("list local alerts to push: %w", err)
		}
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			ID, IncidentID      int64
			Labels, Annotations map[string]string
			StartsAt            time.Time
			EndsAt              *time.Time
			RouteState          string
			StateAt             time.Time
			AcceptedAt          *time.Time
			Done                bool
		}])
		if err != nil {
			return fmt.Errorf("read local alerts to push: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		after = batch[len(batch)-1].ID

		if !configured {
			var ended []int64
			for _, alert := range batch {
				if alert.RouteState == incidents.RoutePending || alert.RouteState == incidents.RouteSuppressed || alert.RouteState == incidents.RouteMuted {
					if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectNotConfigured); err != nil {
						return err
					}
				}
				if !alert.Done && alert.EndsAt != nil {
					ended = append(ended, alert.ID)
				}
			}
			if len(ended) > 0 {
				if _, err := m.pool.Exec(ctx, `UPDATE local_alerts SET done = true WHERE id = ANY($1)`, ended); err != nil {
					return fmt.Errorf("finish ended local alerts without Alertmanager: %w", err)
				}
			}
			continue
		}

		posts := make([]alertmanager.Alert, 0, len(batch))
		ids := make([]int64, 0, len(batch))
		for _, alert := range batch {
			post := alertmanager.Alert{
				Labels: alert.Labels, Annotations: alert.Annotations, StartsAt: alert.StartsAt, EndsAt: firingUntil,
			}
			if alert.EndsAt != nil && alert.RouteState != incidents.RoutePending {
				// An incident can start by the clock of the host it came from, a little ahead of ours, and end
				// by ours a moment later. Alertmanager refuses an end before the start, and answers the whole
				// post with an error, so the end goes no earlier than the start.
				post.EndsAt = maxTime(*alert.EndsAt, alert.StartsAt)
			}
			if m.publicURL != "" {
				post.GeneratorURL = strings.TrimRight(m.publicURL, "/") + "/incidents/" + strconv.FormatInt(alert.IncidentID, 10)
			}
			posts = append(posts, post)
			ids = append(ids, alert.ID)
		}

		postErr := m.am.PostAlerts(ctx, posts)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pushError := ""
		accepted := postErr == nil
		if postErr != nil {
			pushError = postErr.Error()
			// PostAlerts joins one error per failing address: the data source plus the configured peers.
			if failures, ok := postErr.(interface{ Unwrap() []error }); ok {
				accepted = len(failures.Unwrap()) < 1+len(m.cfg.Peers)
			}
		}
		finished := []int64{}
		if accepted {
			for _, alert := range batch {
				if alert.EndsAt != nil && alert.RouteState != incidents.RoutePending &&
					(postErr == nil || now.Sub(*alert.EndsAt) > giveUpAfter) {
					finished = append(finished, alert.ID)
				}
			}
		}
		if _, err := m.pool.Exec(ctx, `UPDATE local_alerts
			SET accepted_at = CASE WHEN $2 THEN $3 ELSE accepted_at END, push_error = $4,
			    done = done OR (route_state <> 'pending' AND id = ANY($5))
			WHERE id = ANY($1)`, ids, accepted, now, pushError, finished); err != nil {
			return fmt.Errorf("record local alert push: %w", err)
		}
	}
	if !configured {
		return nil
	}
	return m.routeCheck(ctx, now)
}

func maxTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}
