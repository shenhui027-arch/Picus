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
			firstID := insertMonthEpisode(t, tx, incidentID, first)
			secondID := insertMonthEpisode(t, tx, incidentID, second)

			if _, err := tx.Exec(t.Context(), `INSERT INTO postmortems(incident_id, episode_id, status, action_items)
                VALUES ($1, $2, 'confirmed', '[{"text":"First","status":"done"}]'),
                       ($1, $3, 'draft', '[{"text":"Second","status":"done"}]')`, incidentID, firstID, secondID); err != nil {
				t.Fatal(err)
			}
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
			var status string
			if err := tx.QueryRow(t.Context(), `SELECT jsonb_array_length(payload::jsonb->'rows'),
				payload::jsonb #>> '{rows,0,root_cause}', payload::jsonb #>> '{rows,0,postmortem}' FROM (`+monthSQL+`) AS month(payload)`, "UTC").Scan(&count, &cause, &status); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("got %d major rows, want 1", count)
			}
			if tc.includeSecond && status != "draft" || !tc.includeSecond && status != "confirmed" {
				t.Fatalf("major row has status %s from the wrong episode", status)
			}
			var actions int
			if err := tx.QueryRow(t.Context(), `SELECT (payload::jsonb->>'total')::int FROM (`+monthActionsSQL+`) AS month(payload)`, "UTC").Scan(&actions); err != nil {
				t.Fatal(err)
			}
			wantActions := 1
			if tc.first > 0 && tc.includeSecond {
				wantActions++
			}
			if actions != wantActions {
				t.Fatalf("got %d actions, want %d", actions, wantActions)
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

func TestMonthAdoptionExcludesRecordedRootCauses(t *testing.T) {
	tx, start := beginMonthQueryTest(t)
	current, previous := start.Add(time.Hour), start.Add(-time.Hour)
	incidentID := insertMonthIncident(t, tx, previous)
	if _, err := tx.Exec(t.Context(), `INSERT INTO investigation_reports
		(incident_id, trigger, status, finished_at, manual_review) VALUES
		($1, 'manual', 'confirmed', $2, NULL),
		($1, 'manual', 'rejected', $2, NULL),
		($1, 'manual', 'confirmed', $2, '{"status":"inconclusive"}'),
		($1, 'manual', 'rejected', $3, NULL),
		($1, 'manual', 'confirmed', $3, '{"status":"failed"}')`, incidentID, current, previous); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := tx.QueryRow(t.Context(), monthSQL, "UTC").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Current  *float64 `json:"adoption_pct"`
		Previous *float64 `json:"previous_adoption_pct"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.Current == nil || *got.Current != 50 || got.Previous == nil || *got.Previous != 0 {
		t.Fatalf("want adoption 50%% current and 0%% prior, got %s", raw)
	}
}

func TestMonthCompressionCountsGroupsOfPeriodFirings(t *testing.T) {
	const day = 24 * time.Hour
	addGroup := func(t *testing.T, tx pgx.Tx, startedAt time.Time, incidentIDs ...int64) {
		t.Helper()
		var groupID int64
		if err := tx.QueryRow(t.Context(), `INSERT INTO fault_groups (started_at) VALUES ($1) RETURNING id`, startedAt).Scan(&groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), `INSERT INTO fault_group_members (incident_id, group_id, source)
			SELECT unnest($1::bigint[]), $2, 'auto'`, incidentIDs, groupID); err != nil {
			t.Fatal(err)
		}
	}
	addFirings := func(t *testing.T, tx pgx.Tx, incidentID int64, starts ...time.Time) {
		t.Helper()
		if _, err := tx.Exec(t.Context(), `INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at)
			SELECT $1, 'alert', unnest($2::timestamptz[])`, incidentID, starts); err != nil {
			t.Fatal(err)
		}
	}
	type metrics struct {
		firings, groups, ratio string
	}
	noFirings := metrics{"0", "0", "null"}
	assertMetrics := func(t *testing.T, tx pgx.Tx, current, previous metrics) {
		t.Helper()
		var raw string
		if err := tx.QueryRow(t.Context(), monthSQL, "UTC").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatal(err)
		}
		for key, expected := range map[string]string{
			"raw_firings": current.firings, "fault_groups": current.groups, "compression_ratio": current.ratio,
			"previous_raw_firings": previous.firings, "previous_fault_groups": previous.groups, "previous_compression_ratio": previous.ratio,
		} {
			if got := string(data[key]); got != expected {
				t.Errorf("%s = %q, want %q", key, got, expected)
			}
		}
	}

	t.Run("cross-period and current groups", func(t *testing.T) {
		tx, start := beginMonthQueryTest(t)
		aStart, bStart := start.Add(-time.Minute), start.Add(day)
		a := insertMonthIncident(t, tx, aStart)
		b := insertMonthIncident(t, tx, bStart)
		addGroup(t, tx, aStart, a)
		addGroup(t, tx, bStart, b)

		assertMetrics(t, tx, noFirings, noFirings)
		addFirings(t, tx, a, start)
		assertMetrics(t, tx, metrics{"1", "1", "1.0"}, noFirings)
		addFirings(t, tx, b, bStart)
		assertMetrics(t, tx, metrics{"2", "2", "1.0"}, noFirings)
	})

	t.Run("multiple firings in one group", func(t *testing.T) {
		tx, start := beginMonthQueryTest(t)
		first := insertMonthIncident(t, tx, start)
		second := insertMonthIncident(t, tx, start.Add(day))
		addGroup(t, tx, start, first, second)
		addFirings(t, tx, first, start, start.Add(time.Hour))
		addFirings(t, tx, second, start.Add(day))
		assertMetrics(t, tx, metrics{"3", "1", "3.0"}, noFirings)
	})

	t.Run("each ungrouped incident counts once", func(t *testing.T) {
		tx, start := beginMonthQueryTest(t)
		first := insertMonthIncident(t, tx, start)
		second := insertMonthIncident(t, tx, start.Add(day))
		addFirings(t, tx, first, start, start.Add(time.Hour))
		addFirings(t, tx, second, start.Add(day))
		assertMetrics(t, tx, metrics{"3", "2", "1.5"}, noFirings)
	})

	t.Run("period boundaries and shadow firings", func(t *testing.T) {
		tx, start := beginMonthQueryTest(t)
		previousStart := start.Add(-30 * day)
		groupStart := previousStart.Add(-day)
		first := insertMonthIncident(t, tx, groupStart)
		second := insertMonthIncident(t, tx, previousStart)
		addGroup(t, tx, groupStart, first, second)
		addFirings(t, tx, first, previousStart, start.Add(-time.Second), start)
		addFirings(t, tx, second, start.Add(-day))
		current, previous := metrics{"1", "1", "1.0"}, metrics{"3", "1", "3.0"}
		assertMetrics(t, tx, current, previous)

		addFirings(t, tx, first, previousStart.Add(-time.Second), start.Add(30*day))
		assertMetrics(t, tx, current, previous)

		if _, err := tx.Exec(t.Context(), `INSERT INTO anomaly_shadow_firings (fingerprint, starts_at, rule)
			VALUES ('shadow', $1, 'host_load_per_core'), ('shadow', $2, 'host_load_per_core')`, start.Add(day), start.Add(-day)); err != nil {
			t.Fatal(err)
		}
		assertMetrics(t, tx, current, previous)
	})
}
