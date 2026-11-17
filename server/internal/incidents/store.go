package incidents

import (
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

const incidentColumns = `i.id, i.group_key, i.title, i.description, i.severity, i.status, i.service,
	i.assignee, i.assignee_name, i.labels, i.alert_count,
	(SELECT count(*) FROM incident_alerts a WHERE a.incident_id = i.id AND a.status = 'firing'),
	i.started_at, i.last_seen_at, i.resolved_at, i.closed_at, i.rule, i.object_kind, i.object,
	COALESCE((SELECT m.group_id FROM fault_group_members m WHERE m.incident_id = i.id), 0)`

func scanIncident(row pgx.Row) (Incident, error) {
	var inc Incident
	err := row.Scan(&inc.ID, &inc.GroupKey, &inc.Title, &inc.Description, &inc.Severity, &inc.Status, &inc.Service,
		&inc.Assignee, &inc.AssigneeName, &inc.Labels, &inc.AlertCount, &inc.FiringCount,
		&inc.StartedAt, &inc.LastSeenAt, &inc.ResolvedAt, &inc.ClosedAt, &inc.Rule, &inc.ObjectKind, &inc.Object, &inc.GroupID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, errNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("scan incident: %w", err)
	}
	if inc.Labels == nil {
		inc.Labels = map[string]string{}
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

// lockOpenIncident finds the incident of a group key that is not closed; found is false when there is none.
func lockOpenIncident(ctx context.Context, tx pgx.Tx, groupKey, legacyKey string) (inc Incident, found bool, err error) {
	inc, err = scanIncident(tx.QueryRow(ctx,
		`SELECT `+incidentColumns+` FROM incidents i WHERE i.group_key IN ($1, $2) AND i.status <> 'closed'
		 ORDER BY (i.group_key = $1) DESC LIMIT 1 FOR NO KEY UPDATE`, groupKey, legacyKey))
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

func listTimeline(ctx context.Context, q db, incidentID int64) ([]TimelineEntry, error) {
	rows, err := q.Query(ctx,
		`SELECT id, at, kind, actor, text FROM incident_timeline WHERE incident_id = $1 ORDER BY id DESC`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list timeline: %w", err)
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TimelineEntry])
	if err != nil {
		return nil, fmt.Errorf("list timeline: %w", err)
	}
	if entries == nil {
		entries = []TimelineEntry{}
	}
	return entries, nil
}

func addTimeline(ctx context.Context, tx pgx.Tx, incidentID int64, kind, actor, text string) error {
	_, err := tx.Exec(ctx, `INSERT INTO incident_timeline (incident_id, kind, actor, text) VALUES ($1, $2, $3, $4)`,
		incidentID, kind, actor, text)
	if err != nil {
		return fmt.Errorf("add timeline entry: %w", err)
	}
	return nil
}

func createIncident(ctx context.Context, tx pgx.Tx, inc Incident) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`INSERT INTO incidents (group_key, title, description, severity, status, service, labels, started_at, last_seen_at, rule, object_kind, object)
		 VALUES ($1, $2, $3, $4, 'firing', $5, $6, $7, now(), $8, $9, $10) RETURNING id`,
		inc.GroupKey, inc.Title, inc.Description, inc.Severity, inc.Service, inc.Labels, inc.StartedAt, inc.Rule, inc.ObjectKind, inc.Object,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create incident: %w", err)
	}
	return id, startEpisode(ctx, tx, id, inc.StartedAt)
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

// closedHasAlert reports whether a closed incident already holds this firing of the alert or a
// later one, so the notification is a repeat or a late delivery rather than a new firing.
func closedHasAlert(ctx context.Context, tx pgx.Tx, fingerprint string, startsAt time.Time) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM incident_alerts a JOIN incidents i ON i.id = a.incident_id
		                 WHERE a.fingerprint = $1 AND a.starts_at >= $2 AND i.status = 'closed')`,
		fingerprint, startsAt).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("look up closed alert: %w", err)
	}
	return exists, nil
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
// share the database's microsecond precision.
func classifyFiring(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) (firingKind, error) {
	var kind firingKind
	err := tx.QueryRow(ctx,
		`SELECT CASE WHEN $3 > starts_at THEN $4::int WHEN $3 = starts_at AND status = 'firing' THEN $5::int ELSE $6::int END
		   FROM incident_alerts WHERE incident_id = $1 AND fingerprint = $2`,
		incidentID, alert.Fingerprint, alert.StartsAt, firingNew, firingRepeat, firingStale).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return firingNew, nil
	}
	if err != nil {
		return 0, fmt.Errorf("load alert: %w", err)
	}
	return kind, nil
}

func upsertFiringAlert(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO incident_alerts (incident_id, fingerprint, status, labels, annotations, starts_at, last_received_at)
		 VALUES ($1, $2, 'firing', $3, $4, $5, now())
		 ON CONFLICT (incident_id, fingerprint) DO UPDATE
		    SET status = 'firing', labels = EXCLUDED.labels, annotations = EXCLUDED.annotations,
		        starts_at = EXCLUDED.starts_at, ends_at = NULL, last_received_at = now()`,
		incidentID, alert.Fingerprint, alert.Labels, alert.Annotations, alert.StartsAt)
	if err != nil {
		return fmt.Errorf("save alert: %w", err)
	}
	return nil
}

// resolveAlert marks a firing alert resolved and reports whether it was firing. A recovery of an
// earlier firing, delivered after the alert fired again, says nothing about the newer firing and is ignored.
func resolveAlert(ctx context.Context, tx pgx.Tx, incidentID int64, alert webhookAlert) (bool, error) {
	var endsAt *time.Time
	if !alert.EndsAt.IsZero() {
		endsAt = &alert.EndsAt
	}
	tag, err := tx.Exec(ctx,
		`UPDATE incident_alerts SET status = 'resolved', ends_at = $3, last_received_at = now()
		  WHERE incident_id = $1 AND fingerprint = $2 AND status = 'firing' AND starts_at <= $4`,
		incidentID, alert.Fingerprint, endsAt, alert.StartsAt)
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
func countFiring(ctx context.Context, tx pgx.Tx, id int64, severity, title, description string) error {
	_, err := tx.Exec(ctx,
		`UPDATE incidents
		    SET alert_count = alert_count + 1, last_seen_at = now(),
		        severity = CASE WHEN status = 'resolved' THEN $2 ELSE LEAST(severity, $2) END,
		        title = CASE WHEN status = 'resolved' AND $3 <> '' THEN $3 ELSE title END,
		        description = CASE WHEN status = 'resolved' AND $4 <> '' THEN $4 ELSE description END,
		        status = CASE WHEN status = 'resolved' THEN 'firing' ELSE status END,
		        resolved_at = CASE WHEN status = 'resolved' THEN NULL ELSE resolved_at END
		  WHERE id = $1`, id, severity, title, description)
	if err != nil {
		return fmt.Errorf("count firing: %w", err)
	}
	return nil
}

// refreshIdentity gives a reopened incident the labels and identity of its current alerts.
func refreshIdentity(ctx context.Context, tx pgx.Tx, id int64, labels map[string]string, service, rule string, object Object) error {
	_, err := tx.Exec(ctx, `UPDATE incidents SET labels = $2, service = $3, rule = $4, object_kind = $5, object = $6 WHERE id = $1`,
		id, labels, service, rule, object.Kind, object.Name)
	if err != nil {
		return fmt.Errorf("refresh incident identity: %w", err)
	}
	return nil
}

func setStatus(ctx context.Context, tx pgx.Tx, id int64, status string) error {
	_, err := tx.Exec(ctx,
		`UPDATE incidents
		    SET status = $2,
		        resolved_at = CASE WHEN $2 = 'resolved' THEN now() ELSE resolved_at END,
		        closed_at = CASE WHEN $2 = 'closed' THEN now() ELSE closed_at END
		  WHERE id = $1`, id, status)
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
		SELECT name, id, title FROM (
			SELECT names.name, i.id, i.title,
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
		var name string
		var ref IncidentRef
		if err := rows.Scan(&name, &ref.ID, &ref.Title); err != nil {
			return nil, fmt.Errorf("scan incident ref: %w", err)
		}
		out[name] = append(out[name], ref)
	}
	return out, rows.Err()
}
