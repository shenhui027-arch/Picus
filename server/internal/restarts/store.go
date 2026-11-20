package restarts

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
)

// db is what the read helpers need: the pool or a transaction.
type db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// recordColumns are the columns a stored row is returned with (as JSON, into Record).
const recordColumns = `id, object_key, form, device_id, cluster_id, name, node_id, attrs, down_at, up_at, exit_code, signal,
	reason, trigger, restarts, missed, gave_up, source, precision, abnormal, incident_id, incident_kind, created_at`

// insertRecord stores r unless the same restart is already there, and returns the stored row and
// whether it is new.
//
// Container count checks use State.StartedAt while events use their publication time; these differ
// by milliseconds to seconds for the same run. First merge reports for the same container with up
// times within two seconds and opposite count-only precision: an event replaces the count-only
// details but keeps missed and any value it lacks; a count-only report only fills restarts and
// missed of an event row. A row already at the exact up time is left to the unique-index path.
//
// Other duplicates: the same object and up time, or the same object and down time while the stored
// one has no up time. These only fill in what the stored row lacks (up time, down time, exit code,
// signal, restarts, node; a better precision exact > down_upper_bound > count_only; a hook source
// over a passive one) and never make it new, so a record is raised at most once. The remaining path
// updates the row (object, down_at, up_at NULL) when r has both times, then uses INSERT ... ON CONFLICT
// on the matching partial unique index DO UPDATE, RETURNING the row and whether it was inserted (xmax = 0).
func insertRecord(ctx context.Context, tx pgx.Tx, r Record) (Record, bool, error) {
	var out Record
	giveUpReplay := r.UpAt == nil && r.GaveUp
	giveUpRecovery := r.UpAt != nil && r.Reason == edgeproto.ReasonStartLimit && r.Trigger == edgeproto.TriggerManual
	containerStopReplay := r.Form == FormContainer && r.UpAt == nil
	if r.DownAt != nil && (containerStopReplay || r.Form == FormSystemd && (giveUpReplay || giveUpRecovery)) {
		// A replayed container stop may lack its die event and use a slightly later down time.
		err := tx.QueryRow(ctx, `SELECT to_jsonb(r) FROM restart_records r
			WHERE object_key = $1 AND up_at IS NOT NULL
			AND (($3 AND down_at BETWEEN $2::timestamptz - interval '5 seconds' AND $2::timestamptz + interval '5 seconds')
				OR (gave_up AND down_at = $2))
			ORDER BY up_at DESC LIMIT 1`, r.ObjectKey, r.DownAt, containerStopReplay).Scan(&out)
		if err == nil {
			ms := out.UpAt.Sub(*out.DownAt).Milliseconds()
			out.DowntimeMS = &ms
			return out, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Record{}, false, err
		}
	}
	if r.Form == FormContainer && r.UpAt != nil {
		set := `down_at = COALESCE($3, down_at), up_at = $2, exit_code = COALESCE($4, exit_code), signal = $5, reason = $6,
			trigger = $7, source = $8, precision = $9, restarts = COALESCE($10, restarts), abnormal = $11`
		match := `precision = 'count_only'`
		args := []any{r.ObjectKey, r.UpAt, r.DownAt, r.ExitCode, r.Signal, r.Reason, r.Trigger, r.Source, r.Precision, r.Restarts, r.Abnormal}
		if r.Precision == edgeproto.PrecisionCountOnly {
			set = `restarts = COALESCE(restarts, $3), missed = GREATEST(missed, $4)`
			match = `precision <> 'count_only'`
			args = []any{r.ObjectKey, r.UpAt, r.Restarts, r.Missed}
		}
		// A row already at exactly this up time is the same restart for the unique index below; moving
		// another row onto that time would collide with it.
		query := `WITH changed AS (UPDATE restart_records SET ` + set + `
			WHERE id = (SELECT id FROM restart_records WHERE object_key = $1 AND ` + match + `
				AND up_at BETWEEN $2::timestamptz - interval '2 seconds' AND $2::timestamptz + interval '2 seconds'
				ORDER BY abs(extract(epoch FROM up_at - $2::timestamptz)), id LIMIT 1)
			AND NOT EXISTS (SELECT 1 FROM restart_records WHERE object_key = $1 AND up_at = $2::timestamptz)
			RETURNING ` + recordColumns + `) SELECT to_jsonb(changed) FROM changed`
		err := tx.QueryRow(ctx, query, args...).Scan(&out)
		if err == nil {
			if out.DownAt != nil && out.UpAt != nil {
				ms := out.UpAt.Sub(*out.DownAt).Milliseconds()
				out.DowntimeMS = &ms
			}
			return out, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Record{}, false, err
		}
	}
	args := []any{r.ObjectKey, r.Form, r.DeviceID, r.ClusterID, r.Name, r.NodeID, r.Attrs, r.DownAt, r.UpAt,
		r.ExitCode, r.Signal, r.Reason, r.Trigger, r.Restarts, r.Missed, r.GaveUp, r.Source, r.Precision, r.Abnormal}
	fill := `down_at = COALESCE(restart_records.down_at, $8), up_at = COALESCE(restart_records.up_at, $9),
		exit_code = COALESCE(restart_records.exit_code, $10),
		signal = CASE WHEN restart_records.signal = '' THEN $11 ELSE restart_records.signal END,
		restarts = COALESCE(restart_records.restarts, $14), node_id = COALESCE(restart_records.node_id, $6),
		precision = CASE WHEN (CASE $18::text WHEN 'exact' THEN 3 WHEN 'down_upper_bound' THEN 2 ELSE 1 END) >
			(CASE restart_records.precision WHEN 'exact' THEN 3 WHEN 'down_upper_bound' THEN 2 ELSE 1 END)
			THEN $18 ELSE restart_records.precision END,
		source = CASE WHEN restart_records.source = 'passive' AND $17::text = 'hook' THEN $17 ELSE restart_records.source END`
	if r.DownAt != nil && r.UpAt != nil {
		query := `WITH changed AS (UPDATE restart_records SET up_at = $3,
			exit_code = COALESCE(exit_code, $4), signal = CASE WHEN signal = '' THEN $5 ELSE signal END,
			restarts = COALESCE(restarts, $6), node_id = COALESCE(node_id, $7),
			source = CASE WHEN source = 'passive' AND $8::text = 'hook' THEN $8 ELSE source END,
			precision = CASE WHEN (CASE $9::text WHEN 'exact' THEN 3 WHEN 'down_upper_bound' THEN 2 ELSE 1 END) >
				(CASE precision WHEN 'exact' THEN 3 WHEN 'down_upper_bound' THEN 2 ELSE 1 END) THEN $9 ELSE precision END
			WHERE object_key = $1 AND down_at = $2 AND up_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM restart_records WHERE object_key = $1 AND up_at = $3)
			RETURNING ` + recordColumns + `) SELECT to_jsonb(changed) FROM changed`
		err := tx.QueryRow(ctx, query, r.ObjectKey, r.DownAt, r.UpAt, r.ExitCode, r.Signal, r.Restarts, r.NodeID, r.Source, r.Precision).Scan(&out)
		if err == nil {
			if out.DownAt != nil && out.UpAt != nil {
				ms := out.UpAt.Sub(*out.DownAt).Milliseconds()
				out.DowntimeMS = &ms
			}
			return out, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Record{}, false, err
		}
	}
	conflict := `(object_key, up_at) WHERE up_at IS NOT NULL`
	if r.UpAt == nil {
		conflict = `(object_key, down_at) WHERE up_at IS NULL`
	}
	query := `WITH changed AS (INSERT INTO restart_records
		(object_key, form, device_id, cluster_id, name, node_id, attrs, down_at, up_at, exit_code, signal,
		reason, trigger, restarts, missed, gave_up, source, precision, abnormal)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT ` + conflict + ` DO UPDATE SET ` + fill + ` RETURNING ` + recordColumns + `, (xmax = 0) AS is_new)
		SELECT to_jsonb(changed) - 'is_new', is_new FROM changed`
	var fresh bool
	err := tx.QueryRow(ctx, query, args...).Scan(&out, &fresh)
	if err == nil && out.DownAt != nil && out.UpAt != nil {
		ms := out.UpAt.Sub(*out.DownAt).Milliseconds()
		out.DowntimeMS = &ms
	}
	return out, fresh, err
}

// linkIncident records which incident a record raised.
func linkIncident(ctx context.Context, tx pgx.Tx, recordID, incidentID int64, kind string) error {
	_, err := tx.Exec(ctx, `UPDATE restart_records SET incident_id = $2, incident_kind = $3 WHERE id = $1`, recordID, incidentID, kind)
	return err
}

// objectIncidents finds open restart incidents by their own labels, even after records are pruned.
func objectIncidents(ctx context.Context, q db, objectKeys []string) ([]Record, error) {
	rows, err := q.Query(ctx, `SELECT id, CASE WHEN starts_with(group_key, 'restarts:loop:') THEN 'loop' ELSE 'single' END
		FROM incidents WHERE status IN ('firing', 'acknowledged') AND labels->>'source' = 'restarts'
		AND labels->>'restart_object' = ANY($1::text[])
		AND (group_key ~ '^restarts:[0-9]+$'
			OR starts_with(group_key, 'restarts:loop:' || (labels->>'restart_object') || ':'))
		ORDER BY id`, objectKeys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Record, error) {
		var r Record
		err := row.Scan(&r.IncidentID, &r.IncidentKind)
		return r, err
	})
}

// stableLoop pairs an open loop incident with its object's latest up time, when known.
type stableLoop struct {
	ObjectKey  string
	UpAt       *time.Time
	IncidentID int64
}

// stableLoopIncidents returns each distinct open loop incident with its object's latest record.
func stableLoopIncidents(ctx context.Context, q db) ([]stableLoop, error) {
	rows, err := q.Query(ctx, `WITH open_loops AS (
		SELECT DISTINCT r.object_key, r.incident_id FROM restart_records r
		JOIN incidents i ON i.id = r.incident_id
		WHERE r.incident_kind = 'loop' AND i.status IN ('firing', 'acknowledged')
	), latest AS (
		SELECT DISTINCT ON (object_key) object_key, up_at FROM restart_records
		WHERE object_key IN (SELECT object_key FROM open_loops)
		ORDER BY object_key, COALESCE(up_at, down_at) DESC, id DESC
	)
	SELECT l.object_key, l.up_at, o.incident_id FROM latest l
	JOIN open_loops o ON o.object_key = l.object_key
	ORDER BY l.object_key, o.incident_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (stableLoop, error) {
		var item stableLoop
		err := row.Scan(&item.ObjectKey, &item.UpAt, &item.IncidentID)
		return item, err
	})
}

// abnormalSince counts the abnormal records of an object whose time (COALESCE(up_at, down_at)) is
// within [since, until], plus their Missed.
func abnormalSince(ctx context.Context, q db, objectKey string, since, until time.Time) (int, error) {
	var count int
	err := q.QueryRow(ctx, `SELECT COALESCE(sum(1::bigint + missed), 0) FROM restart_records
		WHERE object_key = $1 AND abnormal AND COALESCE(up_at, down_at) >= $2
		AND COALESCE(up_at, down_at) <= $3`, objectKey, since, until).Scan(&count)
	return count, err
}

// lastLoopIncident is the incident of the newest record of an object that raised a loop
// incident; 0 when none did.
func lastLoopIncident(ctx context.Context, q db, objectKey string) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT incident_id FROM restart_records
		WHERE object_key = $1 AND incident_kind = 'loop' AND incident_id IS NOT NULL
		ORDER BY COALESCE(up_at, down_at) DESC, id DESC LIMIT 1), 0)`, objectKey).Scan(&id)
	return id, err
}

// saveObservers upserts host's observers (one row per form). first_observed_at is set the first
// time a form is observable and kept after; checked_at = now().
func saveObservers(ctx context.Context, tx pgx.Tx, host string, list []edgeproto.RestartObserver) error {
	for _, o := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO restart_observers
			(host, form, observable, reason, detail, hooks, mode, first_observed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,CASE WHEN $3 THEN now() END)
			ON CONFLICT (host, form) DO UPDATE SET observable = EXCLUDED.observable, reason = EXCLUDED.reason,
			detail = EXCLUDED.detail, hooks = EXCLUDED.hooks, mode = EXCLUDED.mode, checked_at = now(),
			first_observed_at = COALESCE(restart_observers.first_observed_at, EXCLUDED.first_observed_at)`,
			host, o.Form, o.Observable, o.Reason, o.Detail, o.Hooks, o.Mode); err != nil {
			return err
		}
	}
	return nil
}

// saveGaps stores host's gaps; one already stored (same host, form, from) keeps the later to_at.
func saveGaps(ctx context.Context, tx pgx.Tx, host string, gaps []edgeproto.RestartGap) error {
	for _, g := range gaps {
		if _, err := tx.Exec(ctx, `INSERT INTO restart_gaps (host, form, from_at, to_at, reason) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (host, form, from_at) DO UPDATE SET to_at = GREATEST(restart_gaps.to_at, EXCLUDED.to_at)`,
			host, g.Form, g.From, g.To, g.Reason); err != nil {
			return err
		}
	}
	return nil
}

// loadCursor reads a scope's cursor into into; found is false when there is none.
func loadCursor(ctx context.Context, q db, scope string, into any) (pulledAt time.Time, found bool, err error) {
	var data []byte
	err = q.QueryRow(ctx, `SELECT state, pulled_at FROM restart_cursors WHERE scope = $1`, scope).Scan(&data, &pulledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	err = json.Unmarshal(data, into)
	return pulledAt, true, err
}

// saveCursor upserts a scope's cursor with pulled_at = now().
func saveCursor(ctx context.Context, tx pgx.Tx, scope string, state any) error {
	_, err := tx.Exec(ctx, `INSERT INTO restart_cursors (scope, state) VALUES ($1,$2)
		ON CONFLICT (scope) DO UPDATE SET state = EXCLUDED.state, pulled_at = now(), updated_at = now()`, scope, state)
	return err
}

// touchCursor sets pulled_at = now() of a scope, creating it with an empty state ('{}') when absent.
func touchCursor(ctx context.Context, tx pgx.Tx, scope string) error {
	_, err := tx.Exec(ctx, `INSERT INTO restart_cursors (scope, state) VALUES ($1,'{}'::jsonb)
		ON CONFLICT (scope) DO UPDATE SET pulled_at = now(), updated_at = now()`, scope)
	return err
}

// forgetHosts deletes the observers, gaps and cursors of hosts with the given prefix ("device:",
// "kube:") that are not in keep.
func forgetHosts(ctx context.Context, tx pgx.Tx, prefix string, keep []string) error {
	for _, table := range []struct{ name, column string }{{"restart_observers", "host"}, {"restart_gaps", "host"}, {"restart_cursors", "scope"}} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table.name+` WHERE starts_with(`+table.column+`, $1)
			AND NOT (`+table.column+` = ANY(COALESCE($2::text[], '{}'::text[])))`, prefix, keep); err != nil {
			return err
		}
	}
	return nil
}

// prune deletes the records and gaps older than the retention (records by COALESCE(up_at,
// down_at), gaps by to_at).
func (m *Module) prune(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-time.Duration(m.opts.Config.RetentionDays) * 24 * time.Hour)
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM restart_records WHERE COALESCE(up_at, down_at) < $1`, cutoff); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM restart_gaps WHERE to_at < $1`, cutoff)
		return err
	})
}
