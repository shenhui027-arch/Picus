package workflows

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func beginMonthQueryTest(t *testing.T) (pgx.Tx, time.Time) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	var start time.Time
	if err := tx.QueryRow(t.Context(), monthWindowSQL+` SELECT period_start FROM period`, "UTC").Scan(&start); err != nil {
		t.Fatal(err)
	}
	return tx, start
}

func insertMonthIncident(t *testing.T, tx pgx.Tx, startedAt time.Time) int64 {
	t.Helper()
	var id int64
	key := t.Name() + "/" + startedAt.Format(time.RFC3339)
	if err := tx.QueryRow(t.Context(), `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ($1, 'Test incident', 'P1', 'resolved', $2, $2) RETURNING id`, key, startedAt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertMonthEpisode(t *testing.T, tx pgx.Tx, incidentID int64, startedAt time.Time) int64 {
	t.Helper()
	var id int64
	if err := tx.QueryRow(t.Context(), `INSERT INTO incident_episodes (incident_id, group_key, started_at, ended_at, ended_by)
		SELECT id, group_key, $2::timestamptz, $2::timestamptz + interval '1 minute', 'alert' FROM incidents WHERE id = $1
		RETURNING id`, incidentID, startedAt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMonthEpisodeReportAssociation(t *testing.T) {
	const day = 24 * time.Hour
	const rootCause = "Cause of the reopened episode"
	for _, tc := range []struct {
		name          string
		first, second time.Duration
		includeSecond bool
	}{
		{name: "same period", first: time.Hour, second: 2 * time.Hour, includeSecond: true},
		{name: "previous to current period", first: -time.Hour, second: time.Hour, includeSecond: true},
		{name: "after period end", first: 30*day - time.Hour, second: 30*day + time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, start := beginMonthQueryTest(t)
			first, second := start.Add(tc.first), start.Add(tc.second)
			incidentID := insertMonthIncident(t, tx, first)
			insertMonthEpisode(t, tx, incidentID, first)
			secondID := insertMonthEpisode(t, tx, incidentID, second)

			// A report that starts exactly at the reopen belongs only to the new episode.
			if _, err := tx.Exec(t.Context(), `INSERT INTO investigation_reports (incident_id, trigger, status, started_at, finished_at, root_cause)
				VALUES ($1, 'auto', 'confirmed', $2::timestamptz, $2::timestamptz + interval '1 minute', $3)`,
				incidentID, second, rootCause); err != nil {
				t.Fatal(err)
			}
			var got, want []int64
			if tc.includeSecond {
				want = []int64{secondID}
			}
			if err := tx.QueryRow(t.Context(), monthEpisodeReportsSQL+`
				SELECT array_agg(episode_id ORDER BY episode_id) FROM episode_reports WHERE incident_id = $2`,
				"UTC", incidentID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("report was associated with episodes %v, want %v", got, want)
			}

			var count int
			var cause *string
			if err := tx.QueryRow(t.Context(), `SELECT jsonb_array_length(payload::jsonb->'rows'),
				payload::jsonb #>> '{rows,0,root_cause}' FROM (`+monthSQL+`) AS month(payload)`, "UTC").Scan(&count, &cause); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("got %d major rows, want 1", count)
			}
			if tc.includeSecond && (cause == nil || *cause != rootCause) {
				t.Fatal("major row is missing its episode's root cause")
			}
			if !tc.includeSecond && cause != nil {
				t.Fatalf("major row borrowed the next period's root cause: %q", *cause)
			}
		})
	}
}

func TestMonthDetectionIgnoresInvestigationWindow(t *testing.T) {
	tx, start := beginMonthQueryTest(t)
	var reportIDs []int64
	for _, detectedAt := range []time.Time{start.Add(-time.Hour), start.Add(time.Hour)} {
		incidentID := insertMonthIncident(t, tx, detectedAt)
		insertMonthEpisode(t, tx, incidentID, detectedAt)
		faultAt := detectedAt.Add(-10 * time.Minute)

		// Even a confirmed report has only a window and findings in prose.
		var id int64
		if err := tx.QueryRow(t.Context(), `INSERT INTO investigation_reports
			(incident_id, trigger, status, started_at, finished_at, window_start, window_end, root_cause, evidence)
			VALUES ($1, 'auto', 'confirmed', $2::timestamptz, $2::timestamptz + interval '1 minute', $3, $2,
				'Metric changed', jsonb_build_array(jsonb_build_object('ref', 'E1', 'tool', 'service_anomalies', 'finding', $4::text)))
			RETURNING id`, incidentID, detectedAt, faultAt, "Metric changed at "+faultAt.Format(time.RFC3339)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		reportIDs = append(reportIDs, id)
	}

	assertMissing := func() {
		t.Helper()
		var raw string
		if err := tx.QueryRow(t.Context(), monthSQL, "UTC").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"incidents", "previous_incidents"} {
			if got := string(data[key]); got != "1" {
				t.Errorf("%s = %q, want 1", key, got)
			}
		}
		for _, key := range []string{"detect_minutes", "previous_detect_minutes"} {
			if got := string(data[key]); got != "null" {
				t.Errorf("%s = %q, want JSON null", key, got)
			}
		}
	}
	assertMissing()
	if _, err := tx.Exec(t.Context(), `UPDATE investigation_reports SET window_start = window_start - interval '30 minutes'
		WHERE id = ANY($1)`, reportIDs); err != nil {
		t.Fatal(err)
	}
	assertMissing()
}

func TestMonthCompressionUsesGenerationAndGroupStarts(t *testing.T) {
	tx, start := beginMonthQueryTest(t)
	const day = 24 * time.Hour
	id := insertMonthIncident(t, tx, start.Add(-61*day))
	for i, at := range []time.Time{
		start.Add(-30*day - time.Second), start.Add(-30 * day), start.Add(-day), start.Add(-time.Second),
		start, start.Add(day), start.Add(2 * day), start.Add(30*day - time.Second), start.Add(30 * day),
	} {
		if _, err := tx.Exec(t.Context(), `INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at)
			VALUES ($1, $2::int::text, $3)`, id, i, at); err != nil {
			t.Fatal(err)
		}
	}
	addGroups := func(starts ...time.Time) {
		t.Helper()
		if _, err := tx.Exec(t.Context(), `INSERT INTO fault_groups (started_at) SELECT unnest($1::timestamptz[])`, starts); err != nil {
			t.Fatal(err)
		}
	}
	assertMetrics := func(want map[string]string) {
		t.Helper()
		var raw string
		if err := tx.QueryRow(t.Context(), monthSQL, "UTC").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatal(err)
		}
		for key, expected := range want {
			if got := string(data[key]); got != expected {
				t.Errorf("%s = %q, want %q", key, got, expected)
			}
		}
	}
	addGroups(start.Add(-30*day-time.Second), start, start.Add(day), start.Add(30*day-time.Second), start.Add(30*day))
	want := map[string]string{
		"raw_firings": "4", "fault_groups": "3", "compression_ratio": "1.3",
		"previous_raw_firings": "3", "previous_fault_groups": "0", "previous_compression_ratio": "null",
	}
	assertMetrics(want)
	addGroups(start.Add(-30*day), start.Add(-time.Second))
	want["previous_fault_groups"], want["previous_compression_ratio"] = "2", "1.5"
	assertMetrics(want)
	if _, err := tx.Exec(t.Context(), `INSERT INTO anomaly_shadow_firings (fingerprint, starts_at, rule)
		VALUES ('shadow', $1, 'host_load_per_core'), ('shadow', $2, 'host_load_per_core')`, start.Add(day), start.Add(-day)); err != nil {
		t.Fatal(err)
	}
	assertMetrics(want)
}
