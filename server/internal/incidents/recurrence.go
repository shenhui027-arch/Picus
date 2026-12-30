package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// A generation's alert is either still the current row for its fingerprint
// or the snapshot taken just before that row was overwritten.
type recurrenceGeneration struct {
	webhookAlert
	episode   int64
	cycle     int64
	pending   bool
	received  time.Time
	recovered *time.Time
	end       *time.Time // a reported end, or the upper bound from a subsequent start
}

type recurrenceGap struct {
	index int
	end   time.Time
}

// The existence check keeps ordinary recoveries off the history-reading path.
func (r *ingestRun) recurrenceFacts(ctx context.Context, id int64, reportedEnd time.Time) ([]recurrenceGeneration, error) {
	var cutoff *time.Time
	if !reportedEnd.IsZero() {
		at := reportedEnd.Add(r.s.fusion.Window)
		cutoff = &at
	}
	rows, err := r.tx.Query(ctx, `SELECT g.fingerprint, g.starts_at, g.received_at, g.resolved_received_at,
		CASE WHEN g.resolved_received_at IS NOT NULL AND g.ends_at <> g.resolved_received_at THEN g.ends_at
		     WHEN g.ends_at IS NULL THEN g.superseded_at END,
		COALESCE(e.id, 0), COALESCE(g.cycle_id,0), g.cycle_id IS NULL AND g.received_at=transaction_timestamp(),
		CASE WHEN g.resolved_received_at IS NULL THEN g.reconciled_at END,
		COALESCE(a.labels, g.alert_snapshot->'labels'), COALESCE(a.annotations, g.alert_snapshot->'annotations')
		FROM incident_alert_generations g
		LEFT JOIN incident_episodes e ON e.id = g.episode_id AND e.incident_id = g.incident_id
		LEFT JOIN incident_alerts a ON (a.incident_id, a.fingerprint, a.starts_at) = (g.incident_id, g.fingerprint, g.starts_at)
		WHERE g.incident_id = $1 AND ($2::timestamptz IS NULL OR EXISTS (
			SELECT 1 FROM incident_alert_generations WHERE incident_id = $1 AND starts_at > $2))
		ORDER BY g.starts_at, g.fingerprint`, id, cutoff)
	if err != nil {
		return nil, fmt.Errorf("read recurrence generations: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (recurrenceGeneration, error) {
		var g recurrenceGeneration
		err := row.Scan(&g.Fingerprint, &g.StartsAt, &g.received, &g.recovered, &g.end, &g.episode, &g.cycle, &g.pending,
			&g.reconciledAt, &g.Labels, &g.Annotations)
		return g, err
	})
}

// All earlier alerts must have ended. An unbounded member blocks every
// subsequent gap until its own recovery arrives.
func recurrenceGaps(gens []recurrenceGeneration, window time.Duration) []recurrenceGap {
	var gaps []recurrenceGap
	var through time.Time
	for i, g := range gens {
		if g.StartsAt.IsZero() || g.StartsAt.After(g.received.Add(clockSkew)) {
			return nil
		}
		if i > 0 && g.StartsAt.Sub(through) > window {
			gaps = append(gaps, recurrenceGap{i, through})
		}
		if g.end == nil || g.end.Before(g.StartsAt) {
			break
		}
		if g.end.After(through) {
			through = *g.end
		}
	}
	return gaps
}

// Compare a late end with the stored facts before changing a human decision.
// Only a proven gap is deferred. Ordinary recoveries still clear firing alerts
// on a manually resolved incident.
func (r *ingestRun) protectRecurrence(ctx context.Context, id int64, alert webhookAlert) (bool, error) {
	if !alert.reportedTimes(r.received) {
		return false, nil
	}
	end := alert.EndsAt.Truncate(time.Microsecond)
	var reason string
	err := r.tx.QueryRow(ctx, `SELECT COALESCE((SELECT CASE
		WHEN i.status='closed' THEN 'closed'
		WHEN EXISTS (SELECT 1 FROM postmortems p WHERE p.incident_id=i.id) THEN 'postmortem'
		WHEN EXISTS (SELECT 1 FROM incident_episodes e WHERE e.incident_id=i.id AND ended_by='manual') THEN 'manual'
		END FROM incidents i JOIN incident_alert_generations g ON g.incident_id=i.id
		WHERE i.id=$1 AND g.fingerprint=$2 AND g.starts_at=$3 AND g.resolved_received_at IS NULL
		AND EXISTS (SELECT 1 FROM incident_alert_generations WHERE incident_id=$1 AND starts_at>$4)), '')`,
		id, alert.Fingerprint, alert.StartsAt, end.Add(r.s.fusion.Window)).Scan(&reason)
	if err != nil || reason == "" {
		return false, err
	}
	gens, err := r.recurrenceFacts(ctx, id, end)
	if err != nil {
		return false, err
	}
	for i, g := range gens {
		if g.Fingerprint == alert.Fingerprint && g.StartsAt.Equal(alert.StartsAt.Truncate(time.Microsecond)) {
			gens[i].end = &end
			break
		}
	}
	if gaps := recurrenceGaps(gens, r.s.fusion.Window); len(gaps) != 0 {
		return true, r.deferRecurrence(ctx, id, reason, gaps[0].end, gens[gaps[0].index].StartsAt)
	}
	return false, nil
}

func (r *ingestRun) deferRecurrence(ctx context.Context, id int64, reason string, ended, began time.Time) error {
	target := fmt.Sprintf("incident:%d", id)
	detail := map[string]any{"reason": reason, "reported_end": ended.UTC(), "next_start": began.UTC()}
	var recorded bool
	err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE target=$1
		AND action='incident.window_correction_deferred' AND detail @> $2::jsonb)`, target, detail).Scan(&recorded)
	if err != nil || recorded {
		return err
	}
	detail["observed_at"] = r.received
	return auth.AuditDetailIn(ctx, r.tx, "system", "incident.window_correction_deferred", target, detail)
}

// correctRecurrence runs under the same group and incident locks as ingestion.
func (r *ingestRun) correctRecurrence(ctx context.Context, reportedEnd time.Time) error {
	gens, err := r.recurrenceFacts(ctx, r.inc.ID, reportedEnd)
	if err != nil || len(gens) < 2 {
		return err
	}
	gaps := recurrenceGaps(gens, r.s.fusion.Window)
	if len(gaps) == 0 {
		return nil
	}
	source, err := getIncident(ctx, r.tx, r.inc.ID)
	if err != nil {
		return err
	}
	// Multiple cards may already have separate first reports, replies or
	// human actions. Never reparent those references or issue another first
	// report. A legacy generation can be attributed only to a sole card.
	var legacy bool
	for i := range gens {
		g := &gens[i]
		legacy = legacy || g.cycle == 0 && !g.pending
		if g.Labels == nil {
			// Pre-snapshot history can only be restored from this exact generation.
			for _, a := range r.group.alerts {
				if a.Fingerprint == g.Fingerprint && a.StartsAt.Truncate(time.Microsecond).Equal(g.StartsAt) {
					g.Labels, g.Annotations = a.Labels, a.Annotations
					break
				}
			}
		}
		if g.episode == 0 || g.Labels == nil || source.AlertCount != len(gens) {
			return r.deferRecurrence(ctx, source.ID, "incomplete_history", gaps[0].end, gens[gaps[0].index].StartsAt)
		}
	}
	if legacy {
		var sole int64
		if err := r.tx.QueryRow(ctx, `SELECT CASE WHEN count(*)=1 THEN min(id) ELSE 0 END
			FROM incident_alert_cycles WHERE incident_id=$1`, source.ID).Scan(&sole); err != nil {
			return err
		}
		if sole == 0 {
			return r.deferRecurrence(ctx, source.ID, "incomplete_history", gaps[0].end, gens[gaps[0].index].StartsAt)
		}
		for i := range gens {
			if !gens[i].pending {
				gens[i].cycle = sole
			}
		}
	}
	for _, gap := range gaps {
		retained, detached := gens[:gap.index], gens[gap.index:]
		if !source.StartedAt.Before(detached[0].StartsAt) {
			retained, detached = detached, retained
		}
		if !sharedRecurrenceCycle(retained, detached) {
			return r.deferRecurrence(ctx, source.ID, "independent_cycle", gap.end, gens[gap.index].StartsAt)
		}
	}
	if r.recovered && source.FiringCount == 0 && (source.Status == StatusFiring || source.Status == StatusAcknowledged) {
		r.inc = source
		if err := r.endRound(ctx); err != nil {
			return err
		}
		source = r.inc
	}
	r.recovered = false
	// Detach the newest interval first so an already finished middle interval
	// never briefly becomes active or queues an investigation.
	stage := r
	for i := len(gaps) - 1; i >= 0; i-- {
		gap := gaps[i]
		if i < len(gaps)-1 {
			// The previous cut may have given this prefix a new incident,
			// episode and card. Its pending changes belong to the live tail.
			stage = &ingestRun{s: r.s, tx: r.tx, f: r.f, group: r.group, inc: source, received: r.received}
			gens, err = r.recurrenceFacts(ctx, source.ID, time.Time{})
			if err != nil {
				return err
			}
		}
		var next Incident
		source, next, err = stage.splitRecurrence(ctx, source, gens[:gap.index], gens[gap.index:], gap.end)
		if err != nil {
			return err
		}
		if i == len(gaps)-1 {
			r.inc = next
		}
	}
	return nil
}

func sharedRecurrenceCycle(retained, detached []recurrenceGeneration) bool {
	var cycle int64
	for _, g := range detached {
		if g.cycle != 0 {
			if cycle != 0 && cycle != g.cycle {
				return false
			}
			cycle = g.cycle
		}
	}
	if cycle == 0 {
		return true // a new interval in the current body, not notified yet
	}
	for _, g := range retained {
		if g.cycle == cycle {
			return true
		}
	}
	return false
}

// recurrenceIncident reconstructs the title and severity of the last episode,
// while the incident's start and trigger count cover every episode it owns.
func (r *ingestRun) recurrenceIncident(gens []recurrenceGeneration, shared map[string]string) Incident {
	var alerts []webhookAlert
	for _, g := range gens {
		if g.episode == gens[len(gens)-1].episode {
			alerts = append(alerts, g.webhookAlert)
		}
	}
	first, highest := alerts[0], alerts[0]
	for _, a := range alerts[1:] {
		if a.severity() < highest.severity() {
			highest = a
		}
	}
	if r.group.object.Kind != "" {
		shared = commonLabels(alerts)
	}
	title, translation := (webhookPayload{}).incidentTitle(r.group, first)
	return Incident{
		GroupKey: r.group.key, Rule: r.group.rule, ObjectKind: r.group.object.Kind, Object: r.group.object.Name,
		Title: title, TitleTranslation: translation, Description: first.Annotations["description"],
		Severity: highest.severity(), Service: first.service(), Labels: openingLabels(shared, highest),
		StartedAt: gens[0].StartsAt, AlertCount: len(gens),
	}
}

func (r *ingestRun) saveRecurrence(ctx context.Context, inc Incident) error {
	_, err := r.tx.Exec(ctx, `UPDATE incidents SET status=$2, resolved_at=$3, alert_count=$4,
		severity=$5, labels=$6, title=$7, title_key=$8, title_params=COALESCE($9::jsonb,'{}'),
		description=$10, started_at=$11 WHERE id=$1`, inc.ID, inc.Status, inc.ResolvedAt,
		inc.AlertCount, inc.Severity, inc.Labels, inc.Title, inc.TitleKey, inc.TitleParams, inc.Description, inc.StartedAt)
	if err != nil {
		return fmt.Errorf("restore incident interval: %w", err)
	}
	return nil
}

// The original incident stays with the firing that opened it. This also covers
// the reverse order: a previously unknown older fingerprint joined an already
// active incident before its own end made the separation apparent.
func (r *ingestRun) splitRecurrence(ctx context.Context, source Incident, previous, next []recurrenceGeneration, ended time.Time) (Incident, Incident, error) {
	past := r.recurrenceIncident(previous, source.Labels)
	past.Status, past.ResolvedAt = StatusResolved, &ended
	current := r.recurrenceIncident(next, source.Labels)
	current.Status, current.ResolvedAt = source.Status, source.ResolvedAt
	if current.Status == StatusResolved {
		var latest *time.Time
		for _, g := range next {
			if g.end == nil {
				latest = nil
				break
			}
			if latest == nil || g.end.After(*latest) {
				latest = g.end
			}
		}
		if latest != nil {
			current.ResolvedAt = latest
		}
	}
	movingPast := !source.StartedAt.Before(current.StartedAt)
	stay, moved, detached := &past, &current, next
	if movingPast {
		stay, moved, detached = &current, &past, previous
	} else if current.Status == StatusAcknowledged {
		current.Status = StatusFiring // human ownership stays with its original incident
	}
	stay.ID = source.ID
	if err := r.saveRecurrence(ctx, *stay); err != nil {
		return Incident{}, Incident{}, err
	}
	var err error
	moved.ID, err = insertIncident(ctx, r.tx, *moved)
	if err != nil {
		return Incident{}, Incident{}, err
	}
	if err := r.moveRecurrence(ctx, source.ID, moved.ID, previous, next, movingPast); err != nil {
		return Incident{}, Incident{}, err
	}
	// The new card already counts all its generations. Pending triggers have
	// not touched the original card yet. Only keep those that still belong to
	// the original, live incident when a historical prefix was detached.
	counted := moved.AlertCount - r.newTriggers
	r.newTriggers = 0
	if movingPast && current.Status != StatusResolved {
		for _, g := range next {
			if g.pending {
				r.newTriggers++
			}
		}
	}
	counted += r.newTriggers
	if r.newTriggers == 0 {
		r.changeKind = ""
	}
	var sharedCycle int64
	for _, g := range detached {
		if g.cycle != 0 {
			sharedCycle = g.cycle
			break
		}
	}
	if _, err := r.tx.Exec(ctx, `UPDATE incident_alert_cycles SET trigger_count=trigger_count-$2
		WHERE id=$1 AND trigger_count>$2`, sharedCycle, counted); err != nil {
		return Incident{}, Incident{}, fmt.Errorf("correct alert cycle count: %w", err)
	}
	if !movingPast && (source.Status != StatusResolved || previous[len(previous)-1].episode == next[0].episode) {
		if err := addTimelineAt(ctx, r.tx, source.ID, "system", "", TimelineAutoResolved, nil, "", &ended, &r.received); err != nil {
			return Incident{}, Incident{}, err
		}
	}
	if !movingPast && source.Status != StatusResolved {
		if err := r.s.startCycleResolution(ctx, r.tx, source.ID, false, false); err != nil {
			return Incident{}, Incident{}, err
		}
		resolved, err := getIncident(ctx, r.tx, source.ID)
		if err != nil {
			return Incident{}, Incident{}, err
		}
		r.changes = append(r.changes, Change{Kind: ChangeResolved, Incident: resolved})
	}
	if err := r.publishRecurrence(ctx, *moved, detached, past.ID, current.ID, ended, current.StartedAt); err != nil {
		return Incident{}, Incident{}, err
	}
	return past, current, nil
}

// moveRecurrence reassigns the stored facts, including receipt times and
// suppression state. It never replays an alert under a different fingerprint.
func (r *ingestRun) moveRecurrence(ctx context.Context, from, to int64, previous, next []recurrenceGeneration, movingPast bool) error {
	began := next[0].StartsAt
	for _, table := range []string{"incident_alert_generations", "incident_alerts"} {
		if _, err := r.tx.Exec(ctx, `UPDATE `+table+` SET incident_id=$2 WHERE incident_id=$1 AND (starts_at < $3)=$4`,
			from, to, began, movingPast); err != nil {
			return fmt.Errorf("move %s to corrected incident: %w", table, err)
		}
	}
	pastID := from
	if movingPast {
		pastID = to
	}
	// When an episode straddles the gap, give the finished prefix a new
	// episode. This preserves ID order among the later incident's episodes.
	priorEpisodes := map[int64]bool{}
	for _, g := range previous {
		priorEpisodes[g.episode] = true
	}
	for _, g := range next {
		if !priorEpisodes[g.episode] {
			continue
		}
		delete(priorEpisodes, g.episode)
		if _, err := r.tx.Exec(ctx, `WITH prefix AS (
			INSERT INTO incident_episodes (incident_id,group_key,started_at,ended_at,ended_by)
			SELECT $1,$2,min(starts_at),max(COALESCE(ends_at,superseded_at)),'alert'
			FROM incident_alert_generations WHERE incident_id=$1 AND episode_id=$3 RETURNING id
		), assigned AS (
			UPDATE incident_alert_generations SET episode_id=prefix.id FROM prefix
			WHERE incident_id=$1 AND episode_id=$3
		)
		UPDATE incident_episodes SET started_at=$4 WHERE id=$3`, pastID, r.group.key, g.episode, g.StartsAt); err != nil {
			return fmt.Errorf("separate shared episode: %w", err)
		}
	}
	if _, err := r.tx.Exec(ctx, `UPDATE incident_episodes e SET incident_id=$2 WHERE e.incident_id=$1 AND EXISTS (
		SELECT 1 FROM incident_alert_generations g WHERE g.episode_id=e.id AND g.incident_id=$2)`, from, to); err != nil {
		return fmt.Errorf("move separate episodes: %w", err)
	}
	// The latest row of a recurring fingerprint now belongs to the new
	// interval. Restore the last row of its predecessor from the saved facts.
	recurring := map[string]bool{}
	for _, g := range next {
		recurring[g.Fingerprint] = true
	}
	for i := len(previous) - 1; i >= 0; i-- {
		g := previous[i]
		if !recurring[g.Fingerprint] {
			continue
		}
		delete(recurring, g.Fingerprint)
		if _, err := r.tx.Exec(ctx, `INSERT INTO incident_alerts (incident_id,fingerprint,starts_at,status,labels,annotations,reconciled_at)
			SELECT $1,$2,$3,'resolved',$4,$5,reconciled_at FROM incident_alert_generations
			WHERE incident_id=$1 AND fingerprint=$2 AND starts_at=$3 ON CONFLICT DO NOTHING`, pastID, g.Fingerprint, g.StartsAt, g.Labels, g.Annotations); err != nil {
			return fmt.Errorf("restore previous alert: %w", err)
		}
	}
	return nil
}
