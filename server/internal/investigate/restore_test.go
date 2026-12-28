package investigate

import (
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/testdb"
)

func TestQuarantineRestoredInvestigations(t *testing.T) {
	// The package's shared queue is already live. Restore into an idle database.
	db := testdb.New("investigate_restore")
	defer db.Close()
	pool := db.Pool(t)
	ctx := t.Context()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(sql string) {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, sql).Scan(&ok); err != nil || !ok {
			t.Fatalf("%s: got %t, err %v", sql, ok, err)
		}
	}
	exec(`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		SELECT n::text, 'incident', 'P4', 'firing', now() - interval '1 hour', now() FROM generate_series(1, 4) n;
		INSERT INTO fault_groups (primary_incident_id, started_at) SELECT id, started_at FROM incidents WHERE id = 3;
		INSERT INTO fault_group_members (incident_id, group_id, source) SELECT primary_incident_id, id, 'auto' FROM fault_groups;
		INSERT INTO investigation_reports (incident_id, trigger, status, retry_at)
		VALUES (1, 'auto', 'queued', now() + interval '1 hour'), (2, 'auto', 'investigating', NULL),
			(4, 'manual', 'queued', NULL), (1, 'auto', 'confirmed', NULL);
		UPDATE investigation_reports SET run_id = 27, evidence = '[{"id":1}]', earlier_runs = '{25,26}' WHERE incident_id = 2;
		INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, reason_params)
		SELECT id, 'auto', 'skipped', 'severity_off', jsonb_build_object('episode_started_at', started_at) FROM incidents WHERE id = 3;
		INSERT INTO jobs (kind, args, max_attempts, run_at) VALUES
			('investigation_run', '{"report_id":1}', 3, 'infinity'),
			('investigation_group_note', '{"report_id":2,"incident_id":3}', 3, now()),
			('investigation_persist', '{}', 1, now())`)

	for _, want := range []int64{4, 0} {
		var got int64
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			got, err = QuarantineRestored(ctx, tx)
			return err
		})
		if err != nil || got != want {
			t.Fatalf("quarantine: got %d, err %v, want %d", got, err, want)
		}
	}
	log := slog.Default()
	m := &Module{pool: pool, log: log, queue: jobs.New(pool, log), maxRetries: 2, persistAfter: time.Minute,
		incidents: incidents.New(pool, nil, config.Defaults(), log)}
	if err := m.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	m.queueNext(ctx)
	if err := m.persisted(ctx); err != nil {
		t.Fatal(err)
	}
	check(`SELECT count(*) = 3 FROM investigation_reports WHERE status = 'failed' AND reason_code = 'interrupted'
		AND retry_at IS NULL AND finished_at IS NOT NULL`)
	check(`SELECT run_id = 27 AND evidence = '[{"id":1}]' AND earlier_runs = '{25,26}' AND model_retries = 0
		FROM investigation_reports WHERE incident_id = 2`)
	check(`SELECT count(*) = 1 FROM investigation_reports WHERE status = 'confirmed'`)
	check(`SELECT count(*) = 1 AND bool_and(kind = 'investigation_persist') FROM jobs`)

	// A new episode on the same incident may trigger the periodic rule again.
	exec(`INSERT INTO incident_episodes (incident_id, group_key, started_at)
		SELECT id, group_key, now() - interval '5 minutes' FROM incidents WHERE id = 3;
		INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, reason_params)
		SELECT incident_id, 'auto', 'skipped', 'severity_off', jsonb_build_object('episode_started_at', started_at)
		FROM incident_episodes WHERE incident_id = 3`)
	if err := m.persisted(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.startManual(ctx, auth.User{Username: "operator"}, 1, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	check(`SELECT count(*) = 2 AND bool_and((r.incident_id, r.trigger) IN ((3, 'auto'), (1, 'manual')))
		FROM jobs j JOIN investigation_reports r ON r.id::text = j.args->>'report_id'
		WHERE j.kind = 'investigation_run' AND r.status = 'queued'`)
}
