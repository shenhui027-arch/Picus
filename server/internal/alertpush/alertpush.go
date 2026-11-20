// Package alertpush posts the alerts Picus detects itself (incidents' local alerts, table local_alerts)
// to Alertmanager, keeps posting them while they fire, posts their end, and raises directly the ones
// Alertmanager does not route back in time (incidents.ReleaseLocal). The table is the retry queue: a
// post that fails is simply made again next round, so nothing is lost while Alertmanager is down.
package alertpush

import (
	"context"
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
}

// Alertmanager is the part of alertmanager.Client the pusher calls.
type Alertmanager interface {
	Configured() bool
	PostAlerts(ctx context.Context, alerts []alertmanager.Alert) error
	Alerts(ctx context.Context, matchers []alertmanager.Matcher) ([]alertmanager.AlertState, error)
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
)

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
//   - Alertmanager not configured: every pending or suppressed alert is released directly
//     (incidents.DirectNotConfigured); every ended alert is marked done (there is nobody to tell);
//     nothing is posted.
//   - Posting: rows not done, by id, in batches of batchSize. An alert's endsAt is its ends_at when it
//     has ended and its route_state is not pending (a pending alert that ended is posted firing until
//     it is routed or raised directly, so whoever routes it still hears of it once); otherwise
//     now + horizon × resend interval. GeneratorURL is <publicURL>/incidents/<incident id> when publicURL
//     is set. After each batch: when at least one address accepted, accepted_at = now; push_error = the
//     joined error text ("" on full success); ended alerts whose end every address accepted, or that
//     ended more than giveUpAfter ago and some address accepted, become done.
//   - Route check: pending alerts whose state_at is more than route_timeout ago. Never accepted:
//     ReleaseLocal (DirectPushFailed). Otherwise ask Alertmanager for the alert (matcher picus_incident =
//     its incident): when it holds it suppressed, SuppressLocal with silencedBy then inhibitedBy (silences =
//     len(silencedBy)); when it holds it otherwise or not at all, ReleaseLocal (DirectNotRoutedBack);
//     when asking fails, ReleaseLocal (DirectPushFailed). Suppressed alerts still firing are asked about each round
//     (one that ended stays suppressed: its end is posted, and nobody is told):
//     still suppressed refreshes the list (SuppressLocal); no longer suppressed puts the row back to
//     pending with state_at = now (UPDATE … WHERE route_state = 'suppressed'), so the webhook has
//     route_timeout to bring it, as for a new one. Asking fails: left as it is.
func (m *Module) Round(ctx context.Context) error {
	now := m.now()
	configured := m.am.Configured()
	firingUntil := now.Add(horizon * m.cfg.ResendInterval)
	for after := int64(0); ; {
		rows, err := m.pool.Query(ctx, `SELECT id, incident_id, labels, annotations, starts_at, ends_at,
			route_state, state_at, accepted_at, done FROM local_alerts
			WHERE id > $1 AND ((NOT done AND ($3 OR ends_at IS NOT NULL))
				OR (NOT $3 AND route_state IN ('pending', 'suppressed')))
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
				if alert.RouteState == incidents.RoutePending || alert.RouteState == incidents.RouteSuppressed {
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
				post.EndsAt = *alert.EndsAt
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

	rows, err := m.pool.Query(ctx, `SELECT id, labels, route_state, accepted_at FROM local_alerts
		WHERE (route_state = 'suppressed' AND ends_at IS NULL) OR (route_state = 'pending' AND state_at < $1)
		ORDER BY id`, now.Add(-m.cfg.RouteTimeout))
	if err != nil {
		return fmt.Errorf("list local alert routes to check: %w", err)
	}
	routes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID         int64
		Labels     map[string]string
		RouteState string
		AcceptedAt *time.Time
	}])
	if err != nil {
		return fmt.Errorf("read local alert routes to check: %w", err)
	}
	for _, alert := range routes {
		pending := alert.RouteState == incidents.RoutePending
		if pending && alert.AcceptedAt == nil {
			if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectPushFailed); err != nil {
				return err
			}
			continue
		}

		states, err := m.am.Alerts(ctx, []alertmanager.Matcher{
			{Name: incidents.LabelPicusIncident, Value: alert.Labels[incidents.LabelPicusIncident], IsEqual: true},
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if pending {
				if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectPushFailed); err != nil {
					return err
				}
			}
			continue
		}

		i := slices.IndexFunc(states, func(state alertmanager.AlertState) bool { return state.State == "suppressed" })
		if i >= 0 {
			state := states[i]
			by := slices.Concat(state.SilencedBy, state.InhibitedBy)
			if err := m.incidents.SuppressLocal(ctx, alert.ID, by, len(state.SilencedBy)); err != nil {
				return err
			}
		} else if pending {
			if err := m.incidents.ReleaseLocal(ctx, alert.ID, incidents.DirectNotRoutedBack); err != nil {
				return err
			}
		} else {
			if _, err := m.pool.Exec(ctx, `UPDATE local_alerts SET route_state = 'pending', state_at = now()
				WHERE id = $1 AND route_state = 'suppressed'`, alert.ID); err != nil {
				return fmt.Errorf("wait for local alert to be routed again: %w", err)
			}
		}
	}
	return nil
}
