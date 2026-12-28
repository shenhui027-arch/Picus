package incidents

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
)

// Reconciling with Alertmanager.
//
// An incident's alert recovers when Alertmanager sends the resolved notification. A notification
// Picus never received (Picus was down or being upgraded, the network dropped it, Alertmanager gave
// up retrying) leaves the alert firing here for good: the incident never resolves and its fault
// group never ends, so every later alert near it in time joins that group.
//
// The reconciler closes that gap. Every reconcileInterval it asks Alertmanager which alerts it still
// holds (active, silenced, inhibited or unprocessed, from every member) and recovers the alerts
// Picus holds as firing that Alertmanager no longer has, through the same path as a resolved
// notification (ingestGroup), so generations, episodes, rounds and fault groups end as usual.
//
// To stay safe it only acts when:
//   - an Alertmanager is configured and every member answered (a partial answer proves nothing);
//   - the alert came from Alertmanager (not a Picus local alert, not a shadow alert);
//   - the alert has been firing here for at least reconcileGrace (a firing just delivered may not be
//     listed yet);
//   - the alert was missing from Alertmanager on the current and previous conclusive checks
//     (a single empty snapshot from a restarting Alertmanager must not recover everything).
//
// Only a later complete snapshot can retract an inferred recovery of the very same round.
// A repeated webhook is still a replay, and reported ends are final.

// reconcileInterval is how often the reconciler compares with Alertmanager.
const reconcileInterval = 5 * time.Minute

const suppressionRefreshTimeout = 30 * time.Second

// reconcileGrace is how long an alert must have been firing in Picus before the reconciler may
// recover it.
const reconcileGrace = 10 * time.Minute

// ActiveFingerprints lists the rounds of every alert Alertmanager holds (active, silenced,
// inhibited, unprocessed). It must fail unless every configured member answered, and return
// alertmanager.ErrNotConfigured (or any error) when none is configured.
type ActiveFingerprints func(ctx context.Context) (alertmanager.AlertRounds, error)

type reconciliationClient interface {
	ActiveFingerprints(context.Context) (alertmanager.AlertRounds, error)
	ReconciliationSource() alertmanager.ReconciliationSource
}

type reconciliationHistory struct {
	source  alertmanager.ReconciliationSource
	missing map[string]struct{}
}

// heldAlert is one alert Picus holds as firing, as the reconciler needs it.
type heldAlert struct {
	incidentID  int64
	groupKey    string // incidents.group_key of the incident holding it
	fingerprint string
	startsAt    time.Time
	labels      map[string]string
	annotations map[string]string
}

// RequestSuppressionRefresh wakes the reconciler without waiting for Alertmanager.
func (s *Service) RequestSuppressionRefresh() {
	select {
	case s.suppressionRefresh <- struct{}{}:
	default:
	}
}

// Reconcile runs the reconciler until ctx ends. Call it once, in its own goroutine, after
// UseAlertmanager.
func (s *Service) Reconcile(ctx context.Context, client reconciliationClient) {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	var history reconciliationHistory
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.suppressionRefresh:
			refreshCtx, cancel := context.WithTimeout(ctx, suppressionRefreshTimeout)
			err := s.refreshSuppression(refreshCtx, client.ActiveFingerprints)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.log.Warn("refresh incident suppression", "error", err)
			}
		case now := <-ticker.C:
			if err := s.reconcileSource(ctx, client.ReconciliationSource(), now, &history); err != nil {
				s.log.Warn("reconcile Alertmanager alerts", "error", err)
			}
		}
	}
}

// Never combine misses observed against different member sets. A suppression
// refresh is independent and cannot consume or advance this history.
func (s *Service) reconcileSource(ctx context.Context, source alertmanager.ReconciliationSource, now time.Time, history *reconciliationHistory) error {
	if !source.SameMembers(history.source) {
		history.missing = nil
	}
	history.source = source
	var err error
	history.missing, err = s.reconcileOnce(ctx, source.Read, now, history.missing)
	if errors.Is(err, alertmanager.ErrSourceChanged) {
		history.missing = nil
	}
	return err
}

// reconcileOnce compares once. previouslyMissing is the set returned by the previous call (nil on
// the first). It records confirmed misses, keeps prior misses when peers disagree, and recovers
// only rounds confirmed missing both before and now.
func (s *Service) reconcileOnce(ctx context.Context, active ActiveFingerprints, now time.Time, previouslyMissing map[string]struct{}) (map[string]struct{}, error) {
	held, fingerprints, err := s.syncSuppression(ctx, active)
	if err != nil {
		return previouslyMissing, err
	}
	// Restore confirmed firings before inferring other ends in their episode.
	if err := s.retractInferredRecoveries(ctx, fingerprints, now); err != nil {
		return previouslyMissing, err
	}

	missing := make(map[string]struct{})
	groups := make(map[string][]heldAlert)
	for _, alert := range held {
		if state, ok := fingerprints.Lookup(alert.fingerprint, alert.startsAt); ok {
			if state.Uncertain {
				key := heldKey(alert)
				if _, wasMissing := previouslyMissing[key]; wasMissing {
					missing[key] = struct{}{}
				}
			}
			continue
		}
		if alert.startsAt.After(now.Add(-reconcileGrace)) {
			continue
		}
		key := heldKey(alert)
		missing[key] = struct{}{}
		if _, ok := previouslyMissing[key]; ok {
			groups[alert.groupKey] = append(groups[alert.groupKey], alert)
		}
	}
	if len(groups) == 0 {
		return missing, nil
	}

	f := s.fuser(ctx)
	var errs []error
	recovered := 0
	incidentIDs := make(map[int64]struct{})
	for key, alerts := range groups {
		group := alertGroup{key: key, alerts: make([]webhookAlert, 0, len(alerts))}
		labels := alerts[0].labels
		if rule := ruleOf(labels); labels["incident_key"] == "" && identityKey(rule, labels) != "" {
			group.rule, group.object = rule, objectOf(labels)
		}
		for _, alert := range alerts {
			group.alerts = append(group.alerts, webhookAlert{
				Status: "resolved", Labels: alert.labels, Annotations: alert.annotations,
				StartsAt: alert.startsAt, EndsAt: now, Fingerprint: alert.fingerprint, reconciledAt: &now,
			})
		}
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return s.ingestGroup(ctx, tx, f, webhookPayload{}, group)
		}); err != nil {
			errs = append(errs, fmt.Errorf("group %q: %w", key, err))
			continue
		}
		recovered += len(alerts)
		for _, alert := range alerts {
			incidentIDs[alert.incidentID] = struct{}{}
		}
	}
	if recovered > 0 {
		s.log.Info("reconciled missing Alertmanager alerts", "alerts", recovered, "incident_ids", slices.Sorted(maps.Keys(incidentIDs)))
	}
	return missing, errors.Join(errs...)
}

// refreshSuppression updates Alertmanager's routing state without counting any missed alerts.
func (s *Service) refreshSuppression(ctx context.Context, active ActiveFingerprints) error {
	_, _, err := s.syncSuppression(ctx, active)
	return err
}

func (s *Service) syncSuppression(ctx context.Context, active ActiveFingerprints) ([]heldAlert, alertmanager.AlertRounds, error) {
	held, err := s.firingAlerts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list firing alerts: %w", err)
	}
	fingerprints, err := active(ctx)
	if err != nil {
		return nil, nil, err
	}
	type update struct {
		IncidentID  int64     `json:"incident_id"`
		Fingerprint string    `json:"fingerprint"`
		StartsAt    time.Time `json:"starts_at"`
		Suppressed  bool      `json:"suppressed"`
		SilencedBy  []string  `json:"silenced_by"`
		InhibitedBy []string  `json:"inhibited_by"`
	}
	var updates []update
	for _, alert := range held {
		// Only a matching round listed by every member can tell us its suppression state.
		if state, ok := fingerprints.Lookup(alert.fingerprint, alert.startsAt); ok && !state.Uncertain {
			updates = append(updates, update{alert.incidentID, alert.fingerprint, alert.startsAt,
				state.State == "suppressed", state.SilencedBy, state.InhibitedBy})
		}
	}
	if len(updates) > 0 {
		// Protect a new generation that arrived while the snapshot was being fetched.
		if _, err := s.pool.Exec(ctx, `UPDATE incident_alerts a
			SET suppressed_at = CASE WHEN u.suppressed THEN COALESCE(a.suppressed_at, statement_timestamp()) END,
			    silenced_by = COALESCE(u.silenced_by, '{}'), inhibited_by = COALESCE(u.inhibited_by, '{}')
			FROM jsonb_to_recordset($1::jsonb) AS u(incident_id bigint, fingerprint text, starts_at timestamptz,
			    suppressed boolean, silenced_by text[], inhibited_by text[])
			WHERE a.incident_id = u.incident_id AND a.fingerprint = u.fingerprint AND a.starts_at = u.starts_at
			  AND a.status = 'firing'
			  AND ((a.suppressed_at IS NOT NULL) <> u.suppressed
			    OR a.silenced_by <> COALESCE(u.silenced_by, '{}')
			    OR a.inhibited_by <> COALESCE(u.inhibited_by, '{}'))`, updates); err != nil {
			return nil, nil, fmt.Errorf("update Alertmanager suppression: %w", err)
		}
	}
	return held, fingerprints, nil
}

// heldKey identifies one generation of one alert in an incident.
func heldKey(a heldAlert) string {
	return strconv.FormatInt(a.incidentID, 10) + "/" + a.fingerprint + "/" + a.startsAt.UTC().Format(time.RFC3339Nano)
}

// firingAlerts lists the alerts Picus holds as firing (incident_alerts.status = 'firing') in
// incidents that are not closed, excluding Picus local
// alerts (labels carry LabelPicusKey) and shadow alerts (labels carry labelShadow = "true").
func (s *Service) firingAlerts(ctx context.Context) ([]heldAlert, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.incident_id, i.group_key, a.fingerprint, a.starts_at, a.labels, a.annotations
		FROM incident_alerts a JOIN incidents i ON i.id = a.incident_id
		WHERE a.status = 'firing' AND i.status <> 'closed'
		  AND NOT (a.labels ? $1) AND a.labels->>$2::text IS DISTINCT FROM 'true'`,
		LabelPicusKey, labelShadow)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (heldAlert, error) {
		var alert heldAlert
		err := row.Scan(&alert.incidentID, &alert.groupKey, &alert.fingerprint, &alert.startsAt, &alert.labels, &alert.annotations)
		return alert, err
	})
}
