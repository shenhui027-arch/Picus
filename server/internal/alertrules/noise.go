package alertrules

import (
	"context"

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
	// a planned change, already healed) and how many a person confirmed. Shadow rules open no
	// incidents, so these stay zero for them.
	Investigated30d int `json:"investigated_30d"`
	NoFault30d      int `json:"no_fault_30d"`
	Confirmed30d    int `json:"confirmed_30d"`
}

// anomalyNoise reads AnomalyNoise for every rule of the pack, keyed by anomaly-rules key. alertNames
// maps each rule key to its alert name (anomaly.AlertName). One query per source, not per rule.
//
// TODO(codex): implement; a failure returns the error and the list shows no statistics (it must not
// fail the rules list).
func anomalyNoise(ctx context.Context, pool *pgxpool.Pool, alertNames map[string]string) (map[string]AnomalyNoise, error) {
	_, _, _ = ctx, pool, alertNames
	return nil, nil
}
