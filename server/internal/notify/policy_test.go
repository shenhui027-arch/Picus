package notify

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/catalog"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/store"
	"picus/internal/testdb"
)

// usePolicies makes the three alert catalogs the built-in ones plus these site files, and puts the
// built-in ones back when the test ends.
func usePolicies(t *testing.T, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(root string) {
		for _, dir := range []string{"time-intervals", "inhibit-rules", "notification-policies"} {
			d, _ := catalog.Lookup(dir)
			apply, err := d.Build(root)
			if err != nil {
				t.Fatalf("%s: %v", dir, err)
			}
			apply()
		}
	}
	activate(root)
	t.Cleanup(func() { activate(t.TempDir()) })
}

func labelledIncident(t *testing.T, labels string) incidents.Change {
	t.Helper()
	ctx := context.Background()
	var id, cycle int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, description, severity, status, service, labels, started_at, last_seen_at)
		VALUES ($1, '订单服务异常', '', 'P1', 'firing', 'order', $2, now(), now()) RETURNING id`,
		fmt.Sprintf("policy:%d", channelSeq.Add(1)), labels).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO incident_alert_cycles (incident_id, status, trigger_count, opened_at, last_triggered_at)
		VALUES ($1, 'firing', 1, now(), now()) RETURNING id`, id).Scan(&cycle); err != nil {
		t.Fatal(err)
	}
	inc, err := incidents.CardIncident(ctx, testPool, id, cycle)
	if err != nil {
		t.Fatal(err)
	}
	return incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: inc, Cycle: inc.Activity}
}

func tick(t *testing.T) {
	t.Helper()
	if err := (&policyTickWorker{service: testService}).Work(context.Background(), &jobs.Job[policyTickArgs]{}); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyTickCommitsBatchesAndRetriesWithoutDuplicates(t *testing.T) {
	db := testdb.New("notify_policy")
	defer db.Close()
	pool := db.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker := &policyTickWorker{service: &Service{pool: pool, queue: jobs.New(pool, log), loc: time.UTC, log: log}}
	usePolicies(t, map[string]string{
		"notification-policies/default.yaml": "name: default\nchannels: [batch-channel]\nrepeat_interval: 1m\n",
	})
	const total = 2*policyTickBatchSize + 2
	if _, err := pool.Exec(ctx, `WITH channel AS (
		INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('batch-channel', 'wecom', '', '') RETURNING id
	), subjects AS (
		INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		SELECT 'batch:' || n, 'Alert', 'P1', 'firing', now(), now() FROM generate_series(1, $1::int) n ORDER BY n
		RETURNING id
	), cycles AS (
		INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
		SELECT id, 'firing', now(), now() FROM subjects ORDER BY id RETURNING id, incident_id
	)
	INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, status, sent_at)
	SELECT channel.id, 'created', cycles.incident_id, cycles.id, 'Alert', '{}', 'sent', now() - interval '2 minutes'
	FROM cycles CROSS JOIN channel`, total); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`INSERT INTO notify_deliveries (channel_id, event, title, message, status)
		SELECT id, 'created', 'orphan', '{}', 'muted' FROM notify_channels WHERE name = 'batch-channel';
		CREATE FUNCTION reject_reminder() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF (SELECT group_key FROM incidents WHERE id = NEW.incident_id) = TG_ARGV[0] THEN
				RAISE EXCEPTION 'injected reminder failure';
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER reject_reminder BEFORE INSERT ON notify_deliveries
		FOR EACH ROW WHEN (NEW.event = 'updated') EXECUTE FUNCTION reject_reminder('batch:%d')`, policyTickBatchSize+2)); err != nil {
		t.Fatal(err)
	}
	assertReminders := func(want int) {
		t.Helper()
		var count, cycles, queued int
		err := pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT cycle_id), (SELECT count(*) FROM jobs WHERE kind = 'notify_send')
			FROM notify_deliveries WHERE event = 'updated'`).Scan(&count, &cycles, &queued)
		if err != nil || count != want || cycles != want || queued != want {
			t.Fatalf("reminders = %d, distinct cycles = %d, jobs = %d, want %d of each: %v", count, cycles, queued, want, err)
		}
	}
	if err := worker.Work(ctx, nil); err == nil || !strings.Contains(err.Error(), "injected reminder failure") {
		t.Fatalf("second batch should fail: %v", err)
	}
	// The first and third batches commit, while every reminder in the second batch rolls back.
	assertReminders(total - policyTickBatchSize)
	var orphanStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM notify_deliveries WHERE title = 'orphan'`).Scan(&orphanStatus); err != nil || orphanStatus != "failed" {
		t.Fatalf("orphan status = %q, want failed: %v", orphanStatus, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_reminder ON notify_deliveries`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := worker.Work(ctx, nil); err != nil {
			t.Fatal(err)
		}
		assertReminders(total)
	}
}

func deliveriesOf(t *testing.T, cycle int64) map[int64][]Delivery {
	t.Helper()
	out := map[int64][]Delivery{}
	for _, d := range allDeliveries(t) {
		var c *int64
		if err := testPool.QueryRow(context.Background(), `SELECT cycle_id FROM notify_deliveries WHERE id = $1`, d.ID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c != nil && *c == cycle {
			out[d.ChannelID] = append(out[d.ChannelID], d)
		}
	}
	return out
}

func settlePolicyCycle(t *testing.T, opened incidents.Change, quiet bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `UPDATE incident_alert_cycles SET status = 'resolved', resolved_at = now(), quiet = $2
		WHERE id = $1`, opened.Cycle.ID, quiet); err != nil {
		t.Fatal(err)
	}
	settled, err := incidents.CardIncident(ctx, testPool, opened.Incident.ID, opened.Cycle.ID)
	if err != nil {
		t.Fatal(err)
	}
	commitChange(t, incidents.Change{Kind: incidents.ChangeCycleSettled, Incident: settled, Cycle: settled.Activity, Quiet: quiet})
}

const (
	muteAllDay = `times: [{start_time: "00:00", end_time: "24:00"}]`
	muteInPast = `years: ["1999"]`
)

func windowPolicies(channel, window string) map[string]string {
	return map[string]string{
		"time-intervals/night.yaml":          "name: night\ntimes:\n  - " + window + "\n",
		"notification-policies/default.yaml": fmt.Sprintf("name: default\nchannels: [%q]\nmute_time_intervals: [night]\n", channel),
	}
}

// The policies pick the channels; a time window holds a notification back until it opens; a
// recovery goes only where the alert went; a channel is reminded once per repeat interval.
func TestPoliciesChooseChannelsTimeWindowsAndRepeats(t *testing.T) {
	setup(t)
	oncallHook := newReceiver(t, always(200, okDingTalk))
	opsHook := newReceiver(t, always(200, okDingTalk))
	oncall := newChannel(t, "wecom", oncallHook.URL+"/send?key=k", "")
	ops := newChannel(t, "wecom", opsHook.URL+"/send?key=k", "")
	policies := func(window string) map[string]string {
		return map[string]string{
			"time-intervals/night.yaml":           "name: night\ntimes:\n  - " + window + "\n",
			"notification-policies/default.yaml":  "name: default\nchannels: []\n",
			"notification-policies/critical.yaml": fmt.Sprintf("name: critical\nparent: default\nmatchers: [{label: severity, op: \"=\", value: critical}]\nchannels: [%q]\nrepeat_interval: 1m\n", oncall.Name),
			"notification-policies/warning.yaml":  fmt.Sprintf("name: warning\nparent: default\nmatchers: [{label: severity, op: \"=\", value: warning}]\nchannels: [%q]\nmute_time_intervals: [night]\n", ops.Name),
		}
	}
	usePolicies(t, policies(muteAllDay))

	critical := labelledIncident(t, `{"severity": "critical"}`)
	warning := labelledIncident(t, `{"severity": "warning"}`)
	commitChange(t, critical)
	commitChange(t, warning)
	waitFor(t, 15*time.Second, "the critical alert to reach the on-call channel", func() bool {
		got := deliveriesOf(t, critical.Cycle.ID)
		return len(got) == 1 && len(got[oncall.ID]) == 1 && got[oncall.ID][0].Status == "sent"
	})
	held := deliveriesOf(t, warning.Cycle.ID)
	if len(held) != 1 || len(held[ops.ID]) != 1 || held[ops.ID][0].Status != "muted" {
		t.Fatalf("the warning inside its mute window: %+v", held)
	}

	// The window closes: the held notification goes out, once.
	usePolicies(t, policies(muteInPast))
	tick(t)
	tick(t)
	waitFor(t, 15*time.Second, "the held warning to be sent", func() bool {
		got := deliveriesOf(t, warning.Cycle.ID)[ops.ID]
		return len(got) == 1 && got[0].Status == "sent"
	})

	// Past the repeat interval the on-call channel is reminded, once per interval.
	if _, err := testPool.Exec(context.Background(), `UPDATE notify_deliveries SET sent_at = now() - interval '2 minutes', created_at = now() - interval '2 minutes'
		WHERE cycle_id = $1`, critical.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(t.Context(), `INSERT INTO incident_alerts
		(incident_id, fingerprint, status, starts_at, suppressed_at, silenced_by)
		VALUES ($1, 'critical', 'firing', now(), now(), ARRAY['s1'])`, critical.Incident.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	if got := deliveriesOf(t, critical.Cycle.ID)[oncall.ID]; len(got) != 1 {
		t.Fatalf("suppressed alert received a reminder: %+v", got)
	}
	if _, err := testPool.Exec(t.Context(), `UPDATE incident_alerts SET suppressed_at = NULL, silenced_by = '{}'
		WHERE incident_id = $1`, critical.Incident.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	tick(t)
	got := deliveriesOf(t, critical.Cycle.ID)[oncall.ID]
	if len(got) != 2 || got[0].Event != "updated" {
		t.Fatalf("after the repeat interval: %+v", got)
	}

	// The recovery goes to the channel that was told, not to the one that never was.
	settlePolicyCycle(t, critical, false)
	after := deliveriesOf(t, critical.Cycle.ID)
	if len(after[oncall.ID]) != 3 || after[oncall.ID][0].Event != "resolved" || len(after[ops.ID]) != 0 {
		t.Fatalf("recovery: %+v", after)
	}
}

func TestRecoverySurvivesPolicyChange(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mutedRecovery bool
	}{
		{name: "removed before recovery"},
		{name: "removed while recovery is muted", mutedRecovery: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t)
			hook := newReceiver(t, always(200, okDingTalk))
			original := newChannel(t, "wecom", hook.URL+"/send?key=original", "")
			replacement := newChannel(t, "wecom", hook.URL+"/send?key=replacement", "")
			usePolicies(t, windowPolicies(original.Name, muteInPast))
			firing := labelledIncident(t, `{"severity":"warning"}`)
			commitChange(t, firing)
			waitFor(t, 15*time.Second, "the original channel to receive the alert", func() bool {
				got := deliveriesOf(t, firing.Cycle.ID)[original.ID]
				return len(got) == 1 && got[0].Status == "sent"
			})
			if tc.mutedRecovery {
				usePolicies(t, windowPolicies(original.Name, muteAllDay))
				settlePolicyCycle(t, firing, false)
				got := deliveriesOf(t, firing.Cycle.ID)[original.ID]
				if len(got) != 2 || got[0].Event != "resolved" || got[0].Status != "muted" {
					t.Fatalf("recovery inside its mute window: %+v", got)
				}
			}
			usePolicies(t, windowPolicies(replacement.Name, muteAllDay))
			if tc.mutedRecovery {
				tick(t)
			} else {
				settlePolicyCycle(t, firing, false)
			}
			waitFor(t, 15*time.Second, "recovery to reach the original channel", func() bool {
				got := deliveriesOf(t, firing.Cycle.ID)[original.ID]
				return len(got) == 2 && got[0].Event == "resolved" && got[0].Status == "sent"
			})
			got := deliveriesOf(t, firing.Cycle.ID)
			if len(got) != 1 || len(hook.received()) != 2 {
				t.Fatalf("recovery must only reach the original channel: %+v", got)
			}
			var policy string
			if err := testPool.QueryRow(context.Background(), `SELECT policy FROM notify_deliveries WHERE id = $1`, got[original.ID][0].ID).Scan(&policy); err != nil {
				t.Fatal(err)
			}
			if policy != "default" {
				t.Fatalf("recovery policy = %q, want the original policy default", policy)
			}
		})
	}
}

func TestMutedCycleSettlesWithoutStaleFiringDelivery(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		t.Run(fmt.Sprintf("quiet=%t", quiet), func(t *testing.T) {
			setup(t)
			hook := newReceiver(t, always(200, okDingTalk))
			channel := newChannel(t, "wecom", hook.URL+"/send?key=k", "")
			usePolicies(t, windowPolicies(channel.Name, muteAllDay))
			firing := labelledIncident(t, `{"severity":"warning"}`)
			commitChange(t, firing)
			got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
			if len(got) != 1 || got[0].Status != "muted" {
				t.Fatalf("firing inside its mute window: %+v", got)
			}
			if quiet {
				if _, err := testPool.Exec(context.Background(), `UPDATE incident_alert_cycles
					SET status = 'resolving', quiet = true, resolve_after = now() + interval '1 minute' WHERE id = $1`, firing.Cycle.ID); err != nil {
					t.Fatal(err)
				}
				usePolicies(t, windowPolicies(channel.Name, muteInPast))
				tick(t)
				if d := deliveryByID(t, got[0].ID); d.Status != "muted" {
					t.Fatalf("quiet cycle outside the mute window: %+v", d)
				}
			}
			settlePolicyCycle(t, firing, quiet)
			if quiet {
				// A quiet recovery bypasses the incident hook; the tick closes its stale delivery.
				tick(t)
			}
			got = deliveriesOf(t, firing.Cycle.ID)[channel.ID]
			if len(got) != 1 || got[0].Event != "created" || got[0].Status != "failed" || got[0].ErrorParams["reason"] != "muted_resolved" {
				t.Fatalf("cycle settled with no prior notification: %+v", got)
			}
			if calls := hook.received(); len(calls) != 0 {
				t.Fatalf("unexpected receiver calls: %+v", calls)
			}
		})
	}
}

func TestMutedRecoverySendsWhenWindowEnds(t *testing.T) {
	setup(t)
	hook := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "wecom", hook.URL+"/send?key=k", "")
	usePolicies(t, windowPolicies(channel.Name, muteInPast))
	firing := labelledIncident(t, `{"severity":"warning"}`)
	commitChange(t, firing)
	waitFor(t, 15*time.Second, "the firing alert to be sent", func() bool {
		got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
		return len(got) == 1 && got[0].Status == "sent"
	})

	usePolicies(t, windowPolicies(channel.Name, muteAllDay))
	settlePolicyCycle(t, firing, false)
	tick(t)
	got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
	if len(got) != 2 || got[0].Event != "resolved" || got[0].Status != "muted" {
		t.Fatalf("recovery before the mute window ends: %+v", got)
	}

	usePolicies(t, windowPolicies(channel.Name, muteInPast))
	tick(t)
	tick(t)
	waitFor(t, 15*time.Second, "recovery to be sent after the mute window ends", func() bool {
		got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
		return len(got) == 2 && got[0].Event == "resolved" && got[0].Status == "sent"
	})
}

func TestQuarantineRestored(t *testing.T) {
	db := testdb.New("notify_restore")
	defer db.Close()
	pool := db.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker := &policyTickWorker{service: &Service{pool: pool, queue: jobs.New(pool, log), loc: time.UTC, log: log}}
	usePolicies(t, map[string]string{
		"notification-policies/default.yaml": "name: default\nchannels: [restore]\nrepeat_interval: 1m\n",
	})
	var restoredAt time.Time
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `WITH channel AS (
			INSERT INTO notify_channels (name, kind, target_hint, credentials)
			VALUES ('restore', 'wecom', '', '') RETURNING id
		), incident AS (
			INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
			VALUES ('restore', 'Alert', 'P1', 'firing', now(), now()) RETURNING id
		), cycle AS (
			INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
			SELECT id, 'firing', now(), now() FROM incident RETURNING id, incident_id
		)
		INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, status, sent_at)
		SELECT channel.id, 'created', cycle.incident_id, cycle.id, 'Alert', '{}', status,
			CASE WHEN status = 'sent' THEN now() - interval '2 hours' END
		FROM channel CROSS JOIN cycle CROSS JOIN (VALUES ('sent'), ('pending'), ('retrying'), ('held'), ('muted')) d(status);
		INSERT INTO jobs (kind, args, max_attempts) VALUES ('notify_send', '{"delivery_id":2}', 3);`); err != nil {
			return err
		}
		if n, err := QuarantineRestored(ctx, tx); err != nil || n != 4 {
			return fmt.Errorf("quarantined %d deliveries, want 4, err %v", n, err)
		}
		var markerErr error
		restoredAt, markerErr = store.RecordRestoreBoundary(ctx, tx)
		return markerErr
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, elapsed := range []time.Duration{30 * time.Second, time.Minute} {
		if _, err := worker.runBatch(ctx, restoredAt.Add(elapsed), 0, false); err != nil {
			t.Fatal(err)
		}
		var sent, skipped, pending, queued int
		err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'sent' AND sent_at = $1::timestamptz - interval '2 hours'),
			count(*) FILTER (WHERE status = 'skipped'), count(*) FILTER (WHERE status = 'pending' AND event = 'updated'),
			(SELECT count(*) FROM jobs WHERE kind = 'notify_send') FROM notify_deliveries`, restoredAt).
			Scan(&sent, &skipped, &pending, &queued)
		if err != nil || sent != 1 || skipped != 4 || pending != i || queued != i {
			t.Fatalf("after %s: sent %d, skipped %d, reminders %d, jobs %d, err %v", elapsed, sent, skipped, pending, queued, err)
		}
	}
}

func TestFailedReminderCountsTowardRepeatInterval(t *testing.T) {
	setup(t)
	hook := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "wecom", hook.URL+"/send?key=k", "")
	usePolicies(t, map[string]string{
		"notification-policies/default.yaml": fmt.Sprintf("name: default\nchannels: [%q]\nrepeat_interval: 1m\n", channel.Name),
	})
	firing := labelledIncident(t, `{"severity":"warning"}`)
	commitChange(t, firing)
	waitFor(t, 15*time.Second, "the initial alert to be sent", func() bool {
		got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
		return len(got) == 1 && got[0].Status == "sent"
	})
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `WITH initial AS (
		UPDATE notify_deliveries SET sent_at = now() - interval '2 minutes', created_at = now() - interval '2 minutes'
		WHERE cycle_id = $1 RETURNING channel_id, incident_id, title, message, cycle_id, policy
	)
	INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message, cycle_id, policy, status)
	SELECT channel_id, 'updated', incident_id, title, message, cycle_id, policy, 'failed' FROM initial`, firing.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	tick(t)
	got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
	if len(got) != 2 || got[0].Event != "updated" || got[0].Status != "failed" {
		t.Fatalf("failed reminder was followed by an early retry delivery: %+v", got)
	}
	if _, err := testPool.Exec(ctx, `UPDATE notify_deliveries SET created_at = now() - interval '2 minutes' WHERE id = $1`, got[0].ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	if got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]; len(got) != 3 || got[0].Event != "updated" {
		t.Fatalf("reminder after the failed delivery's repeat interval: %+v", got)
	}
}

// With the built-in default policy a firing alert reaches an IM or webhook channel once per cycle,
// as before policies existed: no reminder however long it keeps firing.
func TestDefaultPolicySendsNoReminders(t *testing.T) {
	setup(t)
	usePolicies(t, nil)
	hook := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "wecom", hook.URL+"/send?key=k", "")
	firing := labelledIncident(t, `{"severity": "warning"}`)
	commitChange(t, firing)
	waitFor(t, 15*time.Second, "the alert to be sent", func() bool {
		got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]
		return len(got) == 1 && got[0].Status == "sent"
	})
	if _, err := testPool.Exec(context.Background(), `UPDATE notify_deliveries SET sent_at = now() - interval '3 days', created_at = now() - interval '3 days'
		WHERE cycle_id = $1`, firing.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	tick(t)
	if got := deliveriesOf(t, firing.Cycle.ID)[channel.ID]; len(got) != 1 {
		t.Fatalf("reminders under the default policy: %+v", got)
	}
}
