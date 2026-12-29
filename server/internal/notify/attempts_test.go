package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

func freshWebhookDelivery(t *testing.T, address string) (Channel, int64) {
	t.Helper()
	channel := newChannel(t, kindWebhook, address, "")
	var id int64
	if err := testPool.QueryRow(t.Context(), `INSERT INTO notify_deliveries (channel_id, event, title, message)
		VALUES ($1, 'created', 'alert', $2) RETURNING id`, channel.ID, sampleMessage).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return channel, id
}

func TestUnconfirmedWebhookKeepsAttemptsAndStableKey(t *testing.T) {
	setup(t)
	ctx := t.Context()
	var mu sync.Mutex
	received := map[string]int{}
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		key := r.Header.Get("Idempotency-Key")
		mu.Lock()
		received[key]++
		first := received[key] == 1
		mu.Unlock()
		if first {
			// Each key has one external effect. Lose its first acknowledgement.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	channel, id := freshWebhookDelivery(t, receiver.URL+"/hook")
	if err := workOnce(t, id); err != nil {
		t.Fatalf("lost acknowledgement should not schedule an automatic retry: %v", err)
	}
	if err := workOnce(t, id); err != nil {
		t.Fatal(err)
	}
	d := deliveryByID(t, id)
	if d.DeliveryKey == "" || d.Status != "skipped" || d.ErrorCode != "notify.delivery_unknown" || d.SentAt != nil ||
		!d.DuplicateRisk || d.RetryBlocked || d.Attempts != 1 || len(d.AttemptHistory) != 1 || d.AttemptHistory[0].Outcome != "unknown" {
		t.Fatalf("lost response shown as a definite result: %+v", d)
	}
	summary, err := testService.queryDeliveriesSummary(ctx, time.Now(), time.UTC, "UTC", 1)
	if err != nil || len(summary.Daily) != 1 || summary.Daily[0].Unknown != 1 || summary.Daily[0].Skipped != 0 ||
		len(summary.ByChannel) != 1 || summary.ByChannel[0].ChannelID != channel.ID ||
		summary.ByChannel[0].Unknown != 1 || summary.ByChannel[0].SuccessRate != nil {
		t.Fatalf("unconfirmed outcome in summary: %+v, %v", summary, err)
	}
	path := fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", id)
	status, raw := api(t, "operator", http.MethodPost, path, nil)
	mustStatus(t, http.StatusForbidden, status, raw)
	for _, body := range []any{nil, map[string]int{}, map[string]int{"confirmed_attempts": 0}, map[string]int{"confirmed_attempts": 2}} {
		status, raw = api(t, "admin", http.MethodPost, path, body)
		mustStatus(t, http.StatusConflict, status, raw)
		if code := decode[struct{ Code string }](t, raw).Code; code != "notify.retry_confirmation_required" {
			t.Fatalf("confirmation error = %s", code)
		}
	}
	confirm := map[string]int{"confirmed_attempts": d.Attempts}
	t.Run("audit failure rolls back manual retry", func(t *testing.T) {
		failAudit(t)
		status, raw := api(t, "admin", http.MethodPost, path, confirm)
		mustStatus(t, http.StatusInternalServerError, status, raw)
		if got := deliveryByID(t, id); got.ErrorCode != "notify.delivery_unknown" || got.Attempts != 1 {
			t.Fatalf("unlogged retry changed the delivery: %+v", got)
		}
	})
	status, raw = api(t, "admin", http.MethodPost, path, confirm)
	mustStatus(t, http.StatusOK, status, raw)
	waitFor(t, 15*time.Second, "manual delivery receipt", func() bool {
		return deliveryByID(t, id).Status == "sent"
	})
	got := deliveryByID(t, id)
	if got.DeliveryKey != d.DeliveryKey || !got.DuplicateRisk || got.Attempts != 2 || got.SentAt == nil ||
		len(got.AttemptHistory) != 2 || got.AttemptHistory[0].Outcome != "unknown" || got.AttemptHistory[1].Outcome != "sent" ||
		got.AttemptHistory[1].HTTPStatus != http.StatusNoContent || got.AttemptHistory[1].Number != 2 {
		t.Fatalf("retry erased or changed the receipt history: %+v", got)
	}
	var audited int
	err = testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE target = $1 AND detail->>'duplicate_risk' = 'true'
		AND ((action = 'notify.delivery.unknown' AND actor = 'system')
			OR (action = 'notify.delivery.retry' AND actor = 'admin' AND detail->>'delivery_key' = $2
				AND detail->>'confirmed_attempts' = '1'))`,
		fmt.Sprintf("notify_delivery:%d", id), got.DeliveryKey).Scan(&audited)
	if err != nil || audited != 2 {
		t.Fatalf("risk audits: %d, %v", audited, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 || received[d.DeliveryKey] != 2 {
		t.Fatalf("receiver got %v, want two attempts of one logical send", received)
	}
}

func TestRetryRequiresCurrentConfirmationAfterHistoricalUnknown(t *testing.T) {
	setup(t)
	ctx := t.Context()
	receiver := newReceiver(t, always(http.StatusNoContent, ""))
	_, id := freshWebhookDelivery(t, receiver.URL)
	if _, err := testPool.Exec(ctx, `WITH d AS (
		UPDATE notify_deliveries SET status = 'failed', attempts = 2, delivery_key = gen_random_uuid(),
			error_info = '{"code":"notify.delivery_unreachable"}' WHERE id = $1 RETURNING id
	) INSERT INTO notify_delivery_attempts (delivery_id, number, started_at, finished_at, outcome)
		SELECT id, n, now(), now(), outcome FROM d CROSS JOIN (VALUES (1, 'unknown'), (2, 'failed')) AS a(n, outcome)`, id); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", id)
	for _, body := range []any{map[string]int{}, map[string]int{"confirmed_attempts": 1}} {
		status, raw := api(t, "admin", http.MethodPost, path, body)
		mustStatus(t, http.StatusConflict, status, raw)
		if code := decode[struct{ Code string }](t, raw).Code; code != "notify.retry_confirmation_required" {
			t.Fatalf("stale confirmation error = %s", code)
		}
	}
	got := deliveryByID(t, id)
	if got.Status != "failed" || !got.DuplicateRisk || got.Attempts != 2 || len(receiver.received()) != 0 {
		t.Fatalf("stale page retried the delivery: %+v", got)
	}
	status, raw := api(t, "admin", http.MethodPost, path, map[string]int{"confirmed_attempts": got.Attempts})
	mustStatus(t, http.StatusOK, status, raw)
	waitFor(t, 15*time.Second, "confirmed resend", func() bool { return deliveryByID(t, id).Status == "sent" })
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE target = $1 AND action = 'notify.delivery.retry'
		AND detail->>'duplicate_risk' = 'true' AND detail->>'confirmed_attempts' = '2' AND detail->>'previous_attempts' = '2'`,
		fmt.Sprintf("notify_delivery:%d", id)).Scan(&count); err != nil || count != 1 || len(receiver.received()) != 1 {
		t.Fatalf("expected one confirmed and audited resend, count = %d, err = %v", count, err)
	}
}

func TestAcceptedReceiptSurvivesAccountingFailureAndRestart(t *testing.T) {
	setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	received, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	receiver := newReceiver(t, func(n int) (int, string) {
		if n == 1 {
			close(received)
			<-release
		}
		return http.StatusAccepted, ""
	})
	_, id := freshWebhookDelivery(t, receiver.URL)
	done := make(chan error, 1)
	go func() {
		done <- (&sendWorker{service: testService}).Work(ctx, &jobs.Job[sendArgs]{Attempt: 1, MaxAttempts: 6, Args: sendArgs{DeliveryID: id}})
	}()
	select {
	case <-received:
	case err := <-done:
		t.Fatalf("worker stopped before sending: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Hold only the delivery row through the primary deadline. The independent
	// receipt write still has time to save the acceptance in the attempt row.
	locker, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Rollback(context.Background())
	if _, err = locker.Exec(ctx, `SELECT id FROM notify_deliveries WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	resume()
	select {
	case err := <-done:
		if err == nil || time.Since(started) < recordTimeout-receiptReserve {
			t.Fatalf("expected primary deadline while waiting for the delivery lock: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	got := deliveryByID(t, id)
	if got.Status != "pending" || got.SentAt != nil || len(got.AttemptHistory) != 1 ||
		got.AttemptHistory[0].Outcome != "sent" || got.AttemptHistory[0].HTTPStatus != http.StatusAccepted {
		t.Fatalf("receipt was lost together with the failed update: %+v", got)
	}
	if err := locker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Fresh service, no process-local acknowledgement.
	restarted := &sendWorker{service: &Service{pool: testPool, box: testBox, client: testService.client}}
	for range 2 {
		if err := restarted.Work(ctx, &jobs.Job[sendArgs]{Attempt: 2, MaxAttempts: 6, Args: sendArgs{DeliveryID: id}}); err != nil {
			t.Fatal(err)
		}
	}
	got = deliveryByID(t, id)
	if got.Status != "sent" || got.Attempts != 1 || got.DuplicateRisk || got.SentAt == nil ||
		len(receiver.received()) != 1 || len(got.AttemptHistory) != 1 || got.AttemptHistory[0].FinishedAt == nil ||
		!got.SentAt.Equal(*got.AttemptHistory[0].FinishedAt) {
		t.Fatalf("recovery repeated the send or lost its timestamp: %+v", got)
	}
}

func TestCancellationAfterWebhookHandoffRecordsUnknown(t *testing.T) {
	setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		// The queue stops only after the receiver has read the entire request.
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("notification client did not cancel the request")
		}
	}))
	defer receiver.Close()
	_, id := freshWebhookDelivery(t, receiver.URL)
	job := &jobs.Job[sendArgs]{Attempt: 1, MaxAttempts: 6, Args: sendArgs{DeliveryID: id}}
	if err := (&sendWorker{service: testService}).Work(ctx, job); err != nil {
		t.Fatalf("cancelled attempt requeued: %v", err)
	}
	d := deliveryByID(t, id)
	if d.Attempts != 1 || d.ErrorCode != "notify.delivery_unknown" || d.SentAt != nil || !d.DuplicateRisk ||
		len(d.AttemptHistory) != 1 || d.AttemptHistory[0].FinishedAt == nil {
		t.Fatalf("cancelled worker lost its outcome: %+v", d)
	}
}

func TestLostSMTPAcknowledgementRequiresManualRetry(t *testing.T) {
	ctx := t.Context()
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 20)
	smtp.mu.Lock()
	smtp.dropNextAck = true
	smtp.mu.Unlock()
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries
		(channel_id, event, title, message, recipient)
		VALUES ($1, 'workflow', 'report', '{"event":"workflow","title":"report","text":"private"}', 'ops@example.com')
		RETURNING id`, channel.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := workOnce(t, id); err != nil {
		t.Fatalf("lost SMTP acknowledgement should not schedule an automatic retry: %v", err)
	}
	if err := workOnce(t, id); err != nil {
		t.Fatal(err)
	}
	got := deliveryByID(t, id)
	if got.ErrorCode != "notify.delivery_unknown" || !got.DuplicateRisk ||
		got.Attempts != 1 || got.SentAt != nil || len(smtp.received()) != 1 {
		t.Fatalf("lost SMTP receipt: %+v", got)
	}
	if err := testService.retry(ctx, id, "admin", &got.Attempts); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "manually retried mail", func() bool { return deliveryByID(t, id).Status == "sent" })
	mails := smtp.received()
	if len(mails) != 2 || mails[0].Header.Get("Message-Id") == "" ||
		mails[0].Header.Get("Message-Id") != mails[1].Header.Get("Message-Id") {
		t.Fatal("SMTP retry changed the logical message id")
	}
}

func TestInterruptedDeliveryPreservesUnknownOnRevocation(t *testing.T) {
	setup(t)
	ctx := t.Context()
	receiver := newReceiver(t, always(http.StatusOK, ""))
	channel, id := freshWebhookDelivery(t, receiver.URL)
	var claim sendClaim
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		var err error
		claim, err = testService.claimDelivery(ctx, tx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	msg, _ := json.Marshal(sampleMessage)
	if err := testService.dispatch(ctx, id, kindWebhook, &claim, msg, "", mailMessage{}); err != nil {
		t.Fatal(err)
	}
	// Simulate an abrupt exit at the hand-off boundary. Neither the normal
	// outcome nor the fallback receipt has run. No live worker owns the lease.
	if _, err := testPool.Exec(ctx, `WITH aged AS (
		UPDATE notify_deliveries SET created_at = now() - interval '4 minutes', claimed_at = now() - interval '3 minutes'
		WHERE id = $1 RETURNING id, claimed_at
	) UPDATE notify_delivery_attempts SET started_at = aged.claimed_at FROM aged WHERE delivery_id = aged.id`, id); err != nil {
		t.Fatal(err)
	}
	restarted := &Service{pool: testPool, queue: testService.queue, box: testBox, client: testService.client}
	if n, err := restarted.reconcile(ctx); n != 1 || err != nil {
		t.Fatalf("restart reconciliation = %d, %v", n, err)
	}
	if err := workOnce(t, id); err != nil {
		t.Fatal(err)
	}
	if got := deliveryByID(t, id); !got.DuplicateRisk || got.Status != "skipped" || got.Attempts != 1 ||
		got.ErrorCode != "notify.delivery_unknown" || len(got.AttemptHistory) != 1 || got.AttemptHistory[0].Outcome != "unknown" {
		t.Fatalf("unrecorded attempt was lost: %+v", got)
	}
	if err := restarted.updateChannel(ctx, channel.ID, channelInput{Name: channel.Name, URL: receiver.URL + "/new"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := restarted.retry(ctx, id, "admin", nil); !errors.Is(err, errRetryForbidden) {
		t.Fatalf("revoked retry: %v", err)
	}
	if got := deliveryByID(t, id); got.ErrorCode != "notify.delivery_unknown" || got.RetryBlockedReason != "target_changed" ||
		!got.RetryBlocked || len(receiver.received()) != 1 {
		t.Fatalf("revocation rewrote or replayed an unconfirmed send: %+v", got)
	}
}
