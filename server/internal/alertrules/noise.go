package alertrules

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AnomalyNoise is how loud an anomaly rule has been, so a person can judge whether to tune it,
// keep it in shadow or take it live. Everything comes from tables Picus already keeps; nothing is
// collected for it. Windows end now.
//
// For an active rule the firings are the generations of its incidents (incident_alert_generations
// joined to incidents whose rule is the rule's alert name); for a shadow rule they are the rows of
// anomaly_shadow_firings. A rule switched between modes inside a window counts both sources.
type AnomalyNoise struct {
	Firings7d  int `json:"firings_7d"`
	Firings30d int `json:"firings_30d"`
	// AvgMinutes30d is the mean length of the firings that ended in the last 30 days; nil without one.
	AvgMinutes30d *float64 `json:"avg_minutes_30d"`
	// The investigations of the rule's incidents in the last 30 days that finished, and of those how
	// many concluded there was no fault (investigation_reports.no_fault set: noise, a routine swing,
	// a planned change, already healed) and how many AI conclusions a person confirmed. Only active firings can
	// open incidents and produce reports, including those from before a rule switched to shadow.
	Investigated30d int `json:"investigated_30d"`
	NoFault30d      int `json:"no_fault_30d"`
	Confirmed30d    int `json:"confirmed_30d"`
}

// anomalyNoise reads AnomalyNoise for every rule of the pack, keyed by anomaly-rules key. alertNames
// maps each rule key to its alert name (anomaly.AlertName). One query per source, not per rule.
func anomalyNoise(ctx context.Context, pool *pgxpool.Pool, alertNames map[string]string) (map[string]AnomalyNoise, error) {
	result := make(map[string]AnomalyNoise, len(alertNames))
	if len(alertNames) == 0 {
		return result, nil
	}
	names := make([]string, 0, len(alertNames))
	keys := make([]string, 0, len(alertNames))
	for key, name := range alertNames {
		keys = append(keys, key)
		names = append(names, name)
	}
	const firingCounts = `SELECT rule,
		count(*) FILTER (WHERE starts_at BETWEEN now() - interval '7 days' AND now()) AS firings_7d,
		count(*) FILTER (WHERE starts_at BETWEEN now() - interval '30 days' AND now()) AS firings_30d,
		count(*) FILTER (WHERE ends_at BETWEEN now() - interval '30 days' AND now()) AS ended,
		COALESCE(sum(extract(epoch FROM ends_at - starts_at))
			FILTER (WHERE ends_at BETWEEN now() - interval '30 days' AND now()), 0)::float8 AS seconds
		FROM firings
		WHERE starts_at BETWEEN now() - interval '30 days' AND now()
		   OR ends_at BETWEEN now() - interval '30 days' AND now()
		GROUP BY rule`
	const activeSQL = `WITH rules AS (
		SELECT id, rule FROM incidents WHERE rule = ANY($1::text[])
	), firings AS (
		SELECT i.rule, g.starts_at, g.ends_at FROM rules i
		JOIN incident_alert_generations g ON g.incident_id = i.id
	), firing_counts AS (` + firingCounts + `), latest_reports AS (
		SELECT DISTINCT ON (r.incident_id) i.rule, r.status, r.no_fault
		FROM rules i JOIN investigation_reports r ON r.incident_id = i.id
		WHERE r.finished_at BETWEEN now() - interval '30 days' AND now() AND r.manual_review IS NULL
		ORDER BY r.incident_id, r.finished_at DESC, r.id DESC
	), investigations AS (
		SELECT rule, count(*) AS investigated,
			count(*) FILTER (WHERE no_fault <> '') AS no_fault,
			count(*) FILTER (WHERE status = 'confirmed') AS confirmed
		FROM latest_reports GROUP BY rule
	)
	SELECT a.rule, COALESCE(f.firings_7d, 0), COALESCE(f.firings_30d, 0),
		COALESCE(f.ended, 0), COALESCE(f.seconds, 0),
		COALESCE(i.investigated, 0), COALESCE(i.no_fault, 0), COALESCE(i.confirmed, 0)
	FROM unnest($1::text[]) AS a(rule)
	LEFT JOIN firing_counts f USING (rule) LEFT JOIN investigations i USING (rule)`
	const shadowSQL = `WITH firings AS (
		SELECT rule, starts_at, ends_at FROM anomaly_shadow_firings WHERE rule = ANY($1::text[])
	) ` + firingCounts

	type totals struct {
		AnomalyNoise
		ended   int
		seconds float64
	}
	active := make(map[string]totals, len(names))
	rows, err := pool.Query(ctx, activeSQL, names)
	if err != nil {
		return nil, fmt.Errorf("read active anomaly noise: %w", err)
	}
	var name string
	var a totals
	if _, err := pgx.ForEachRow(rows, []any{&name, &a.Firings7d, &a.Firings30d, &a.ended, &a.seconds,
		&a.Investigated30d, &a.NoFault30d, &a.Confirmed30d}, func() error {
		active[name] = a
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read active anomaly noise: %w", err)
	}
	shadow := make(map[string]totals)
	rows, err = pool.Query(ctx, shadowSQL, keys)
	if err != nil {
		return nil, fmt.Errorf("read shadow anomaly noise: %w", err)
	}
	var key string
	var s totals
	if _, err := pgx.ForEachRow(rows, []any{&key, &s.Firings7d, &s.Firings30d, &s.ended, &s.seconds}, func() error {
		shadow[key] = s
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read shadow anomaly noise: %w", err)
	}
	for key, name := range alertNames {
		a, s := active[name], shadow[key]
		a.Firings7d += s.Firings7d
		a.Firings30d += s.Firings30d
		if ended := a.ended + s.ended; ended > 0 {
			minutes := (a.seconds + s.seconds) / (60 * float64(ended))
			a.AvgMinutes30d = &minutes
		}
		result[key] = a.AnomalyNoise
	}
	return result, nil
}
