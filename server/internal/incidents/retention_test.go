package incidents

import (
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"picus/internal/config"
)

func TestListTimelineLimit(t *testing.T) {
	pool := openTestPool(t)
	ctx := t.Context()
	var incID int64
	if err := pool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('timeline-limit', 'Timeline limit', 'P3', 'firing', now(), now()) RETURNING id`).Scan(&incID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO incident_timeline (incident_id, at, kind, text)
		SELECT $1, now() + make_interval(secs => g), 'system', 'entry-' || g
		FROM generate_series(1, $2) g`, incID, maxTimelineEntries+15); err != nil {
		t.Fatal(err)
	}
	entries, err := listTimeline(ctx, pool, incID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxTimelineEntries {
		t.Fatalf("len(listTimeline) = %d, want %d", len(entries), maxTimelineEntries)
	}
	wantNewest := fmt.Sprintf("entry-%d", maxTimelineEntries+15)
	if entries[0].Text != wantNewest {
		t.Fatalf("newest entry = %q, want %q", entries[0].Text, wantNewest)
	}
}

func TestPurgeExpiredBatchReleasesFusionLockBeforeRelated(t *testing.T) {
	pool := openTestPool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := New(pool, nil, config.Defaults(), log)

	old := time.Now().UTC().AddDate(0, 0, -400)
	var incID int64
	if err := pool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, closed_at)
		VALUES ('purge-lock-test', 'Purge lock test', 'P3', 'closed', $1, $1, $1) RETURNING id`, old).Scan(&incID); err != nil {
		t.Fatal(err)
	}
	var cycleID int64
	if err := pool.QueryRow(ctx, `INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at, resolved_at)
		VALUES ($1, 'resolved', $2, $2, $2) RETURNING id`, incID, old).Scan(&cycleID); err != nil {
		t.Fatal(err)
	}

	removed, _, err := svc.PurgeExpiredBatch(ctx, time.Now().UTC().AddDate(0, 0, -30), 1)
	if err != nil {
		t.Fatal(err)
	}
	// The next transaction can see the committed work and take the grouping
	// lock even though none of the soft links have been processed yet.
	var got bool
	var ids, cycleIDs []int64
	if err := pool.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1), incident_ids, cycle_ids
		FROM incident_retention_pending WHERE $2 = ANY(incident_ids)`, int64(fusionLock), incID).Scan(&got, &ids, &cycleIDs); err != nil {
		t.Fatal(err)
	}
	if removed != 1 || !got || len(ids) != 1 || ids[0] != incID || len(cycleIDs) != 1 || cycleIDs[0] != cycleID {
		t.Fatalf("removed=%d lock=%v incident IDs=%v cycle IDs=%v, want 1 true [%d] [%d]", removed, got, ids, cycleIDs, incID, cycleID)
	}
}
