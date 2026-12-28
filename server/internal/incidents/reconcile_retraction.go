package incidents

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
	"picus/internal/auth"
)

type inferredRecovery struct {
	IncidentID             int64
	GroupKey, Fingerprint  string
	StartsAt, ReconciledAt time.Time
}

// Look up only fingerprints in this snapshot, using the (fingerprint, starts_at) index.
// A snapshot predating the inferred recovery cannot contradict it.
func (s *Service) retractInferredRecoveries(ctx context.Context, rounds alertmanager.AlertRounds, at time.Time) error {
	if len(rounds) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `SELECT a.incident_id, i.group_key, a.fingerprint, a.starts_at, a.reconciled_at
		FROM incident_alerts a JOIN incidents i ON i.id = a.incident_id
		JOIN incident_alert_generations g USING (incident_id, fingerprint, starts_at)
		WHERE a.fingerprint = ANY($1::text[]) AND a.status = 'resolved' AND a.reconciled_at < $2
		  AND g.resolved_received_at IS NULL AND g.reconciled_at = a.reconciled_at AND i.status <> 'closed'
		  AND NOT (a.labels ? $3) AND a.labels->>$4::text IS DISTINCT FROM 'true'`,
		slices.Collect(maps.Keys(rounds)), at, LabelPicusKey, labelShadow)
	if err != nil {
		return fmt.Errorf("find inferred recoveries: %w", err)
	}
	candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[inferredRecovery])
	if err != nil {
		return fmt.Errorf("read inferred recoveries: %w", err)
	}
	for _, a := range candidates {
		state, ok := rounds.Lookup(a.Fingerprint, a.StartsAt)
		if a.StartsAt.IsZero() || !ok || !state.ConfirmsActive(at) {
			continue
		}
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return s.retractRecovery(ctx, tx, a, state, at.UTC().Truncate(time.Microsecond))
		}); err != nil {
			return fmt.Errorf("retract inferred recovery of incident %d: %w", a.IncidentID, err)
		}
	}
	return nil
}

// Serialize with webhook ingestion. A reported end, manual resolution, replacement
// incident or newer episode while fetching the snapshot takes precedence.
func (s *Service) retractRecovery(ctx context.Context, tx pgx.Tx, a inferredRecovery, state alertmanager.AlertRound, at time.Time) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, a.GroupKey); err != nil {
		return fmt.Errorf("lock group key: %w", err)
	}
	inc, found, err := lockOpenIncident(ctx, tx, a.GroupKey)
	if err != nil || !found || inc.ID != a.IncidentID {
		return err
	}
	var episodeID, cycleID int64
	err = tx.QueryRow(ctx, `SELECT e.id, c.id FROM incident_alerts a
		JOIN incident_alert_generations g USING (incident_id, fingerprint, starts_at)
		JOIN incident_episodes e ON e.id = g.episode_id AND e.incident_id = a.incident_id
		JOIN incident_alert_cycles c ON c.incident_id = a.incident_id
		WHERE a.incident_id = $1 AND a.fingerprint = $2 AND a.starts_at = $3
		  AND a.status = 'resolved' AND a.reconciled_at = $4 AND g.reconciled_at = $4 AND g.ends_at = $4
		  AND g.resolved_received_at IS NULL AND g.superseded_at IS NULL AND e.ended_by IS DISTINCT FROM 'manual'
		  AND NOT EXISTS (SELECT 1 FROM incident_episodes n WHERE n.incident_id = $1 AND n.id > e.id)
		  AND NOT EXISTS (SELECT 1 FROM incidents n WHERE n.group_key = $5 AND n.started_at > $6)
		ORDER BY c.id DESC LIMIT 1 FOR UPDATE OF c`,
		a.IncidentID, a.Fingerprint, a.StartsAt, a.ReconciledAt, a.GroupKey, inc.StartedAt).Scan(&episodeID, &cycleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock inferred recovery: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE incident_alert_generations SET ends_at = NULL, reconciled_at = NULL
		WHERE incident_id = $1 AND fingerprint = $2 AND starts_at = $3`, inc.ID, a.Fingerprint, a.StartsAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE incident_alerts SET status = 'firing', reconciled_at = NULL,
		suppressed_at = CASE WHEN $3 THEN statement_timestamp() END,
		silenced_by = COALESCE($4::text[], '{}'), inhibited_by = COALESCE($5::text[], '{}')
		WHERE incident_id = $1 AND fingerprint = $2`, inc.ID, a.Fingerprint, state.State == "suppressed", state.SilencedBy, state.InhibitedBy); err != nil {
		return err
	}

	detail := map[string]any{
		"fingerprint": a.Fingerprint, "starts_at": a.StartsAt.UTC().Format(time.RFC3339Nano),
		"episode_id": episodeID, "cycle_id": cycleID, "reconciled_at": a.ReconciledAt.UTC(),
		"confirmed_at": at, "source": "alertmanager_all_members", "state": state.State,
	}
	if _, err := tx.Exec(ctx, `UPDATE incident_timeline t
		SET code = $2, at = $3, observed_at = clock_timestamp(), params = t.params || $4::jsonb,
		    previous_versions = `+saveTimelineVersion+`
		WHERE incident_id = $1 AND code = $5 AND params->>'fingerprint' = $6 AND params->>'starts_at' = $7`,
		inc.ID, TimelineAlertReconciliationRetracted, at, detail, TimelineAlertReconciled, a.Fingerprint, detail["starts_at"]); err != nil {
		return err
	}
	restoreCycle := inc.Status == StatusResolved
	if restoreCycle {
		// The same generation never stopped firing. Reuse its episode and card even
		// if the stability window passed, without triggering a second opening or count.
		var previous string
		err := tx.QueryRow(ctx, `UPDATE incident_timeline t
			SET code = $2, at = $3, observed_at = clock_timestamp(), params = t.params || $4::jsonb,
			    previous_versions = `+saveTimelineVersion+`
			WHERE incident_id = $1 AND code IN ($5, $6) AND params->>'episode_id' = $7::bigint::text
			RETURNING COALESCE(params->>'previous_status', '')`,
			inc.ID, TimelineAutoReconciliationRetracted, at, detail, TimelineAutoReconciled, TimelineAutoResolved, episodeID).Scan(&previous)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		inc.Status = StatusFiring
		if previous == StatusAcknowledged {
			inc.Status = StatusAcknowledged
		}
		if _, err := tx.Exec(ctx, `UPDATE incident_episodes SET ended_at = NULL, ended_by = NULL WHERE id = $1`, episodeID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE incident_alert_cycles SET status = 'firing', resolve_after = NULL, resolved_at = NULL
			WHERE id = $1`, cycleID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE incidents SET status = $2, resolved_at = NULL, last_seen_at = statement_timestamp()
		WHERE id = $1`, inc.ID, inc.Status); err != nil {
		return err
	}
	if restoreCycle {
		card, err := CardIncident(ctx, tx, inc.ID, cycleID)
		if err != nil {
			return err
		}
		if err := s.emit(ctx, tx, []Change{{Kind: ChangeCycleRecoveryRetracted, Incident: card, Cycle: card.Activity}}); err != nil {
			return err
		}
	}
	return auth.AuditDetailIn(ctx, tx, "system", "incident.reconciliation_retracted", fmt.Sprintf("incident:%d", inc.ID), detail)
}
