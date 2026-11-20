package notify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"picus/internal/catalog"
	"picus/internal/incidents"
	"picus/internal/jobs"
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
	usePolicies(t, policies(`times: [{start_time: "00:00", end_time: "24:00"}]`))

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
	usePolicies(t, policies(`years: ["1999"]`))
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
	tick(t)
	tick(t)
	got := deliveriesOf(t, critical.Cycle.ID)[oncall.ID]
	if len(got) != 2 || got[0].Event != "updated" {
		t.Fatalf("after the repeat interval: %+v", got)
	}

	// The recovery goes to the channel that was told, not to the one that never was.
	if _, err := testPool.Exec(context.Background(), `UPDATE incident_alert_cycles SET status = 'resolved', resolved_at = now() WHERE id = $1`, critical.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	settled, err := incidents.CardIncident(context.Background(), testPool, critical.Incident.ID, critical.Cycle.ID)
	if err != nil {
		t.Fatal(err)
	}
	commitChange(t, incidents.Change{Kind: incidents.ChangeCycleSettled, Incident: settled, Cycle: settled.Activity})
	after := deliveriesOf(t, critical.Cycle.ID)
	if len(after[oncall.ID]) != 3 || after[oncall.ID][0].Event != "resolved" || len(after[ops.ID]) != 0 {
		t.Fatalf("recovery: %+v", after)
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
