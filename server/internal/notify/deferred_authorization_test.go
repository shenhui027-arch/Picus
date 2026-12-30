package notify

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
)

func TestDeferredEmailDoesNotRestoreRevokedRecipient(t *testing.T) {
	for _, event := range []string{"digest", "updated", "reminder", "resolved"} {
		t.Run(event, func(t *testing.T) {
			ctx := t.Context()
			smtp := newFakeSMTP(t)
			channel := emailSetup(t, smtp, 1)
			usePolicies(t, map[string]string{
				"notification-policies/default.yaml": fmt.Sprintf("name: default\nchannels: [%q]\nrepeat_interval: 1m\n", channel.Name),
			})
			open := cycleIncident(t, "原始告警-"+event)
			commitChange(t, open)
			waitFor(t, 10*time.Second, "both first alerts to be sent", func() bool {
				var n int
				return testPool.QueryRow(ctx, `SELECT count(*) FROM notify_deliveries
					WHERE channel_id = $1 AND status = 'sent'`, channel.ID).Scan(&n) == nil && n == 2
			})
			if event == "digest" {
				commitChange(t, cycleIncident(t, "待汇总告警"))
				waitFor(t, 10*time.Second, "both addresses to reach the hourly cap", func() bool {
					var n int
					return testPool.QueryRow(ctx, `SELECT count(*) FROM notify_deliveries
						WHERE channel_id = $1 AND status = 'held'`, channel.ID).Scan(&n) == nil && n == 2
				})
			} else if event == "updated" {
				open.Kind = incidents.ChangeCycleTriggered
				commitChange(t, open)
			}

			setRecipients := func(recipients ...string) {
				t.Helper()
				status, body := api(t, "admin", http.MethodPut, fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID), map[string]any{
					"name": channel.Name, "email": map[string]any{"host": smtp.host(), "port": mustPort(smtp),
						"security": "none", "username": "alerts@example.com", "from": "Picus <alerts@example.com>",
						"language": "zh-CN", "recipients": recipients},
				})
				mustStatus(t, http.StatusOK, status, body)
			}
			setRecipients("dba@example.com", "new@example.com")
			setRecipients("dba@example.com", "new@example.com", "ops@example.com")
			if _, err := testPool.Exec(ctx, `UPDATE notify_deliveries SET sent_at = now() - interval '2 hours'
				WHERE channel_id = $1 AND status = 'sent'`, channel.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := testPool.Exec(ctx, `UPDATE notify_email_threads SET last_sent_at = now() - interval '11 minutes'
				WHERE channel_id = $1`, channel.ID); err != nil {
				t.Fatal(err)
			}
			wantEvent := event
			if event == "reminder" {
				tick(t)
				wantEvent = "updated"
			}
			if event == "resolved" {
				settlePolicyCycle(t, open, false)
			} else {
				flushEmail(t)
			}
			waitFor(t, 15*time.Second, "one authorized send and one recorded revocation", func() bool {
				var sent, blocked int
				err := testPool.QueryRow(ctx, `SELECT
					count(*) FILTER (WHERE recipient = 'dba@example.com' AND event = $2 AND status = 'sent'),
					count(*) FILTER (WHERE recipient = 'ops@example.com' AND status = 'failed' AND error_info IS NOT NULL)
					FROM notify_deliveries WHERE channel_id = $1`, channel.ID, wantEvent).Scan(&sent, &blocked)
				return err == nil && sent == 1 && blocked == 1
			})
			got := waitMails(t, smtp, 3)[2]
			if len(got.To) != 1 || got.To[0] != "dba@example.com" ||
				(event == "digest" && !strings.Contains(got.Text, "待汇总告警")) ||
				(event != "digest" && got.Header.Get("In-Reply-To") == "") {
				t.Fatalf("unexpected deferred mail to %v: %s", got.To, got.Text)
			}
		})
	}
}

func TestRecoveryDoesNotReachReplacementWebhook(t *testing.T) {
	setup(t)
	hook := newReceiver(t, always(http.StatusNoContent, ""))
	channel := newChannel(t, kindWebhook, hook.URL+"/old", "")
	usePolicies(t, map[string]string{
		"notification-policies/default.yaml": fmt.Sprintf("name: default\nchannels: [%q]\nrepeat_interval: 1m\n", channel.Name),
	})
	open := labelledIncident(t, `{"severity":"critical"}`)
	commitChange(t, open)
	waitFor(t, 15*time.Second, "original webhook to receive its alert", func() bool {
		d := allDeliveries(t)
		return len(d) == 1 && d[0].Status == "sent"
	})
	status, body := api(t, "admin", http.MethodPut, fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID),
		map[string]any{"name": channel.Name, "url": hook.URL + "/new"})
	mustStatus(t, http.StatusOK, status, body)
	if _, err := testPool.Exec(t.Context(), `UPDATE notify_deliveries SET sent_at = now() - interval '2 minutes'
		WHERE channel_id = $1`, channel.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	settlePolicyCycle(t, open, false)
	if calls, ds := hook.received(), allDeliveries(t); len(calls) != 1 || calls[0].Path != "/old" || len(ds) != 1 || ds[0].Event != "created" {
		t.Fatalf("a replacement webhook inherited a reminder or recovery: %+v", ds)
	}
}
