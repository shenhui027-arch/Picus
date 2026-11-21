package notify

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

const (
	conclusionReviewObject = "192.168.10.100"
	conclusionReviewCaveat = "排除第一候选 " + conclusionReviewObject + " 的依据未核验"
)

func conclusionReviewGaps() []investigate.Gap {
	return []investigate.Gap{{Code: "check_waived", Params: map[string]any{
		"problems": []any{map[string]any{
			"code":   "ruled_out_uncited",
			"params": map[string]any{"top": "C1", "top_object": conclusionReviewObject},
		}},
	}}}
}

func TestBuildConclusionMarksWaivedChecks(t *testing.T) {
	const root = "数据库连接池耗尽"
	const ordinaryText = "**级别**：P2\n\n**服务**：orders\n\n**结论**：" + root +
		"\n\n**对象**：db\n\n[查看分析](https://picus.example.com/incidents/42?report=7#investigation)"
	c := investigate.Concluded{
		ReportID: 7, IncidentID: 42, Status: investigate.StatusAwaitingReview, RootCause: root, Object: "db",
	}
	build := func(c investigate.Concluded) Message {
		return buildConclusion(c, "订单服务超时", "P2", "orders", "orders", "https://picus.example.com/")
	}
	for _, gaps := range [][]investigate.Gap{nil, {{Code: "tools_missing"}, {Code: "related_incomplete"}}} {
		c.SystemGaps = gaps
		got := build(c)
		if got.Title != "【分析结论】订单服务超时" || got.Color != "green" || got.Text != ordinaryText ||
			got.Review || len(got.Unverified) != 0 || got.ConclusionKind != "root_cause" {
			t.Fatalf("ordinary conclusion = %+v", got)
		}
	}

	c.SystemGaps = conclusionReviewGaps()
	got := build(c)
	wantChecks := []unverifiedCheck{{Code: "ruled_out_uncited", TopObject: conclusionReviewObject}}
	wantText := strings.Replace(ordinaryText, "\n\n**对象**", "\n\n**待人工复核**："+conclusionReviewCaveat+"\n\n**对象**", 1)
	if got.Title != "【分析结论·待人工复核】订单服务超时" || got.Color != "orange" || got.Text != wantText ||
		!got.Review || !slices.Equal(got.Unverified, wantChecks) || got.ConclusionKind != "root_cause" || got.Conclusion != root {
		t.Fatalf("review conclusion = %+v", got)
	}

	gap := &c.SystemGaps[0]
	gap.Params["problems"] = append(gap.Params["problems"].([]any),
		map[string]any{"code": "earlier_top_root_cause", "params": map[string]any{"top_object": conclusionReviewObject}},
		map[string]any{"code": "ruled_out_uncited"},
		map[string]any{"code": "other"},
		map[string]any{"code": "another"},
	)
	wantText = strings.Replace(wantText, conclusionReviewCaveat,
		conclusionReviewCaveat+"；排除第一候选的依据未核验；有校验项未满足", 1)
	if got := build(c); got.Text != wantText {
		t.Fatalf("conclusion with several waived checks = %q, want %q", got.Text, wantText)
	}
}

// In conclusions_only mode people hear of alerts from their own Alertmanager receivers: Picus sends
// no alert cards, only the conclusion of each automatic investigation.
func TestConclusionsOnlySendsConclusionsInsteadOfAlertCards(t *testing.T) {
	setup(t)
	ctx := context.Background()
	testService.cfg.Notifications.Mode = config.NotifyConclusionsOnly
	t.Cleanup(func() { testService.cfg.Notifications.Mode = "" })
	on := newReceiver(t, always(200, okDingTalk))
	newChannel(t, "wecom", on.URL+"/send?key=k", "")

	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 1))
	commitChange(t, sampleChange(incidents.ChangeCycleSettled, 1))
	if got := allDeliveries(t); len(got) != 0 {
		t.Fatalf("alert cards queued in conclusions_only mode: %+v", got)
	}

	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, description, severity, status, service, labels, started_at, last_seen_at)
		VALUES ('conclusion-test', '订单服务超时', '', 'P2', 'firing', 'orders', '{}', now(), now()) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	conclude := func(c investigate.Concluded) {
		t.Helper()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := testService.Conclusion(ctx, tx, c); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	conclude(investigate.Concluded{ReportID: 7, IncidentID: id, Status: investigate.StatusAwaitingReview, RootCause: "数据库连接池耗尽"})
	waitFor(t, 15*time.Second, "the conclusion to be sent", func() bool {
		got := allDeliveries(t)
		return len(got) == 1 && got[0].Status == "sent"
	})
	delivery := allDeliveries(t)[0]
	if delivery.Event != "conclusion" || delivery.Title != "【分析结论】订单服务超时" || delivery.IncidentID == nil || *delivery.IncidentID != id {
		t.Fatalf("delivery = %+v", delivery)
	}
	body := string(on.received()[0].Body)
	if !strings.Contains(body, "数据库连接池耗尽") || !strings.Contains(body, "?report=7#investigation") {
		t.Fatalf("receiver got %s", body)
	}

	// In full mode the alert card links the analysis already: no separate conclusion.
	testService.cfg.Notifications.Mode = config.NotifyFull
	conclude(investigate.Concluded{ReportID: 8, IncidentID: id, Status: investigate.StatusInconclusive})
	if got := allDeliveries(t); len(got) != 1 {
		t.Fatalf("full mode queued a conclusion: %+v", got)
	}
}

func TestConclusionDeliveryMarksWaivedChecksInBothModes(t *testing.T) {
	for _, mode := range []string{config.NotifyConclusionsOnly, config.NotifyFull} {
		t.Run(mode, func(t *testing.T) {
			smtp := newFakeSMTP(t)
			emailSetup(t, smtp, 20)
			before := testService.cfg.Notifications.Mode
			testService.cfg.Notifications.Mode = mode
			t.Cleanup(func() { testService.cfg.Notifications.Mode = before })
			webhook := newReceiver(t, always(204, ""))
			newChannel(t, kindWebhook, webhook.URL+"/conclusion", "")
			incidentID := cycleIncident(t, "结论缺口通知-"+mode).Incident.ID
			ctx := context.Background()
			webhooks := 0
			for i, review := range []bool{true, false} {
				c := investigate.Concluded{
					ReportID: int64(i + 7), IncidentID: incidentID,
					Status: investigate.StatusAwaitingReview, RootCause: "数据库连接池耗尽",
				}
				if review {
					c.SystemGaps = conclusionReviewGaps()
				}
				tx, err := testPool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				if err := testService.Conclusion(ctx, tx, c); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}

				if mode == config.NotifyConclusionsOnly {
					webhooks++
				}
				wantMails := 2 * (i + 1)
				waitFor(t, 15*time.Second, "the conclusion deliveries to be sent", func() bool {
					deliveries := allDeliveries(t)
					return len(deliveries) == wantMails+webhooks && !slices.ContainsFunc(deliveries, func(d Delivery) bool {
						return d.Status != "sent"
					})
				})
				mails := smtp.received()
				if len(mails) != wantMails {
					t.Fatalf("received %d emails, want %d", len(mails), wantMails)
				}
				for _, mail := range mails[wantMails-2:] {
					for _, body := range []string{mail.Text, mail.HTML} {
						if !strings.Contains(body, c.RootCause) || strings.Contains(body, "根因（待人工复核）") != review ||
							strings.Contains(body, conclusionReviewCaveat) != review {
							t.Errorf("email body (review = %v): %s", review, body)
						}
					}
				}
				calls := webhook.received()
				if len(calls) != webhooks {
					t.Fatalf("received %d webhooks, want %d", len(calls), webhooks)
				}
				if mode == config.NotifyFull {
					continue
				}
				got := decode[struct {
					Event      string            `json:"event"`
					Title      string            `json:"title"`
					Text       string            `json:"text"`
					Review     *bool             `json:"review"`
					Unverified []unverifiedCheck `json:"unverified"`
				}](t, calls[webhooks-1].Body)
				var wantChecks []unverifiedCheck
				if review {
					wantChecks = []unverifiedCheck{{Code: "ruled_out_uncited", TopObject: conclusionReviewObject}}
				}
				if got.Event != "conclusion" || got.Review == nil || *got.Review != review ||
					!slices.Equal(got.Unverified, wantChecks) || strings.Contains(got.Title, "待人工复核") != review ||
					!strings.Contains(got.Text, c.RootCause) || strings.Contains(got.Text, conclusionReviewCaveat) != review {
					t.Errorf("webhook body (review = %v): %s", review, calls[webhooks-1].Body)
				}
			}
		})
	}
}
