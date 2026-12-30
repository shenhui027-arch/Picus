package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

type escalationAlert struct {
	level    string
	minute   int
	resolved bool
}

// Exercise the real webhook, grouping, cycle hook and queue with a unique object per test.
func escalationWebhook(t *testing.T, duration time.Duration) (func(...escalationAlert), *incidents.Service) {
	t.Helper()
	cfg := config.Config{Security: config.Security{AlertWebhookToken: "test-escalation"}}
	a := auth.NewService(testPool)
	s := incidents.New(testPool, a, cfg, testService.log)
	testService.Watch(s)
	handler := httpapi.New(a, cfg, "test", fstest.MapFS{}, testService.log, testPool.Ping, s)
	host := fmt.Sprintf("escalation-%d", channelSeq.Add(1))
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	return func(batch ...escalationAlert) {
		t.Helper()
		var alerts []map[string]any
		for _, item := range batch {
			at := base.Add(time.Duration(item.minute) * time.Minute)
			alert := map[string]any{
				"status": "firing", "startsAt": at, "fingerprint": host + "-" + item.level,
				"labels": map[string]string{"host": host, "alertname": "StorageFull", "severity": item.level},
			}
			if item.resolved {
				alert["status"], alert["endsAt"] = "resolved", at.Add(duration)
			}
			alerts = append(alerts, alert)
		}
		raw, err := json.Marshal(map[string]any{"alerts": alerts})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/alertmanager", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+cfg.Security.AlertWebhookToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		mustStatus(t, http.StatusOK, rec.Code, rec.Body.Bytes())
	}, s
}

func TestSeverityEscalationRouting(t *testing.T) {
	low, high := escalationAlert{"warning", 0, false}, escalationAlert{"critical", 2, false}
	for _, tc := range []struct {
		name    string
		batches [][]escalationAlert
		wantLow int
	}{
		{"mixed", [][]escalationAlert{{low, high}, {high, low}}, 0},
		{"highest first", [][]escalationAlert{{{"critical", 0, false}, {"warning", 2, false}}}, 0},
		{"separate and repeated", [][]escalationAlert{{low}, {high}, {high}, {low, high}, {{"warning", 3, false}}}, 1},
		{"reopen during stability window", [][]escalationAlert{{low}, {{"warning", 0, true}}, {high}, {high}}, 1},
		{"upgrade again in same cycle", [][]escalationAlert{{low}, {high}, {{"warning", 0, true}, {"critical", 2, true}}, {{"warning", 4, false}}, {{"critical", 5, false}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t)
			hook := newReceiver(t, always(200, okDingTalk))
			oncall := newChannel(t, kindWebhook, hook.URL+"/oncall", "")
			shared := newChannel(t, kindWeCom, hook.URL+"/shared", "")
			ops := newChannel(t, kindWebhook, hook.URL+"/ops", "")
			usePolicies(t, map[string]string{
				"notification-policies/default.yaml":  "name: default\nchannels: []\n",
				"notification-policies/warning.yaml":  fmt.Sprintf("name: warning\nparent: default\nmatchers: [{label: severity, op: \"=\", value: warning}]\nchannels: [%q, %q]\n", ops.Name, shared.Name),
				"notification-policies/critical.yaml": fmt.Sprintf("name: critical\nparent: default\nmatchers: [{label: severity, op: \"=\", value: critical}]\nchannels: [%q, %q]\n", oncall.Name, shared.Name),
			})
			send, _ := escalationWebhook(t, time.Minute)
			for _, batch := range tc.batches {
				send(batch...)
			}
			var id, cycle int64
			var severity, label, policy string
			if err := testPool.QueryRow(t.Context(), `SELECT i.id, d.cycle_id, i.severity, i.labels->>'severity', d.policy
				FROM notify_deliveries d JOIN incidents i ON i.id = d.incident_id WHERE d.channel_id = $1`, oncall.ID).
				Scan(&id, &cycle, &severity, &label, &policy); err != nil {
				t.Fatalf("missing high-severity delivery: %v", err)
			}
			got := deliveriesOf(t, cycle)
			if severity != "P1" || label != "critical" || policy != "critical" ||
				len(got[oncall.ID]) != 1 || len(got[shared.ID]) != 1 || len(got[ops.ID]) != tc.wantLow ||
				len(allDeliveries(t)) != 2+tc.wantLow {
				t.Fatalf("incident %d: severity %q, label %q, policy %q, deliveries %+v", id, severity, label, policy, got)
			}
			waitFor(t, 15*time.Second, "routed alerts to reach their channels", func() bool {
				for _, d := range allDeliveries(t) {
					if d.Status != "sent" {
						return false
					}
				}
				return true
			})
			var paged int
			for _, c := range hook.received() {
				if c.Path == "/oncall" {
					paged++
					msg := decode[Message](t, c.Body)
					if msg.Event != "created" || msg.Incident == nil || msg.Incident.Severity != "P1" ||
						msg.Incident.ID != id || msg.Incident.Activity == nil || msg.Incident.Activity.ID != cycle {
						t.Fatalf("on-call received the wrong first alert: %+v", msg)
					}
				}
			}
			if paged != 1 {
				t.Fatalf("on-call received %d alerts, want 1", paged)
			}
		})
	}
}

func TestSeverityEscalationAfterSettledCycle(t *testing.T) {
	setup(t)
	hook := newReceiver(t, always(204, ""))
	oncall := newChannel(t, kindWebhook, hook.URL+"/oncall", "")
	usePolicies(t, map[string]string{
		"time-intervals/night.yaml":          "name: night\ntimes:\n  - " + muteAllDay + "\n",
		"notification-policies/default.yaml": "name: default\nchannels: []\n",
		"notification-policies/page.yaml":    fmt.Sprintf("name: page\nparent: default\nmatchers: [{label: severity, op: \"=\", value: page}]\nchannels: [%q]\nmute_time_intervals: [night]\n", oncall.Name),
	})
	send, _ := escalationWebhook(t, time.Minute)
	send(escalationAlert{"warning", 0, false})
	send(escalationAlert{"page", 1, false})
	send(escalationAlert{"warning", 0, true}, escalationAlert{"page", 1, true})
	if tag, err := testPool.Exec(t.Context(), `UPDATE incident_alert_cycles SET resolve_after = now() - interval '1 second'
		WHERE status = 'resolving' AND id IN (SELECT cycle_id FROM notify_deliveries WHERE channel_id = $1)`, oncall.ID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("expire original cycle: %v, %v", tag, err)
	}
	send(escalationAlert{"warning", 4, false})
	send(escalationAlert{"page", 5, false})
	send(escalationAlert{"page", 5, false})
	var incidentsCount, cycles, firstAlerts, muted, abandoned int
	if err := testPool.QueryRow(t.Context(), `SELECT count(DISTINCT incident_id), count(DISTINCT cycle_id),
		count(*) FILTER (WHERE event = 'created'), count(*) FILTER (WHERE status = 'muted'),
		count(*) FILTER (WHERE status = 'failed' AND error_info #>> '{params,reason}' = 'muted_resolved')
		FROM notify_deliveries WHERE channel_id = $1`, oncall.ID).Scan(&incidentsCount, &cycles, &firstAlerts, &muted, &abandoned); err != nil {
		t.Fatal(err)
	}
	if incidentsCount != 1 || cycles != 2 || firstAlerts != 2 || muted != 1 || abandoned != 1 || len(hook.received()) != 0 {
		t.Fatalf("reopened incident must have a fresh muted first alert: %+v", allDeliveries(t))
	}
}

func TestSeverityEscalationPreservesEmailThread(t *testing.T) {
	smtp := newFakeSMTP(t)
	email := emailSetup(t, smtp, 20)
	hook := newReceiver(t, always(204, ""))
	oncall := newChannel(t, kindWebhook, hook.URL+"/oncall", "")
	usePolicies(t, map[string]string{
		"notification-policies/default.yaml":  fmt.Sprintf("name: default\nchannels: [%q]\n", email.Name),
		"notification-policies/critical.yaml": fmt.Sprintf("name: critical\nparent: default\nmatchers: [{label: severity, op: \"=\", value: critical}]\nchannels: [%q, %q]\n", email.Name, oncall.Name),
	})
	send, _ := escalationWebhook(t, time.Minute)
	send(escalationAlert{"warning", 0, false})
	first := waitMails(t, smtp, 2)
	send(escalationAlert{"critical", 2, false})
	send(escalationAlert{"critical", 2, false})
	if _, err := testPool.Exec(t.Context(), `UPDATE notify_email_threads SET last_sent_at = now() - interval '11 minutes'
		WHERE channel_id = $1`, email.ID); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	mails := waitMails(t, smtp, 4)
	for _, original := range first {
		var replies int
		for _, reply := range mails[2:] {
			if reply.To[0] == original.To[0] {
				replies++
				if reply.subject() != original.subject() || reply.Header.Get("In-Reply-To") != original.Header.Get("Message-ID") ||
					!strings.Contains(reply.Text, "P1") {
					t.Fatalf("upgrade did not reply in the original thread: %v\n%s", reply.Header, reply.Text)
				}
			}
		}
		if replies != 1 {
			t.Fatalf("recipient got %d replies, want 1", replies)
		}
	}
	waitFor(t, 15*time.Second, "the new on-call channel", func() bool { return len(hook.received()) > 0 })
	if calls := hook.received(); len(calls) != 1 {
		t.Fatalf("on-call received %d alerts, want 1", len(calls))
	}
}

func TestLateRecoverySeparatesNotificationCycles(t *testing.T) {
	setup(t)
	usePolicies(t, nil)
	hook := newReceiver(t, always(http.StatusNoContent, ""))
	channel := newChannel(t, kindWebhook, hook.URL+"/oncall", "")
	send, service := escalationWebhook(t, 5*time.Minute)
	first := escalationAlert{"critical", 0, false}
	later := escalationAlert{"critical", 20, false}
	resolved := escalationAlert{"critical", 0, true}
	send(first)
	send(later)
	send(resolved)
	send(first, later, resolved)
	if tag, err := testPool.Exec(t.Context(), `UPDATE incident_alert_cycles SET resolve_after = now() - interval '1 second'
		WHERE status = 'resolving' AND id IN (SELECT cycle_id FROM notify_deliveries WHERE channel_id = $1)`, channel.ID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("expire only the original cycle: %v, %v", tag, err)
	}
	if err := service.SettleCycles(t.Context()); err != nil {
		t.Fatal(err)
	}
	send(resolved)
	send(later)
	if err := service.SettleCycles(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "two first alerts and the original recovery", func() bool {
		for _, d := range allDeliveries(t) {
			if d.Status != "sent" {
				return false
			}
		}
		return true
	})
	var created, incidentsCount, cycles, olderResolved, stillFiring int
	err := testPool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE d.event = 'created'),
		count(DISTINCT i.id), count(DISTINCT c.id),
		count(*) FILTER (WHERE d.event = 'resolved' AND c.status = 'resolved' AND i.status = 'resolved'),
		count(*) FILTER (WHERE d.event = 'created' AND c.status = 'firing' AND i.status = 'firing')
		FROM notify_deliveries d JOIN incident_alert_cycles c ON c.id = d.cycle_id AND c.incident_id = d.incident_id
		JOIN incidents i ON i.id = d.incident_id WHERE d.channel_id = $1`, channel.ID).
		Scan(&created, &incidentsCount, &cycles, &olderResolved, &stillFiring)
	if err != nil || created != 2 || incidentsCount != 2 || cycles != 2 || olderResolved != 1 || stillFiring != 1 || len(hook.received()) != 3 {
		t.Fatalf("late recovery or replay mixed the two cycles: %+v, %v", allDeliveries(t), err)
	}
}
