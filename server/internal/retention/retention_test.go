package retention

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/changerun"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/testdb"
)

var database = testdb.New("retention")

func TestMain(m *testing.M) { os.Exit(database.Run(m)) }

// Make a retry job visible from another connection between selecting the
// candidate and deleting it, without relying on timing or a SQL text match.
type retryBeforeDelete struct {
	pgx.Tx
	enqueue func()
}

func (tx retryBeforeDelete) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	tx.enqueue()
	return tx.Tx.Exec(ctx, query, args...)
}

func TestRetentionResumesInterruptedBatch(t *testing.T) {
	db := testdb.New("retention_restart")
	t.Cleanup(db.Close)
	pool := db.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Defaults()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -400)
	cutoff := now.AddDate(0, 0, -cfg.Retention.IncidentsDays)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(query string, args ...any) int64 {
		t.Helper()
		var got int64
		if err := pool.QueryRow(ctx, query, args...).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	check := func(want int64, query string, args ...any) {
		t.Helper()
		if got := id(query, args...); got != want {
			t.Fatalf("%s (%v) = %d, want %d", query, args, got, want)
		}
	}
	inc := id(`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, closed_at)
		VALUES ('interrupted', 'past', 'P2', 'closed', $1, $1, $1) RETURNING id`, old)
	cycle := id(`INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at, resolved_at)
		VALUES ($1, 'resolved', $2, $2, $2) RETURNING id`, inc, old)
	channel := id(`INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('retention', 'webhook', '', ''::bytea) RETURNING id`)
	exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, incident_id, cycle_id, status)
		VALUES ($1, 'resolved', 'incident only', '{}', $2, NULL, 'sent'),
		       ($1, 'resolved', 'cycle only', '{}', NULL, $3, 'sent')`, channel, inc, cycle)
	claimed := id(`INSERT INTO notify_deliveries (channel_id, event, title, message, cycle_id, claimed_at)
		VALUES ($1, 'resolved', 'sending', '{}', $2, now()) RETURNING id`, channel, cycle)
	run := func() int64 {
		return id(`INSERT INTO agent_runs (kind, status) VALUES ('investigation', 'completed') RETURNING id`)
	}
	owned, shared, pageRun := run(), run(), run()
	report := id(`INSERT INTO investigation_reports (incident_id, trigger, status, run_id, earlier_runs)
		VALUES ($1, 'manual', 'confirmed', $2, $3) RETURNING id`, inc, owned, []int64{shared, pageRun})
	published := id(`INSERT INTO investigation_reports (incident_id, trigger, status, earlier_runs)
		VALUES ($1, 'manual', 'confirmed', $2) RETURNING id`, inc, []int64{shared})

	// Stop after the first commit. A different service instance will have no
	// expired incidents left to rediscover, and the reports and sends are new.
	n, _, err := incidents.New(pool, nil, cfg, log).PurgeExpiredBatch(ctx, cutoff, 1)
	if err != nil || n != 1 {
		t.Fatalf("first commit: removed=%d err=%v", n, err)
	}
	check(0, `SELECT count(*) FROM incidents`)
	check(0, `SELECT count(*) FROM incident_alert_cycles`)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	page := id(`INSERT INTO pages (kind, source_type, source_id, visibility, language, current_version)
		VALUES ('investigation', 'report', $1, 'platform', 'en', 1) RETURNING id`, published)
	exec(`INSERT INTO page_versions (page_id, version, doc, resolved, run_id, publish_key, status, object, language, min_role, cover)
		VALUES ($1, 1, '{}', '{}', $2, 'late', 'confirmed', '', 'en', 'viewer', '[]')`, page, pageRun)
	queue := jobs.New(pool, log)
	w := worker{
		pool: pool, log: log, cfg: config.Retention{IncidentsDays: cfg.Retention.IncidentsDays},
		incidents: incidents.New(pool, nil, cfg, log), agent: agent.New(pool, log),
		changes:         changerun.New(pool, queue, nil, actions.New(pool, queue, nil, nil, log), log, changerun.Options{}),
		maxRowsPerTable: 1, batchPause: -1,
	}
	// A failure after deleting the report must roll back its runs as well.
	exec(`CREATE FUNCTION fail_delivery_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'interrupted cleanup'; END; $$;
		CREATE TRIGGER interrupt_cleanup BEFORE DELETE ON notify_deliveries
		FOR EACH ROW EXECUTE FUNCTION fail_delivery_cleanup()`)
	var dbErr *pgconn.PgError
	if err := w.purge(ctx, now); !errors.As(err, &dbErr) || dbErr.Code != "P0001" {
		t.Fatalf("expected injected delivery failure, got %v", err)
	}
	check(1, `SELECT count(*) FROM investigation_reports WHERE id = $1`, report)
	check(3, `SELECT count(*) FROM agent_runs`)
	check(3, `SELECT count(*) FROM notify_deliveries`)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	exec(`ALTER TABLE notify_deliveries DISABLE TRIGGER interrupt_cleanup`)
	purge := func() {
		t.Helper()
		if err := w.purge(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	purge()
	check(0, `SELECT count(*) FROM investigation_reports WHERE id = $1`, report)
	check(0, `SELECT count(*) FROM agent_runs WHERE id = $1`, owned)
	check(2, `SELECT count(*) FROM notify_deliveries`)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	purge()
	purge()
	check(1, `SELECT count(*) FROM notify_deliveries WHERE id = $1`, claimed)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	exec(`UPDATE notify_deliveries SET claimed_at = NULL WHERE id = $1`, claimed)
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		guard := retryBeforeDelete{Tx: tx, enqueue: func() {
			check(0, `SELECT count(*) FROM (SELECT id FROM notify_deliveries WHERE id = $1 FOR UPDATE SKIP LOCKED) locked`, claimed)
			exec(`INSERT INTO jobs (kind, args, max_attempts) VALUES ('notify_send', jsonb_build_object('delivery_id', $1::bigint), 3)`, claimed)
		}}
		n, err := purgeIncidentDeliveries(ctx, guard, []int64{inc}, []int64{cycle}, 1)
		if n != 0 {
			return fmt.Errorf("removed %d deliveries with a concurrent retry", n)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	check(1, `SELECT count(*) FROM jobs WHERE kind = 'notify_send'`)
	purge()
	check(1, `SELECT count(*) FROM notify_deliveries WHERE id = $1`, claimed)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	// A retraction can mark a still-queued send skipped. Its receipt must
	// neither disappear nor consume the next two batches' independent budgets.
	exec(`UPDATE notify_deliveries SET status = 'skipped', retry_blocked_reason = 'recovery_retracted',
		claimed_at = now() - interval '3 minutes' WHERE id = $1`, claimed)
	exec(`INSERT INTO incident_retention_pending (incident_ids, cycle_ids)
		VALUES ('{9300}', '{}'), ('{9301}', '{9302}')`)
	exec(`INSERT INTO investigation_reports (incident_id, trigger, status) VALUES (9300, 'manual', 'confirmed')`)
	exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, cycle_id, status, claimed_at)
		VALUES ($1, 'resolved', 'lost final attempt', '{}', 9302, 'skipped', now() - interval '3 minutes')`, channel)
	purge()
	check(1, `SELECT count(*) FROM notify_deliveries WHERE id = $1`, claimed)
	check(0, `SELECT count(*) FROM investigation_reports WHERE incident_id = 9300`)
	check(0, `SELECT count(*) FROM notify_deliveries WHERE cycle_id = 9302`)
	check(1, `SELECT count(*) FROM incident_retention_pending`)
	exec(`UPDATE jobs SET attempt = max_attempts + 1 WHERE kind = 'notify_send'`)
	exec(`UPDATE notify_deliveries SET claimed_at = now() - interval '1 minute' WHERE id = $1`, claimed)
	purge()
	check(1, `SELECT count(*) FROM notify_deliveries WHERE id = $1`, claimed)
	exec(`UPDATE notify_deliveries SET claimed_at = now() - interval '3 minutes',
		email_reserved_until = now() + interval '5 minutes' WHERE id = $1`, claimed)
	purge()
	check(1, `SELECT count(*) FROM notify_deliveries WHERE id = $1`, claimed)
	exec(`UPDATE notify_deliveries SET email_reserved_until = now() - interval '1 minute' WHERE id = $1`, claimed)
	purge()
	check(0, `SELECT count(*) FROM incident_retention_pending`)
	check(0, `SELECT count(*) FROM notify_deliveries`)

	// Before receipts existed, old cycle-only deliveries and reports could
	// survive a crash. Respect their separate cutoffs and surviving owners.
	w.cfg.NotifyDeliveriesDays = cfg.Retention.NotifyDeliveriesDays
	w.maxRowsPerTable = 10
	exec(`INSERT INTO postmortems (incident_id) VALUES (9101)`)
	exec(`INSERT INTO investigation_reports (incident_id, trigger, status, created_at)
		VALUES (9100, 'manual', 'confirmed', $1), (9101, 'manual', 'confirmed', $1),
		       (9102, 'manual', 'investigating', $1), (9103, 'manual', 'confirmed', now())`, old)
	exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, cycle_id, status, created_at)
		VALUES ($1, 'resolved', 'lost', '{}', 9900, 'sent', $2),
		       ($1, 'resolved', 'in use', '{}', 9901, 'retrying', $2),
		       ($1, 'resolved', 'young', '{}', 9902, 'sent', now())`, channel, old)
	exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, cycle_id, status, created_at, claimed_at)
		VALUES ($1, 'resolved', 'lost skipped', '{}', 9903, 'skipped', $2, $2),
		       ($1, 'resolved', 'retracted', '{}', NULL, 'skipped', $2, NULL),
		       ($1, 'resolved', 'lost claim', '{}', NULL, 'skipped', $2, $2),
		       ($1, 'resolved', 'claim in use', '{}', 9904, 'skipped', $2, now()),
		       ($1, 'resolved', 'recent skip', '{}', NULL, 'skipped', now(), NULL)`, channel, old)
	for range 2 {
		purge()
		check(0, `SELECT count(*) FROM investigation_reports WHERE incident_id = 9100`)
		check(3, `SELECT count(*) FROM investigation_reports WHERE incident_id IN (9101, 9102, 9103)`)
		check(0, `SELECT count(*) FROM notify_deliveries WHERE cycle_id IN (9900, 9903)`)
		check(3, `SELECT count(*) FROM notify_deliveries WHERE cycle_id IN (9901, 9902, 9904)`)
		check(1, `SELECT count(*) FROM notify_deliveries WHERE cycle_id IS NULL`)
		check(0, `SELECT count(*) FROM notify_deliveries WHERE cycle_id IS NULL AND created_at = $1`, old)
		check(1, `SELECT count(*) FROM pages p JOIN investigation_reports r ON r.id = p.report_id
			JOIN page_versions v ON v.page_id = p.id JOIN agent_runs a ON a.id = v.run_id
			WHERE r.id = $1 AND a.id = $2`, published, pageRun)
		check(1, `SELECT count(*) FROM agent_runs WHERE id = $1`, shared)
		check(0, `SELECT count(*) FROM incident_retention_pending`)
	}
}

func TestRetention(t *testing.T) {
	pool := database.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(pool, log)
	cfg := config.Defaults()
	w := worker{
		pool: pool, log: log, incidents: incidents.New(pool, nil, cfg, log),
		changes: changerun.New(pool, queue, nil, actions.New(pool, queue, nil, nil, log), log, changerun.Options{}),
		agent:   agent.New(pool, log),
	}
	now := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -366), now.AddDate(0, 0, -7)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(query string, args ...any) int64 {
		t.Helper()
		var got int64
		if err := pool.QueryRow(ctx, query, args...).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	check := func(want int64, query string, args ...any) {
		t.Helper()
		if got := id(query, args...); got != want {
			t.Errorf("%s (%v) = %d, want %d", query, args, got, want)
		}
	}

	incident := func(key, status string, seen time.Time, ended *time.Time) int64 {
		t.Helper()
		return id(`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, resolved_at, closed_at)
			VALUES ($1, $1, 'P2', $2, $3, $3, CASE WHEN $2 = 'resolved' THEN $4::timestamptz END,
			CASE WHEN $2 = 'closed' THEN $4::timestamptz END) RETURNING id`, key, status, seen, ended)
	}
	expired := incident("expired", "closed", old, &old)
	young := incident("recent", "resolved", recent, &recent)
	firing := incident("firing", "firing", old, nil)
	acknowledged := incident("acknowledged", "acknowledged", old, nil)
	member := incident("active-group-member", "closed", old, &old)
	history := incident("active-group-history", "closed", old, &old)
	recentlyClosed := incident("recently-closed", "closed", old, &recent)
	recentComment := incident("recent-comment", "closed", old, &old)
	investigating := incident("investigating", "resolved", old, &old)
	sharedPrimary := incident("old-primary", "resolved", old, &old)
	withPostmortem := incident("with-postmortem", "closed", old, &old)
	withDraftPage := incident("with-draft-page", "closed", old, &old)
	withPublishedPage := incident("with-published-page", "resolved", old, &old)
	boundaryTime := now.AddDate(0, 0, -365)
	boundary := incident("boundary", "resolved", boundaryTime, &boundaryTime)
	exec(`INSERT INTO incident_timeline (incident_id, at, kind, text) VALUES ($1, $2, 'human', 'recent comment')`, recentComment, recent)
	exec(`INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'investigating')`, investigating)

	group := func(primary int64, members ...int64) int64 {
		t.Helper()
		g := id(`INSERT INTO fault_groups (primary_incident_id, started_at) VALUES ($1, $2) RETURNING id`, primary, old)
		for _, member := range members {
			exec(`INSERT INTO fault_group_members (incident_id, group_id, source) VALUES ($1, $2, 'auto')`, member, g)
			exec(`INSERT INTO fault_group_log (group_id, incident_id, kind, at) VALUES ($1, $2, 'joined', $3)`, g, member, old)
		}
		return g
	}
	expiredGroup := group(expired, expired)
	activeGroup := group(firing, firing, member)
	sharedGroup := group(sharedPrimary, sharedPrimary, young)
	exec(`INSERT INTO fault_group_log (group_id, incident_id, kind, at) VALUES ($1, $2, 'left', $3)`, activeGroup, history, old)
	exec(`INSERT INTO fault_group_log (group_id, kind, at) VALUES ($1, 'primary', $2)`, expiredGroup, old)

	channel := id(`INSERT INTO notify_channels (name, kind, target_hint, credentials) VALUES ('test', 'webhook', '', ''::bytea) RETURNING id`)
	var expiredReport, expiredRun, earlierRun, youngReport int64
	for _, iid := range []int64{expired, young} {
		episode := id(`INSERT INTO incident_episodes (incident_id, group_key, started_at, ended_at) VALUES ($1, 'test', $2, $2) RETURNING id`, iid, old)
		cycle := id(`INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at, resolved_at)
			VALUES ($1, 'resolved', $2, $2, $2) RETURNING id`, iid, old)
		exec(`INSERT INTO incident_alerts (incident_id, fingerprint, status, starts_at) VALUES ($1, 'test', 'resolved', $2)`, iid, old)
		exec(`INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at, ends_at, episode_id)
			VALUES ($1, 'test', $2, $2, $3)`, iid, old, episode)
		exec(`INSERT INTO incident_timeline (incident_id, at, kind, text) VALUES ($1, $2, 'system', 'old activity')`, iid, old)
		exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, incident_id, cycle_id, created_at)
			VALUES ($1, 'resolved', 'incident', '{}', $2, $3, $4),
			       ($1, 'resolved', 'cycle only', '{}', NULL, $3, $4)`, channel, iid, cycle, recent)
		run := id(`INSERT INTO agent_runs (kind, status) VALUES ('investigation', 'completed') RETURNING id`)
		step := id(`INSERT INTO agent_steps (run_id, seq, kind, status, started_at) VALUES ($1, 1, 'tool', 'ok', $2) RETURNING id`, run, old)
		retry := id(`INSERT INTO agent_runs (kind, status) VALUES ('investigation', 'failed') RETURNING id`)
		exec(`INSERT INTO agent_steps (run_id, seq, kind, status, started_at) VALUES ($1, 1, 'tool', 'error', $2)`, retry, old)
		report := id(`INSERT INTO investigation_reports (incident_id, trigger, status, run_id, earlier_runs, evidence)
			VALUES ($1, 'manual', 'confirmed', $2, ARRAY[$3::bigint], jsonb_build_array(jsonb_build_object('step_id', $4::bigint))) RETURNING id`, iid, run, retry, step)
		exec(`INSERT INTO investigation_related (report_id, incident_id, in_group, relation) VALUES ($1, $2, false, 'unknown')`, report, firing)
		if iid == expired {
			expiredReport, expiredRun, earlierRun = report, run, retry
		} else {
			youngReport = report
		}
	}
	groupReport := id(`INSERT INTO investigation_reports (incident_id, group_id, trigger, status)
		VALUES ($1, $2, 'auto', 'skipped') RETURNING id`, young, expiredGroup)
	postmortem := id(`INSERT INTO postmortems (incident_id) VALUES ($1) RETURNING id`, withPostmortem)
	reportPage := func(iid int64, version int) (int64, int64) {
		t.Helper()
		report := id(`INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'confirmed') RETURNING id`, iid)
		page := id(`INSERT INTO pages (kind, source_type, source_id, visibility, language, current_version)
			VALUES ('investigation', 'report', $1, 'platform', 'en', $2) RETURNING id`, report, version)
		return report, page
	}
	draftReport, draftPage := reportPage(withDraftPage, 0)
	publishedReport, publishedPage := reportPage(withPublishedPage, 1)
	exec(`INSERT INTO page_versions (page_id, version, doc, resolved, publish_key, status, object, language, min_role, cover)
		VALUES ($1, 1, '{}', '{}', 'reviewed', 'confirmed', '', 'en', 'viewer', '[]')`, publishedPage)
	exec(`INSERT INTO page_publications (source_type, source_id, publish_key, page_id) VALUES ('report', $1, 'reviewed', $2)`, publishedReport, publishedPage)
	subscriber := id(`INSERT INTO users (username, password_hash, role) VALUES ('subscriber', 'test', 'viewer') RETURNING id`)
	exec(`INSERT INTO page_subscriptions (page_id, user_id, start_version) VALUES ($1, $2, 1)`, publishedPage, subscriber)

	oldNotify := id(`INSERT INTO notify_deliveries (channel_id, event, title, message, status, created_at)
		VALUES ($1, 'test', 'old sent', '{}', 'sent', $2) RETURNING id`, channel, old)
	exec(`INSERT INTO notify_deliveries (channel_id, event, title, message, status, created_at)
		VALUES ($1, 'test', 'recent sent', '{}', 'sent', $2), ($1, 'test', 'held', '{}', 'held', $3),
		       ($1, 'test', 'retrying', '{}', 'retrying', $3)`, channel, recent, old)
	activeCycle := id(`INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
		VALUES ($1, 'firing', $2, $2) RETURNING id`, firing, old)
	resolvingCycle := id(`INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at, resolve_after)
		VALUES ($1, 'resolving', $2, $2, $3) RETURNING id`, acknowledged, old, now)
	endedCycle := id(`INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at, resolved_at)
		VALUES ($1, 'resolved', $2, $2, $2) RETURNING id`, firing, old)
	deliveryCases := []struct {
		name, status    string
		incident, cycle any
		want            int64
	}{
		{"active cycle", "sent", firing, activeCycle, 1},
		{"resolving cycle", "sent", acknowledged, resolvingCycle, 1},
		{"ended cycle", "sent", firing, endedCycle, 0},
		{"muted ended cycle", "muted", firing, endedCycle, 1},
		{"active incident no cycle", "sent", firing, nil, 1},
		{"acknowledged incident no cycle", "sent", acknowledged, nil, 1},
		{"ended incident no cycle", "sent", young, nil, 0},
		{"missing cycle", "sent", young, int64(99999999), 1},
	}
	deliveryIDs := make([]int64, len(deliveryCases))
	for i, tc := range deliveryCases {
		deliveryIDs[i] = id(`INSERT INTO notify_deliveries (channel_id, event, title, message, status, incident_id, cycle_id, created_at)
			VALUES ($1, 'created', $2, '{}', $3, $4, $5, $6) RETURNING id`, channel, tc.name, tc.status, tc.incident, tc.cycle, old)
	}
	exec(`INSERT INTO audit_log (at, actor, action, target) SELECT $1, 'test', 'test.old', '' FROM generate_series(1, 501)`, old)
	exec(`INSERT INTO audit_log (at, actor, action, target) VALUES ($1, 'test', 'test.recent', 'change_run:123'), ($2, 'test', 'test.expired', 'change_run:456')`, recent, old)
	exec(`INSERT INTO topology_presence_changes (object, name, to_state, at) VALUES ('node', 'old', 'online', $1), ('node', 'new', 'online', $2)`, old, recent)
	exec(`INSERT INTO local_alerts (incident_id, fingerprint, labels, annotations, starts_at, ends_at, done)
		VALUES ($1, 'cascade', '{}', '{}', $2, $2, true), ($3, 'old', '{}', '{}', $2, $2, true),
		       ($3, 'new', '{}', '{}', $2, $4, true), ($3, 'firing', '{}', '{}', $2, NULL, false),
		       ($3, 'unpublished', '{}', '{}', $2, $2, false)`, expired, old, young, recent)
	device := id(`INSERT INTO devices (name) VALUES ('retention') RETURNING id`)
	target := id(`INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		VALUES ('prometheus_rules', $1, 'test', 'test') RETURNING id`, device)
	exec(`INSERT INTO managed_deliveries (target_id, sha256, size, status, trigger, requested_by, requested_at, finished_at)
		VALUES ($1, 'old-applied', 0, 'applied', 'manual', 'test', $2, $2),
		       ($1, 'current-applied', 0, 'applied', 'manual', 'test', $2, $2),
		       ($1, 'old-failed', 0, 'failed', 'manual', 'test', $2, $2),
		       ($1, 'recent-failed', 0, 'failed', 'manual', 'test', $2, $3),
		       ($1, 'old-unknown', 0, 'unknown', 'manual', 'test', $2, $2),
		       ($1, 'recent-unknown', 0, 'unknown', 'manual', 'test', $2, $3),
		       ($1, 'running', 0, 'running', 'manual', 'test', $2, NULL)`, target, old, recent)

	if err := w.purge(ctx, now); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int64{"incidents": 14, "notify_deliveries": 16, "audit_log": 503, "topology_presence_changes": 2, "local_alerts": 5, "managed_deliveries": 7} {
		check(want, fmt.Sprintf("SELECT count(*) FROM %s", table))
	}

	w.cfg = cfg.Retention
	// The second run must safely find nothing more to delete.
	for range 2 {
		if err := w.purge(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	check(0, `SELECT count(*) FROM incidents WHERE id = ANY($1)`, []int64{expired, sharedPrimary})
	check(12, `SELECT count(*) FROM incidents WHERE id = ANY($1)`,
		[]int64{young, firing, acknowledged, member, history, recentlyClosed, recentComment, investigating, boundary,
			withPostmortem, withDraftPage, withPublishedPage})
	for _, table := range []string{"incident_alerts", "incident_timeline", "incident_alert_cycles", "incident_alert_generations", "incident_episodes"} {
		check(0, fmt.Sprintf("SELECT count(*) FROM %s WHERE incident_id = $1", table), expired)
		check(1, fmt.Sprintf("SELECT count(*) FROM %s WHERE incident_id = $1", table), young)
	}
	check(0, `SELECT count(*) FROM fault_groups WHERE id = $1`, expiredGroup)
	check(0, `SELECT count(*) FROM fault_group_log WHERE group_id = $1 OR incident_id = $2`, expiredGroup, sharedPrimary)
	check(3, `SELECT count(*) FROM fault_group_log WHERE group_id = $1`, activeGroup)
	check(young, `SELECT primary_incident_id FROM fault_groups WHERE id = $1`, sharedGroup)
	check(0, `SELECT count(*) FROM investigation_reports WHERE id = $1`, expiredReport)
	check(1, `SELECT count(*) FROM investigation_reports WHERE id = $1 AND incident_id = $2 AND group_id = $3`, groupReport, young, expiredGroup)
	check(1, `SELECT count(*) FROM investigation_reports WHERE id = $1 AND jsonb_array_length(evidence) = 1`, youngReport)
	check(0, `SELECT count(*) FROM investigation_related WHERE report_id = $1`, expiredReport)
	check(0, `SELECT count(*) FROM agent_runs WHERE id = ANY($1)`, []int64{expiredRun, earlierRun})
	check(0, `SELECT count(*) FROM agent_steps WHERE run_id = ANY($1)`, []int64{expiredRun, earlierRun})
	check(1, `SELECT count(*) FROM postmortems WHERE id = $1 AND incident_id = $2`, postmortem, withPostmortem)
	check(2, `SELECT count(*) FROM investigation_reports WHERE id = ANY($1)`, []int64{draftReport, publishedReport})
	check(2, `SELECT count(*) FROM pages WHERE id = ANY($1)`, []int64{draftPage, publishedPage})
	check(1, `SELECT count(*) FROM page_publications WHERE page_id = $1`, publishedPage)
	check(1, `SELECT count(*) FROM page_subscriptions WHERE page_id = $1 AND user_id = $2`, publishedPage, subscriber)
	check(0, `SELECT count(*) FROM notify_deliveries WHERE incident_id = $1 OR id = $2`, expired, oldNotify)
	check(5, `SELECT count(*) FROM notify_deliveries WHERE channel_id = $1 AND id <> ALL($2)`, channel, deliveryIDs)
	for i, tc := range deliveryCases {
		if got := id(`SELECT count(*) FROM notify_deliveries WHERE id = $1`, deliveryIDs[i]); got != tc.want {
			t.Errorf("%s: deliveries remaining = %d, want %d", tc.name, got, tc.want)
		}
	}
	check(1, `SELECT count(*) FROM audit_log WHERE actor = 'test' AND action = 'test.recent'`)
	check(0, `SELECT count(*) FROM audit_log WHERE actor = 'test' AND action <> 'test.recent'`)
	check(1, `SELECT count(*) FROM topology_presence_changes WHERE name = 'new'`)
	check(0, `SELECT count(*) FROM topology_presence_changes WHERE name = 'old'`)
	check(3, `SELECT count(*) FROM local_alerts WHERE fingerprint IN ('new', 'firing', 'unpublished')`)
	check(0, `SELECT count(*) FROM local_alerts WHERE fingerprint IN ('old', 'cascade')`)
	check(4, `SELECT count(*) FROM managed_deliveries WHERE target_id = $1 AND sha256 IN ('current-applied', 'recent-failed', 'recent-unknown', 'running')`, target)
	check(0, `SELECT count(*) FROM managed_deliveries WHERE target_id = $1 AND sha256 IN ('old-applied', 'old-failed', 'old-unknown')`, target)
}

func TestRetentionActionRequests(t *testing.T) {
	db := testdb.New("retention_approvals")
	t.Cleanup(db.Close)
	pool, ctx := db.Pool(t), t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(pool, log)
	w := worker{
		pool: pool, log: log, cfg: config.Retention{AuditDays: 30, ManagedDeliveriesDays: 30},
		changes:         changerun.New(pool, queue, nil, actions.New(pool, queue, nil, nil, log), log, changerun.Options{}),
		maxRowsPerTable: 5, batchPause: -1,
	}
	now := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int, sql string) {
		t.Helper()
		var got int
		if err := pool.QueryRow(ctx, sql).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d, want %d, err %v", sql, got, want, err)
		}
	}
	// Older protected rows outnumber the per-run cap. The six eligible statuses
	// still drain in two passes, without touching missing timestamps or the cutoff.
	exec(`WITH wf AS (INSERT INTO workflows (name, trigger_type) VALUES ('test', 'manual') RETURNING id),
		runs AS (INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
			SELECT id, 1, 'manual', unnest(ARRAY['queued','running','waiting']) FROM wf RETURNING id)
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status,
			expires_at, finished_at, origin_kind, origin_id)
		SELECT 'diag.collect', '[]', 'low', 1, 'workflow', 'workflow', 'op', 'cancelled',
			'2025-01-01', '2025-01-01', 'workflow', id FROM runs;
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at, finished_at)
		SELECT 'diag.collect', '[]', 'low', 1, name, 'manual', 'op', state, '2025-01-01', ended
		FROM (VALUES ('source','expired',timestamptz '2025-01-01'), ('link','rejected','2025-01-01'),
			('group','cancelled','2025-01-01'), ('step','expired','2025-01-01'),
			('report','succeeded','2025-01-01'), ('postmortem','failed','2025-01-01'),
			('incident','unknown','2025-01-01'), ('boundary','rejected','2026-01-01 00:00:00+00'),
			('no-event','cancelled',NULL), ('pending','pending',NULL), ('approved','approved',NULL), ('running','running',NULL)
		) AS f(name,state,ended);
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at, finished_at)
		SELECT 'diag.collect', '[]', 'low', 1, 'eligible', 'manual', 'op', state, '2025-10-01', '2025-10-01'
		FROM unnest(ARRAY['succeeded','failed','unknown','rejected','expired','cancelled']) AS state`)

	// Even a legacy request with a non-change source must respect the FK owners.
	exec(`WITH person AS (INSERT INTO users (username, password_hash, role) VALUES ('op', 'test', 'operator') RETURNING id),
		rev AS (INSERT INTO change_skill_revisions (skill_name, revision, component, source_outcome, source_closed_at, evidence, plan, author_id)
			SELECT 'test', 1, 'test', 'success', now(), '{}', '{}', id FROM person RETURNING id),
		run AS (INSERT INTO change_runs (revision_id, skill_name, revision, content_digest, component, from_version, to_version,
			bindings, plan, plan_digest, scope_key, requested_by_id, requested_by, expires_at, group_request_id)
			SELECT rev.id, 'test', 1, 'digest', 'test', 'v1', 'v2', '{}', '{}', 'plan', 'scope', person.id, 'op', now(), a.id
			FROM rev CROSS JOIN person CROSS JOIN action_requests a WHERE a.reason = 'group' RETURNING id)
		INSERT INTO change_run_steps (run_id, seq, plan_step, role, device_id, phase, approval, request_id)
		SELECT run.id, 1, 'step', 'node', 1, 'change', 'per_step', a.id FROM run CROSS JOIN action_requests a WHERE a.reason = 'step'`)
	exec(`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('current', 'test', 'P2', 'firing', now(), now()), ('history', 'test', 'P2', 'closed', now(), now());
		INSERT INTO postmortems (incident_id) SELECT id FROM incidents WHERE group_key = 'history';
		INSERT INTO investigation_reports (incident_id, trigger, status) SELECT id, 'manual', 'confirmed' FROM incidents WHERE group_key = 'history';
		UPDATE action_requests SET origin_kind = 'investigation', origin_id = (SELECT id FROM investigation_reports) WHERE reason = 'report';
		UPDATE action_requests SET incident_id = (SELECT incident_id FROM postmortems) WHERE reason = 'postmortem';
		UPDATE action_requests SET incident_id = (SELECT id FROM incidents WHERE group_key = 'current') WHERE reason = 'incident'`)
	// Only the older page version references these requests. Its source access
	// and the resolved action link remain valid until the version is pruned.
	exec(`WITH device AS (INSERT INTO devices (name) VALUES ('retention') RETURNING id),
		target AS (INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
			SELECT 'prometheus_rules', id, 'op', 'op' FROM device RETURNING id)
		INSERT INTO managed_deliveries (target_id, sha256, size, status, trigger, requested_by, requested_at, finished_at)
		SELECT id, 'test', 0, 'rejected', 'manual', 'op', '2025-01-01', '2025-01-01' FROM target;
		INSERT INTO pages (kind, source_type, source_id, visibility, language, current_version)
		SELECT 'investigation', 'report', id, 'platform', 'en', 2 FROM investigation_reports;
		INSERT INTO page_versions (page_id, version, doc, resolved, publish_key, status, object, language, min_role, cover)
		SELECT id, 1, '{}', json_build_object('sources', json_build_array(
			json_build_object('source_type', 'approval', 'source_id', (SELECT id FROM action_requests WHERE reason = 'source')),
			json_build_object('source_type', 'approval', 'source_id', (SELECT approval_id FROM managed_deliveries))),
			'blocks', json_build_array(json_build_object('type', 'action_list', 'data', json_build_object('items',
				json_build_array(json_build_object('kind', 'approval', 'request_id', (SELECT id FROM action_requests WHERE reason = 'link'))))))),
			'old', 'confirmed', '', 'en', 'viewer', '[]' FROM pages;
		INSERT INTO page_versions (page_id, version, doc, resolved, publish_key, status, object, language, min_role, cover)
		SELECT id, 2, '{}', '{}', 'new', 'confirmed', '', 'en', 'viewer', '[]' FROM pages`)
	for _, remaining := range []int{1, 0, 0} {
		if err := w.purge(ctx, now); err != nil {
			t.Fatal(err)
		}
		check(remaining, `SELECT count(*) FROM action_requests WHERE reason = 'eligible'`)
		check(15, `SELECT count(*) FROM action_requests WHERE reason <> 'eligible'`)
		check(1, `SELECT count(*) FROM managed_deliveries`)
	}
	exec(`DELETE FROM page_versions WHERE version = 1;
		UPDATE workflow_runs SET status = 'interrupted', finished_at = now()`)
	if err := w.purge(ctx, now); err != nil {
		t.Fatal(err)
	}
	check(0, `SELECT count(*) FROM action_requests WHERE reason IN ('source', 'link', 'workflow')`)
	check(0, `SELECT count(*) FROM managed_deliveries`)
}

func TestRetentionExtraTablesAndRowCap(t *testing.T) {
	pool := database.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(pool, log)
	cfg := config.Defaults()
	w := worker{
		pool: pool, log: log, cfg: cfg.Retention,
		incidents:       incidents.New(pool, nil, cfg, log),
		changes:         changerun.New(pool, queue, nil, actions.New(pool, queue, nil, nil, log), log, changerun.Options{}),
		agent:           agent.New(pool, log),
		maxRowsPerTable: 5,
		batchPause:      -1,
	}
	now := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -400), now.AddDate(0, 0, -5)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	countOf := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// topology_removals: 8 old rows (tests per-run row cap of 5) + 1 recent row.
	exec(`INSERT INTO topology_removals (kind, key, removed_at)
		SELECT 'host', 'old-' || g, $1 FROM generate_series(1, 8) g`, old)
	exec(`INSERT INTO topology_removals (kind, key, removed_at) VALUES ('host', 'recent', $1)`, recent)

	// edge_enrollment_tokens: 1 expired old + 1 recent + 1 future.
	exec(`INSERT INTO edge_enrollment_tokens (token_hash, created_by, expires_at)
		VALUES ('\x01'::bytea, 'admin', $1), ('\x02'::bytea, 'admin', $2), ('\x03'::bytea, 'admin', $3)`,
		old, recent, now.Add(time.Hour))

	// action_requests: old completed manual (deleted), recent completed manual (kept),
	// old pending manual (kept), old completed change_run (kept).
	exec(`INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at, finished_at)
		VALUES ('files.cleanup', '[]', 'low', 1, 'old-done', 'manual', 'op', 'succeeded', $1, $1),
		       ('files.cleanup', '[]', 'low', 1, 'recent-done', 'manual', 'op', 'succeeded', $2, $2),
		       ('files.cleanup', '[]', 'low', 1, 'old-pending', 'manual', 'op', 'pending', $1, NULL),
		       ('files.cleanup', '[]', 'low', 1, 'old-change', 'change_run', 'op', 'succeeded', $1, $1)`,
		old, recent)

	if err := w.purge(ctx, now); err != nil {
		t.Fatal(err)
	}
	// Cap of 5 means 8 - 5 = 3 old topology_removals remain plus 1 recent = 4 total.
	if got := countOf(`SELECT count(*) FROM topology_removals`); got != 4 {
		t.Fatalf("topology_removals after capped run = %d, want 4", got)
	}
	// Second run cleans up the remaining 3 old rows, leaving only the recent one.
	if err := w.purge(ctx, now); err != nil {
		t.Fatal(err)
	}
	if got := countOf(`SELECT count(*) FROM topology_removals`); got != 1 {
		t.Fatalf("topology_removals after second run = %d, want 1", got)
	}
	if got := countOf(`SELECT count(*) FROM edge_enrollment_tokens`); got != 2 {
		t.Fatalf("edge_enrollment_tokens remaining = %d, want 2", got)
	}
	if got := countOf(`SELECT count(*) FROM action_requests WHERE reason = 'old-done'`); got != 0 {
		t.Fatalf("old completed manual action_request still exists: %d", got)
	}
	if got := countOf(`SELECT count(*) FROM action_requests WHERE reason IN ('recent-done', 'old-pending', 'old-change')`); got != 3 {
		t.Fatalf("preserved action_requests = %d, want 3", got)
	}
}
