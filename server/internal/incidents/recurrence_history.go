package incidents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// A previously backfilled interval can receive more than one generation.
// Only extend a quiet interval we created ourselves. A sent, manually handled
// or reviewed incident is not a scratch record for late observations.
func (r *ingestRun) joinPastRecurrence(ctx context.Context, alert webhookAlert) (bool, error) {
	var id, episode, cycle int64
	var labels map[string]string
	var ended time.Time
	err := r.tx.QueryRow(ctx, `SELECT i.id, e.id, c.id, i.labels, GREATEST(e.ended_at,$4)
		FROM incidents i JOIN incident_episodes e ON e.incident_id=i.id
		JOIN incident_alert_cycles c ON c.incident_id=i.id
		WHERE i.group_key=$1 AND i.status='resolved' AND i.id<>$2 AND c.quiet AND c.status='resolved'
		  AND e.ended_by='alert' AND e.started_at<=$5 AND e.ended_at>=$3
		  AND EXISTS (SELECT 1 FROM incident_timeline t WHERE t.incident_id=i.id AND t.code=$6)
		  AND NOT EXISTS (SELECT 1 FROM incident_timeline t WHERE t.incident_id=i.id AND t.kind='human')
		  AND NOT EXISTS (SELECT 1 FROM postmortems p WHERE p.incident_id=i.id)
		ORDER BY e.started_at DESC LIMIT 1 FOR NO KEY UPDATE OF i,e,c`,
		r.group.key, r.inc.ID, alert.StartsAt.Add(-r.s.fusion.Window), alert.EndsAt,
		alert.EndsAt.Add(r.s.fusion.Window), TimelineWindowCorrected).Scan(&id, &episode, &cycle, &labels, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock backfilled incident: %w", err)
	}
	kind, _, err := classifyFiring(ctx, r.tx, id, alert)
	if err != nil {
		return false, err
	}
	var snapshot any
	if kind == firingStale {
		// A newer generation already owns the fingerprint's display row.
		snapshot = map[string]any{"labels": alert.Labels, "annotations": alert.Annotations}
	} else {
		if err := upsertFiringAlert(ctx, r.tx, id, alert); err != nil {
			return false, err
		}
		if _, err := resolveAlert(ctx, r.tx, id, alert); err != nil {
			return false, err
		}
	}
	if _, err := r.tx.Exec(ctx, `INSERT INTO incident_alert_generations
		(incident_id, fingerprint, starts_at, ends_at, episode_id, resolved_received_at, cycle_id, alert_snapshot)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, alert.Fingerprint, alert.StartsAt, alert.EndsAt, episode, r.received, cycle, snapshot); err != nil {
		return false, fmt.Errorf("append historical generation: %w", err)
	}
	gens, err := r.recurrenceFacts(ctx, id, time.Time{})
	if err != nil {
		return false, err
	}
	past := r.recurrenceIncident(gens, labels)
	past.ID, past.Status, past.ResolvedAt = id, StatusResolved, &ended
	if err := r.saveRecurrence(ctx, past); err != nil {
		return false, err
	}
	if err := r.s.LockGroupsIn(ctx, r.tx); err != nil {
		return false, err
	}
	if _, err := r.tx.Exec(ctx, `WITH episode AS (
			UPDATE incident_episodes SET started_at=LEAST(started_at,$2), ended_at=$3 WHERE id=$1
		), card AS (
			UPDATE incident_alert_cycles SET opened_at=LEAST(opened_at,$2), last_triggered_at=GREATEST(last_triggered_at,$2),
				resolved_at=$3, trigger_count=trigger_count+1 WHERE id=$4
		), corrected AS (
			UPDATE incident_timeline t SET at=$3, observed_at=$6, previous_versions=`+saveTimelineVersion+`
			WHERE t.id=(SELECT max(id) FROM incident_timeline WHERE incident_id=$5 AND code=$7) AND t.at<$3
		)
		UPDATE fault_groups SET started_at=LEAST(started_at,$2) WHERE id=(
			SELECT group_id FROM fault_group_members WHERE incident_id=$5)`, episode, alert.StartsAt, ended, cycle, id, r.received, TimelineAutoResolved); err != nil {
		return false, fmt.Errorf("extend backfilled interval: %w", err)
	}
	if err := addTimelineAt(ctx, r.tx, id, "alert", "", TimelineAlertFired, map[string]any{"alert": alert.name()},
		alert.Annotations["summary"], &alert.StartsAt, &r.received); err != nil {
		return false, err
	}
	if err := addTimelineAt(ctx, r.tx, id, "alert", "", TimelineAlertRecovered, map[string]any{"alert": alert.name()},
		"", &alert.EndsAt, &r.received); err != nil {
		return false, err
	}
	return true, auth.AuditDetailIn(ctx, r.tx, "system", "incident.window_corrected", fmt.Sprintf("incident:%d", id),
		map[string]any{"previous_incident_id": id, "next_incident_id": r.inc.ID, "reported_end": ended,
			"next_start": r.inc.StartedAt, "observed_at": r.received, "first_report": false, "attached_trigger_count": 1})
}

// recordPastRecurrence receives a complete historical generation after the
// later incident was already opened. No active state is changed.
func (r *ingestRun) recordPastRecurrence(ctx context.Context, alert webhookAlert) error {
	if joined, err := r.joinPastRecurrence(ctx, alert); err != nil || joined {
		return err
	}
	gens := []recurrenceGeneration{{webhookAlert: alert, received: r.received, recovered: &r.received, end: &alert.EndsAt}}
	past := r.recurrenceIncident(gens, r.payload.CommonLabels)
	past.Status, past.ResolvedAt = StatusResolved, &alert.EndsAt
	id, err := insertIncident(ctx, r.tx, past)
	if err != nil {
		return err
	}
	past.ID = id
	if err := startEpisode(ctx, r.tx, id, alert.StartsAt); err != nil {
		return err
	}
	if err := upsertFiringAlert(ctx, r.tx, id, alert); err != nil {
		return err
	}
	if err := addGeneration(ctx, r.tx, id, alert); err != nil {
		return err
	}
	if _, _, _, _, err := endGeneration(ctx, r.tx, id, alert, r.received); err != nil {
		return err
	}
	if _, err := resolveAlert(ctx, r.tx, id, alert); err != nil {
		return err
	}
	if err := endEpisode(ctx, r.tx, id, alert.EndsAt, endedByAlert); err != nil {
		return err
	}
	return r.publishRecurrence(ctx, past, gens, id, r.inc.ID, alert.EndsAt, r.inc.StartedAt)
}

// publishRecurrence opens a fresh cycle and first report only for a newly
// separated live incident. Completed intervals become quiet historical cards.
func (r *ingestRun) publishRecurrence(ctx context.Context, moved Incident, gens []recurrenceGeneration, previousID, nextID int64, ended, began time.Time) error {
	live := moved.Status == StatusFiring
	var hasRecovery bool
	var cycleID int64
	for i, g := range gens {
		code := TimelineAlertFired
		if i == 0 {
			code = TimelineAlertCreated
		}
		if err := addTimelineAt(ctx, r.tx, moved.ID, "alert", "", code, map[string]any{"alert": g.name()},
			g.Annotations["summary"], &g.StartsAt, &g.received); err != nil {
			return err
		}
		if g.recovered != nil && g.end != nil {
			if err := addTimelineAt(ctx, r.tx, moved.ID, "alert", "", TimelineAlertRecovered,
				map[string]any{"alert": g.name()}, "", g.end, g.recovered); err != nil {
				return err
			}
		}
		if g.reconciledAt != nil {
			// The reconciler must still be able to retract this exact inference,
			// including when the two alerts used to share a single episode.
			var transferred bool
			err := r.tx.QueryRow(ctx, `WITH moved AS (
				UPDATE incident_timeline t SET incident_id=$2,
					params=CASE WHEN t.code=$7 THEN t.params ELSE t.params ||
						jsonb_build_object('episode_id',g.episode_id,'previous_status','firing') END
				FROM incident_alert_generations g
				WHERE g.incident_id=$2 AND g.fingerprint=$3 AND g.starts_at=$4 AND t.incident_id=$1
				AND ((t.code=$7 AND t.params->>'fingerprint'=$3 AND t.params->>'starts_at'=$5)
					OR (t.code IN ($8,$9) AND t.params->>'episode_id'=$6::bigint::text))
				RETURNING t.code
			) SELECT EXISTS (SELECT 1 FROM moved WHERE code IN ($8,$9))`,
				previousID, moved.ID, g.Fingerprint, g.StartsAt, g.StartsAt.UTC().Format(time.RFC3339Nano), g.episode,
				TimelineAlertReconciled, TimelineAutoReconciled, TimelineAutoResolved).Scan(&transferred)
			if err != nil {
				return fmt.Errorf("retain recurrence reconciliation: %w", err)
			}
			hasRecovery = hasRecovery || transferred && g.episode == gens[len(gens)-1].episode
		}
	}
	if live {
		if err := r.s.fuse(ctx, r.tx, r.f, moved.ID, false); err != nil {
			return err
		}
		inc, err := getIncident(ctx, r.tx, moved.ID)
		if err != nil {
			return err
		}
		r.changes = append(r.changes, Change{Kind: ChangeCreated, Incident: inc})
		r.changes, err = r.s.recordCycleTriggers(ctx, r.tx, moved.ID, Incident{}, moved.AlertCount, false, r.changes)
		if err != nil {
			return err
		}
		cycleID = r.changes[len(r.changes)-1].Cycle.ID
	} else {
		if err := r.s.LockGroupsIn(ctx, r.tx); err != nil {
			return err
		}
		if _, err := r.s.newGroup(ctx, r.tx, r.f, moved.ID, SourceAuto, "", moved.StartedAt); err != nil {
			return err
		}
		if err := r.tx.QueryRow(ctx, `INSERT INTO incident_alert_cycles
			(incident_id,status,trigger_count,opened_at,last_triggered_at,resolved_at,quiet)
			VALUES ($1,'resolved',$2,$3,$4,$5,true) RETURNING id`, moved.ID, moved.AlertCount, moved.StartedAt,
			gens[len(gens)-1].StartsAt, moved.ResolvedAt).Scan(&cycleID); err != nil {
			return fmt.Errorf("record historical alert cycle: %w", err)
		}
		if !hasRecovery {
			if err := addTimelineAt(ctx, r.tx, moved.ID, "system", "", TimelineAutoResolved, nil, "", moved.ResolvedAt, &r.received); err != nil {
				return err
			}
		}
	}
	if _, err := r.tx.Exec(ctx, `UPDATE incident_alert_generations SET cycle_id=$2 WHERE incident_id=$1`, moved.ID, cycleID); err != nil {
		return fmt.Errorf("bind separated alert cycle: %w", err)
	}
	for _, link := range [][2]int64{{previousID, nextID}, {nextID, previousID}} {
		if err := addTimelineAt(ctx, r.tx, link[0], "system", "", TimelineWindowCorrected,
			map[string]any{"other_incident_id": link[1]}, "", nil, &r.received); err != nil {
			return err
		}
	}
	return auth.AuditDetailIn(ctx, r.tx, "system", "incident.window_corrected", fmt.Sprintf("incident:%d", moved.ID),
		map[string]any{"previous_incident_id": previousID, "next_incident_id": nextID, "reported_end": ended,
			"next_start": began, "observed_at": r.received, "first_report": live, "cycle_id": cycleID, "detached_trigger_count": moved.AlertCount})
}
