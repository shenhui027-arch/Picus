package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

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
