package incidents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// db is what both the pool and a transaction offer.
type db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var errNotFound = errors.New("incident not found")

const fullySuppressed = `(EXISTS (SELECT 1 FROM incident_alerts a
	WHERE a.incident_id = i.id AND a.status = 'firing' AND a.suppressed_at IS NOT NULL)
	AND NOT EXISTS (SELECT 1 FROM incident_alerts a
	WHERE a.incident_id = i.id AND a.status = 'firing' AND a.suppressed_at IS NULL))`

// SuppressedIncidentIDsSQL selects the incident IDs whose firing alerts are all suppressed.
const SuppressedIncidentIDsSQL = `SELECT i.id FROM incidents i WHERE ` + fullySuppressed

const silenceIDs = `ARRAY(SELECT DISTINCT silence.id FROM incident_alerts a
	CROSS JOIN LATERAL unnest(a.silenced_by) AS silence(id)
	WHERE a.incident_id = i.id AND a.status = 'firing' ORDER BY silence.id)`

// AlertsSuppressed reports whether an incident has firing alerts and all of them are suppressed.
func AlertsSuppressed(ctx context.Context, q db, incidentID int64) (bool, error) {
	var suppressed bool
	err := q.QueryRow(ctx, `SELECT EXISTS (`+SuppressedIncidentIDsSQL+` AND i.id = $1)`, incidentID).Scan(&suppressed)
	return suppressed, err
}

const incidentColumnsBeforeFiringCount = `i.id, i.group_key, i.title, i.description, i.severity, i.status, i.service,
	i.assignee, i.assignee_name, i.labels, i.alert_count, `
const incidentColumnsAfterFiringCount = `, i.started_at, i.last_seen_at, i.resolved_at, i.closed_at, i.rule, i.object_kind, i.object,
	COALESCE((SELECT m.group_id FROM fault_group_members m WHERE m.incident_id = i.id), 0), i.title_key, i.title_params,
	` + fullySuppressed + `, ` + silenceIDs
const incidentColumns = incidentColumnsBeforeFiringCount +
	`(SELECT count(*) FROM incident_alerts a WHERE a.incident_id = i.id AND a.status = 'firing')` + incidentColumnsAfterFiringCount

func scanIncident(row pgx.Row) (Incident, error) {
	var inc Incident
	err := row.Scan(&inc.ID, &inc.GroupKey, &inc.Title, &inc.Description, &inc.Severity, &inc.Status, &inc.Service,
		&inc.Assignee, &inc.AssigneeName, &inc.Labels, &inc.AlertCount, &inc.FiringCount,
		&inc.StartedAt, &inc.LastSeenAt, &inc.ResolvedAt, &inc.ClosedAt, &inc.Rule, &inc.ObjectKind, &inc.Object, &inc.GroupID,
		&inc.TitleKey, &inc.TitleParams, &inc.Suppressed, &inc.SilencedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, errNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("scan incident: %w", err)
	}
	if inc.Labels == nil {
		inc.Labels = map[string]string{}
	}
	if inc.TitleKey == "" {
		inc.TitleTranslation = builtinAlertTitle(cmp.Or(inc.Rule, inc.Labels["alertname"]), inc.Labels)
	}
	return inc, nil
}

func getIncident(ctx context.Context, q db, id int64) (Incident, error) {
	return scanIncident(q.QueryRow(ctx, `SELECT `+incidentColumns+` FROM incidents i WHERE i.id = $1`, id))
}

// lockIncident loads an incident and holds its row until the transaction ends.
func lockIncident(ctx context.Context, tx pgx.Tx, id int64) (Incident, error) {
	return scanIncident(tx.QueryRow(ctx, `SELECT `+incidentColumns+` FROM incidents i WHERE i.id = $1 FOR NO KEY UPDATE`, id))
}

// A late recovery can insert an older incident after the latest one.
func lockOpenIncident(ctx context.Context, tx pgx.Tx, groupKey string) (inc Incident, found bool, err error) {
	inc, err = scanIncident(tx.QueryRow(ctx,
		`SELECT `+incidentColumns+` FROM incidents i WHERE i.group_key = $1 AND i.status IN ('firing', 'acknowledged', 'resolved')
		 ORDER BY (i.status = 'resolved'), i.started_at DESC, i.id DESC LIMIT 1 FOR NO KEY UPDATE`, groupKey))
	if errors.Is(err, errNotFound) {
		return Incident{}, false, nil
	}
	return inc, err == nil, err
}

type listFilter struct {
	statuses   []string // nil means any
	severities []string // nil means any
	limit      int
	offset     int
}

func listIncidents(ctx context.Context, q db, f listFilter) ([]Incident, int, error) {
	const where = ` FROM incidents i WHERE ($1::text[] IS NULL OR i.status = ANY($1)) AND ($2::text[] IS NULL OR i.severity = ANY($2))`
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*)`+where, f.statuses, f.severities).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count incidents: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT `+incidentColumns+where+` ORDER BY i.started_at DESC, i.id DESC LIMIT $3 OFFSET $4`,
		f.statuses, f.severities, f.limit, f.offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list incidents: %w", err)
	}
	defer rows.Close()
	items := []Incident{}
	for rows.Next() {
		inc, err := scanIncident(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, inc)
	}
	return items, total, rows.Err()
}

const maxTimelineEntries = 500

func listTimeline(ctx context.Context, q db, incidentID int64) ([]TimelineEntry, error) {
	rows, err := q.Query(ctx,
		`SELECT id, at, kind, actor, code, params, text, observed_at, previous_versions
		 FROM incident_timeline WHERE incident_id = $1 ORDER BY id DESC LIMIT $2`, incidentID, maxTimelineEntries)
	if err != nil {
		return nil, fmt.Errorf("list timeline: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (TimelineEntry, error) {
		var e TimelineEntry
		err := row.Scan(&e.ID, &e.At, &e.Kind, &e.Actor, &e.Code, &e.Params, &e.Text, &e.ObservedAt, &e.PreviousVersions)
		if len(e.Params) == 0 {
			e.Params = nil
		}
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("list timeline: %w", err)
	}
	if entries == nil {
		entries = []TimelineEntry{}
	}
	return entries, nil
}

// addTimeline writes a line the platform words: code is one of the Timeline* constants, params its
// parameters (nil for none), text what a person or monitoring wrote with it ("" for nothing).
func addTimeline(ctx context.Context, tx pgx.Tx, incidentID int64, kind, actor, code string, params map[string]any, text string) error {
	return addTimelineAt(ctx, tx, incidentID, kind, actor, code, params, text, nil, nil)
}

func addTimelineAt(ctx context.Context, tx pgx.Tx, incidentID int64, kind, actor, code string, params map[string]any, text string, at, observedAt *time.Time) error {
	if params == nil {
		params = map[string]any{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO incident_timeline (incident_id, kind, actor, code, params, text, at, observed_at)
		SELECT $1, $2, $3, $4, $5, $6, COALESCE($7, written.at), COALESCE($8, written.at)
		FROM (SELECT clock_timestamp() AS at) written`, incidentID, kind, actor, code, params, text, at, observedAt)
	if err != nil {
		return fmt.Errorf("add timeline entry: %w", err)
	}
	return nil
}

func createIncident(ctx context.Context, tx pgx.Tx, inc Incident) (int64, error) {
	inc.Status = StatusFiring
	id, err := insertIncident(ctx, tx, inc)
	if err != nil {
		return 0, err
	}
	return id, startEpisode(ctx, tx, id, inc.StartedAt)
}

// insertIncident also accepts a completed historical incident, without
// temporarily competing for the group's single active slot.
func insertIncident(ctx context.Context, tx pgx.Tx, inc Incident) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`INSERT INTO incidents (group_key, title, description, severity, status, service, labels, started_at, last_seen_at, rule, object_kind, object, title_key, title_params, resolved_at, alert_count)
		 VALUES ($1, $2, $3, $4, $13, $5, $6, $7, now(), $8, $9, $10, $11, COALESCE($12::jsonb, '{}'::jsonb), $14, $15) RETURNING id`,
		inc.GroupKey, inc.Title, inc.Description, inc.Severity, inc.Service, inc.Labels, inc.StartedAt, inc.Rule, inc.ObjectKind, inc.Object,
		inc.TitleKey, inc.TitleParams, inc.Status, inc.ResolvedAt, max(1, inc.AlertCount),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create incident: %w", err)
	}
	return id, nil
}

// startEpisode records that the incident started firing (it was opened or reopened) at began.
func startEpisode(ctx context.Context, tx pgx.Tx, id int64, began time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO incident_episodes (incident_id, group_key, started_at)
		SELECT id, group_key, $2 FROM incidents WHERE id = $1`, id, began)
	if err != nil {
		return fmt.Errorf("start episode: %w", err)
	}
	return nil
}

// How an episode ended: its alerts recovered, or a person resolved or closed the incident. Only the
// first says how long the condition lasted.
const (
	endedByAlert  = "alert"
	endedByManual = "manual"
)

// endEpisode records that the incident stopped firing (it recovered or was closed): at the end its
// alerts reported, else now. Both ends of an episode are the alerts' own times where known, so how
// long it lasted does not depend on how late the notifications came.
func endEpisode(ctx context.Context, tx pgx.Tx, id int64, at time.Time, by string) error {
	var end *time.Time
	if !at.IsZero() {
		end = &at
	}
	_, err := tx.Exec(ctx, `UPDATE incident_episodes SET ended_at = GREATEST(started_at, COALESCE($2, clock_timestamp())), ended_by = $3
		WHERE incident_id = $1 AND ended_at IS NULL`, id, end, by)
	if err != nil {
		return fmt.Errorf("end episode: %w", err)
	}
	return nil
}

// An older firing alone is stale. A complete interval before the current
// incident, however, can be a previously unseen generation of that same
// fingerprint. Closed incidents retain their original replay guard.
func historicalHasAlert(ctx context.Context, tx pgx.Tx, currentID int64, groupKey, fingerprint string, startsAt time.Time, completePast bool) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM incident_alerts a JOIN incidents i ON i.id = a.incident_id
		                 WHERE a.fingerprint = $1 AND a.starts_at >= $2
		                   AND (i.status = 'closed' OR (i.group_key = $3 AND i.id <> $4 AND i.status = 'resolved'
		                     AND (NOT $5 OR a.starts_at = $2 OR EXISTS (
		                       SELECT 1 FROM incident_alert_generations g
		                       WHERE g.incident_id = i.id AND g.fingerprint = $1 AND g.starts_at = $2)))))`,
		fingerprint, startsAt, groupKey, currentID, completePast).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("look up historical alert: %w", err)
	}
	return exists, nil
}

// A historical generation may still be waiting for the actual end after a
// reconciliation or a superseding firing. Closed incidents keep the existing
// reconciliation-only rule.
func lockHistoricalRecovery(ctx context.Context, tx pgx.Tx, currentID int64, groupKey string, alert webhookAlert) (int64, bool, error) {
	var id int64
	var readOnly bool
	err := tx.QueryRow(ctx, `SELECT i.id, i.status='closed' AND g.reconciled_at IS NULL
		FROM incident_alerts a JOIN incidents i ON i.id = a.incident_id
		JOIN incident_alert_generations g ON g.incident_id = a.incident_id AND g.fingerprint = a.fingerprint AND g.starts_at = $2
		WHERE a.fingerprint = $1 AND a.starts_at >= $2 AND g.resolved_received_at IS NULL
		AND (g.reconciled_at IS NOT NULL OR (i.status = 'resolved' AND g.ends_at IS NULL AND g.superseded_at IS NOT NULL)
		     OR (i.status='closed' AND i.group_key=$3 AND g.ends_at IS NULL))
		AND (i.status = 'closed' OR (i.group_key = $3 AND i.id <> $4 AND i.status = 'resolved'))
		ORDER BY (i.group_key = $3) DESC, i.id DESC LIMIT 1 FOR NO KEY UPDATE OF i`,
		alert.Fingerprint, alert.StartsAt, groupKey, currentID).Scan(&id, &readOnly)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("lock historical recovery: %w", err)
	}
	return id, readOnly, nil
}

// incidentRecoveredAt returns the latest episode's end, including recoveries received in this body
// before the episode has been finalized. An episode with any firing alert is still going on.
func incidentRecoveredAt(ctx context.Context, tx pgx.Tx, inc Incident) (at *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE((
		SELECT COALESCE(e.ended_at, CASE WHEN NOT EXISTS (
			SELECT 1 FROM incident_alerts a WHERE a.incident_id = $1 AND a.status = 'firing'
		) THEN GREATEST(e.started_at, (SELECT max(COALESCE(g.ends_at, g.superseded_at))
			FROM incident_alert_generations g WHERE g.episode_id = e.id)) END)
		FROM incident_episodes e WHERE e.incident_id = $1 ORDER BY e.id DESC LIMIT 1
	), $2::timestamptz)`, inc.ID, inc.ResolvedAt).Scan(&at)
	if err != nil {
		return nil, fmt.Errorf("load current episode end: %w", err)
	}
	return at, nil
}

// firingKind is how a firing notification relates to the alert already in the incident.
type firingKind int

const (
	firingNew    firingKind = iota // an unseen fingerprint, or a later startsAt: the alert fired again
	firingRepeat                   // Alertmanager re-sending the firing we have
	firingStale                    // an older firing delivered late
)

// classifyFiring treats only a later startsAt as a new firing. The same startsAt on an alert
// already resolved, or an earlier one, is a late delivery (retries reorder them) and must change
// nothing, or it would reopen a recovered incident. startsAt is compared in SQL so both sides
// share the database's microsecond precision. supersedes reports whether the older alert is still firing.
func classifyFiring(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) (kind firingKind, supersedes bool, err error) {
	err = tx.QueryRow(ctx,
		`SELECT CASE WHEN $3 > starts_at THEN $4::int WHEN $3 = starts_at AND status = 'firing' THEN $5::int ELSE $6::int END,
		        $3 > starts_at AND status = 'firing'
		   FROM incident_alerts WHERE incident_id = $1 AND fingerprint = $2`,
		incidentID, alert.Fingerprint, alert.StartsAt, firingNew, firingRepeat, firingStale).Scan(&kind, &supersedes)
	if errors.Is(err, pgx.ErrNoRows) {
		return firingNew, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("load alert: %w", err)
	}
	return kind, supersedes, nil
}

func upsertFiringAlert(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) error {
	_, err := tx.Exec(ctx,
		`WITH archived AS (
			UPDATE incident_alert_generations g
			SET alert_snapshot = jsonb_build_object('labels', a.labels, 'annotations', a.annotations)
			FROM incident_alerts a
			WHERE a.incident_id = $1 AND a.fingerprint = $2 AND a.starts_at < $5
			  AND (g.incident_id, g.fingerprint, g.starts_at) = (a.incident_id, a.fingerprint, a.starts_at)
		)
		INSERT INTO incident_alerts (incident_id, fingerprint, status, labels, annotations, starts_at)
		 VALUES ($1, $2, 'firing', $3, $4, $5)
		 ON CONFLICT (incident_id, fingerprint) DO UPDATE
		    SET status = 'firing', labels = EXCLUDED.labels, annotations = EXCLUDED.annotations,
		        starts_at = EXCLUDED.starts_at, reconciled_at = NULL, suppressed_at = NULL, silenced_by = '{}', inhibited_by = '{}'`,
		incidentID, alert.Fingerprint, alert.Labels, alert.Annotations, alert.StartsAt)
	if err != nil {
		return fmt.Errorf("save alert: %w", err)
	}
	return nil
}

// resolveAlert marks a firing alert resolved and reports whether it was firing. A recovery of an
// earlier firing, delivered after the alert fired again, says nothing about the newer firing and is ignored.
func resolveAlert(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) (bool, error) {
	tag, err := tx.Exec(ctx,
		`UPDATE incident_alerts SET status = 'resolved', reconciled_at = $4, suppressed_at = NULL, silenced_by = '{}', inhibited_by = '{}'
		  WHERE incident_id = $1 AND fingerprint = $2 AND status = 'firing' AND starts_at <= $3`,
		incidentID, alert.Fingerprint, alert.StartsAt, alert.reconciledAt)
	if err != nil {
		return false, fmt.Errorf("resolve alert: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func touchIncident(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE incidents SET last_seen_at = now() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("touch incident: %w", err)
	}
	return nil
}

// countFiring adds one firing to the incident, raises its severity if the alert is more severe,
// and reopens it when it was resolved. A reopened incident takes the title, description and severity
// of the alert that reopened it: the earlier episode's say nothing about this one.
func countFiring(ctx context.Context, tx pgx.Tx, id int64, severity, title, description string, translation TitleTranslation, severityLabel string) error {
	_, err := tx.Exec(ctx,
		`UPDATE incidents
		    SET alert_count = alert_count + 1, last_seen_at = now(),
		        severity = CASE WHEN status = 'resolved' THEN $2 ELSE LEAST(severity, $2) END,
		        labels = CASE WHEN status = 'resolved' OR $2 < severity THEN
		            CASE WHEN $7::text = '' THEN labels - 'severity' ELSE jsonb_set(labels, '{severity}', to_jsonb($7::text)) END
		            ELSE labels END,
		        title = CASE WHEN status = 'resolved' AND $3 <> '' THEN $3 ELSE title END,
		        description = CASE WHEN status = 'resolved' AND $4 <> '' THEN $4 ELSE description END,
		        title_key = CASE WHEN status = 'resolved' THEN $5 ELSE title_key END,
		        title_params = CASE WHEN status = 'resolved' THEN COALESCE($6::jsonb, '{}'::jsonb) ELSE title_params END,
		        status = CASE WHEN status = 'resolved' THEN 'firing' ELSE status END,
		        resolved_at = CASE WHEN status = 'resolved' THEN NULL ELSE resolved_at END
		  WHERE id = $1`, id, severity, title, description, translation.TitleKey, translation.TitleParams, severityLabel)
	if err != nil {
		return fmt.Errorf("count firing: %w", err)
	}
	return nil
}

func setStatus(ctx context.Context, tx pgx.Tx, id int64, status string) error {
	return setStatusAt(ctx, tx, id, status, nil)
}

func setStatusAt(ctx context.Context, tx pgx.Tx, id int64, status string, resolvedAt *time.Time) error {
	_, err := tx.Exec(ctx,
		`UPDATE incidents
		    SET status = $2,
		        resolved_at = CASE WHEN $2 = 'resolved' THEN COALESCE($3, now()) ELSE resolved_at END,
		        closed_at = CASE WHEN $2 = 'closed' THEN now() ELSE closed_at END
		  WHERE id = $1`, id, status, resolvedAt)
	if err != nil {
		return fmt.Errorf("set incident status: %w", err)
	}
	return nil
}

func setAssignee(ctx context.Context, tx pgx.Tx, id int64, status, username, displayName string) error {
	_, err := tx.Exec(ctx, `UPDATE incidents SET status = $2, assignee = $3, assignee_name = $4 WHERE id = $1`,
		id, status, username, displayName)
	if err != nil {
		return fmt.Errorf("set assignee: %w", err)
	}
	return nil
}

func openByAlertName(ctx context.Context, q db) (map[string][]IncidentRef, error) {
	rows, err := q.Query(ctx, `
		SELECT name, id, title, title_key, title_params, rule, labels FROM (
			SELECT names.name, i.id, i.title, i.title_key, i.title_params, i.rule, i.labels,
				row_number() OVER (PARTITION BY names.name ORDER BY i.started_at DESC, i.id DESC) AS n
			FROM incidents i
			JOIN LATERAL (
				SELECT DISTINCT a.labels->>'alertname' AS name FROM incident_alerts a
				WHERE a.incident_id = i.id AND a.status = 'firing' AND a.labels->>'alertname' <> ''
			) names ON true
			WHERE i.status <> 'closed'
		) ranked WHERE n <= 5 ORDER BY name, n`)
	if err != nil {
		return nil, fmt.Errorf("open incidents by alert name: %w", err)
	}
	defer rows.Close()
	out := map[string][]IncidentRef{}
	for rows.Next() {
		var name, rule string
		var ref IncidentRef
		var labels map[string]string
		if err := rows.Scan(&name, &ref.ID, &ref.Title, &ref.TitleKey, &ref.TitleParams, &rule, &labels); err != nil {
			return nil, fmt.Errorf("scan incident ref: %w", err)
		}
		if ref.TitleKey == "" {
			ref.TitleTranslation = builtinAlertTitle(cmp.Or(rule, labels["alertname"]), labels)
		}
		out[name] = append(out[name], ref)
	}
	return out, rows.Err()
}

// Generations: every firing of an alert an incident took in (incident_alert_generations). Their
// times are the alerts' own and decide what came first; when Picus received them is kept apart.

// addGeneration records that the incident took in this firing of the alert, in its round going on
// now (the episode not ended), received now. A generation already recorded is left as it is.
func addGeneration(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) error {
	_, err := tx.Exec(ctx, `INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at, episode_id)
		VALUES ($1, $2, $3, (SELECT e.id FROM incident_episodes e
			WHERE e.incident_id = $1 AND e.ended_at IS NULL ORDER BY e.id DESC LIMIT 1))
		ON CONFLICT DO NOTHING`, incidentID, alert.Fingerprint, alert.StartsAt)
	if err != nil {
		return fmt.Errorf("add alert generation: %w", err)
	}
	return nil
}

// supersedeGenerations records that the alert fired again at at: each older generation of it not
// seen to recover ended by then at the latest.
func supersedeGenerations(ctx context.Context, tx pgx.Tx, incidentID int64, fingerprint string, startsAt, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE incident_alert_generations SET superseded_at = $4
		WHERE incident_id = $1 AND fingerprint = $2 AND starts_at < $3
		  AND ends_at IS NULL AND superseded_at IS NULL`, incidentID, fingerprint, startsAt, at)
	if err != nil {
		return fmt.Errorf("supersede alert generations: %w", err)
	}
	return nil
}

// endGeneration records this generation's first end. The first reported end supersedes reconciliation.
// changed includes both the first end and a correction. corrected identifies the latter.
func endGeneration(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert, received time.Time) (known, changed, corrected bool, episodeID *int64, err error) {
	end := alert.endedAt(received)
	if alert.reconciledAt != nil {
		end = *alert.reconciledAt
	}
	err = tx.QueryRow(ctx, `WITH previous AS (
			SELECT ends_at IS NULL AS end_pending, (reconciled_at IS NOT NULL
				AND resolved_received_at IS NULL AND $6::timestamptz IS NULL AND $7::boolean) AS correction
			FROM incident_alert_generations
			WHERE incident_id = $1 AND fingerprint = $2 AND starts_at = $3 FOR UPDATE
		)
		UPDATE incident_alert_generations g
		SET ends_at = CASE WHEN previous.correction THEN $4 ELSE COALESCE(g.ends_at, $4) END,
		    reconciled_at = CASE WHEN previous.end_pending THEN $6 ELSE g.reconciled_at END,
		    resolved_received_at = CASE WHEN $6 IS NULL AND (g.reconciled_at IS NULL OR $7)
		        THEN COALESCE(g.resolved_received_at, $5) ELSE g.resolved_received_at END
		FROM previous
		WHERE g.incident_id = $1 AND g.fingerprint = $2 AND g.starts_at = $3
		RETURNING previous.end_pending OR previous.correction, previous.correction, g.episode_id`,
		incidentID, alert.Fingerprint, alert.StartsAt, end, received,
		alert.reconciledAt, alert.hasReportedEnd(received)).Scan(&changed, &corrected, &episodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, false, nil, nil
	}
	if err != nil {
		return false, false, false, nil, fmt.Errorf("end alert generation: %w", err)
	}
	return true, changed, corrected, episodeID, nil
}

// EpisodeRecoveryInferredSQL tests whether the latest generation end of episode e is inferred.
// At the same timestamp, prefer a recorded end over supersession, then a reported end over reconciliation.
const EpisodeRecoveryInferredSQL = `COALESCE((
	SELECT g.resolved_received_at IS NULL AND COALESCE(g.ends_at = g.reconciled_at, false) AS inferred
	FROM incident_alert_generations g WHERE g.episode_id = e.id
	ORDER BY COALESCE(g.ends_at, g.superseded_at) DESC NULLS LAST, (g.ends_at IS NULL), inferred
	LIMIT 1
), false)`

// endEpisodeByAlerts ends the incident's round because its alerts all recovered: at the latest end of
// the generations it took in (an end not known is bounded by the next firing's start), else at
// fallback; never before the round started.
func endEpisodeByAlerts(ctx context.Context, tx pgx.Tx, incidentID int64, fallback time.Time) (id int64, reconciledEnd *time.Time, inferred bool, err error) {
	err = tx.QueryRow(ctx, `UPDATE incident_episodes e
		SET ended_at = GREATEST(e.started_at, COALESCE((
			SELECT max(COALESCE(g.ends_at, g.superseded_at)) FROM incident_alert_generations g
			WHERE g.episode_id = e.id
		), $2)), ended_by = $3
		WHERE e.incident_id = $1 AND e.ended_at IS NULL
		RETURNING e.id, CASE WHEN EXISTS (SELECT 1 FROM incident_alert_generations g
			WHERE g.episode_id = e.id AND g.reconciled_at IS NOT NULL) THEN e.ended_at END,
		`+EpisodeRecoveryInferredSQL,
		incidentID, fallback, endedByAlert).Scan(&id, &reconciledEnd, &inferred)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, fmt.Errorf("end episode by alerts: %w", err)
	}
	return id, reconciledEnd, inferred, nil
}

const saveTimelineVersion = `t.previous_versions || jsonb_build_array(jsonb_build_object(
	'at', t.at, 'observed_at', t.observed_at, 'code', t.code))`

// refreshEpisodeEnd moves the end of a round its alerts ended to the latest end of its generations,
// once a recovery that arrived late made one of them known. A round a person ended is left alone.
// Only a round with a reconciled generation also updates the incident and its timeline.
func refreshEpisodeEnd(ctx context.Context, tx pgx.Tx, episodeID int64, received time.Time) error {
	_, err := tx.Exec(ctx, `WITH alerts AS (
			SELECT max(COALESCE(ends_at, superseded_at)) AS ended_at
			FROM incident_alert_generations WHERE episode_id = $1
		), refreshed AS (
			UPDATE incident_episodes e SET ended_at = GREATEST(e.started_at, alerts.ended_at)
			FROM alerts WHERE e.id = $1 AND e.ended_by = $2 AND e.ended_at IS NOT NULL AND alerts.ended_at IS NOT NULL
			RETURNING e.incident_id, e.ended_at, `+EpisodeRecoveryInferredSQL+` AS inferred
		), reconciled AS (
			UPDATE incident_timeline t
			SET code = CASE WHEN r.inferred THEN $3 ELSE $4 END, at = r.ended_at,
			    observed_at = $5, previous_versions = `+saveTimelineVersion+`
			FROM refreshed r WHERE t.incident_id = r.incident_id AND t.code IN ($3, $4) AND t.params->>'episode_id' = $1::bigint::text
			  AND (t.at, t.code) IS DISTINCT FROM (r.ended_at, CASE WHEN r.inferred THEN $3 ELSE $4 END)
			RETURNING t.incident_id
		)
		UPDATE incidents i SET resolved_at = r.ended_at FROM refreshed r JOIN reconciled USING (incident_id)
		WHERE i.id = r.incident_id AND i.resolved_at IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM incident_episodes e WHERE e.incident_id = i.id AND e.id > $1
		)`, episodeID, endedByAlert, TimelineAutoReconciled, TimelineAutoResolved, received)
	if err != nil {
		return fmt.Errorf("refresh episode end: %w", err)
	}
	return nil
}

func correctReconciledTimeline(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert, received time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE incident_timeline t
		SET code = $2, at = $3, observed_at = $7, previous_versions = `+saveTimelineVersion+`
		WHERE incident_id = $1 AND code = $4 AND params->>'fingerprint' = $5 AND params->>'starts_at' = $6`,
		incidentID, TimelineAlertRecovered, alert.EndsAt, TimelineAlertReconciled, alert.Fingerprint,
		alert.StartsAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano), received)
	if err != nil {
		return fmt.Errorf("correct reconciled alert timeline: %w", err)
	}
	return nil
}
