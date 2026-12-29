package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
	"picus/internal/jobs"
)

func TestEmailRetryRequiresContinuousRecipientAuthorization(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 20)
	ctx := t.Context()
	// No queue jobs: drive both the automatic and the final attempt explicitly.
	insert := func(recipient string) int64 {
		t.Helper()
		var id int64
		err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries
			(channel_id, event, title, message, recipient, target_revision)
			VALUES ($1,'workflow','report','{"event":"workflow","title":"report","text":"private"}',$2,0)
			RETURNING id`, channel.ID, recipient).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	auto, manual, kept := insert("ops@example.com"), insert("ops@example.com"), insert("dba@example.com")
	smtp.mu.Lock()
	smtp.failNext = 2
	smtp.mu.Unlock()
	worker := sendWorker{service: testService}
	for i, id := range []int64{auto, manual} {
		err := worker.Work(ctx, &jobs.Job[sendArgs]{Attempt: 1, MaxAttempts: 2 - i, Args: sendArgs{DeliveryID: id}})
		if err == nil {
			t.Fatal("first SMTP attempt should fail")
		}
	}
	failed := deliveryByID(t, manual)
	if deliveryByID(t, auto).Status != "retrying" || failed.Status != "failed" || failed.ErrorCode != "notify.delivery_smtp_failed" {
		t.Fatalf("test did not reach the retry boundary: %+v", failed)
	}
	replacement := newFakeSMTP(t)
	update := func(to ...string) {
		t.Helper()
		next := *channel.Email
		next.Recipients, next.Port = to, mustPort(replacement)
		next.From = "reports@example.com"
		err := testService.updateChannel(ctx, channel.ID, channelInput{Name: channel.Name, Email: &next, Secret: "rotated"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
	}
	update("dba@example.com", "new@example.com")
	update("ops@example.com", "dba@example.com", "new@example.com")
	// This snapshot was selected before the edit but committed after both
	// edits. An eager cancellation alone cannot see it.
	late := insert("ops@example.com")
	for _, id := range []int64{auto, late, kept} {
		if err := workOnce(t, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{auto, manual, late} {
		got := deliveryByID(t, id)
		if !got.RetryBlocked || got.RetryBlockedReason != "recipient_removed" || got.Status != "failed" || got.Recipient != "ops@example.com" {
			t.Fatalf("a removed address retained authorization: %+v", got)
		}
		if id == manual && (got.Error != failed.Error || got.ErrorCode != failed.ErrorCode || got.Attempts != failed.Attempts) {
			t.Fatalf("original failure was rewritten: before=%+v after=%+v", failed, got)
		}
		if id == late && got.Attempts != 0 || id == auto && got.Attempts != 1 {
			t.Fatalf("a refusal was counted as an SMTP attempt: %+v", got)
		}
		status, body := api(t, "admin", http.MethodPost, fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", id), nil)
		if status != http.StatusConflict || !strings.Contains(string(body), "notify.retry_forbidden") {
			t.Fatalf("manual retry = %d %s", status, body)
		}
	}
	if got := deliveryByID(t, kept); got.Status != "sent" || got.Attempts != 1 {
		t.Fatalf("continuously authorized recipient was lost: %+v", got)
	}
	mails := replacement.received()
	if len(smtp.received()) != 0 || len(mails) != 1 || len(mails[0].To) != 1 ||
		mails[0].To[0] != "dba@example.com" || mails[0].From != "reports@example.com" {
		t.Fatalf("unexpected delivery after SMTP rotation: %+v", mails)
	}
}

func TestDeliveryClaimSerializesRevocationAndDuplicateJobs(t *testing.T) {
	for _, outcome := range []int{200, 503} {
		t.Run(fmt.Sprint(outcome), func(t *testing.T) {
			setup(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			entered := make(chan struct{})
			hold, release := context.WithCancel(ctx)
			defer release()
			var once sync.Once
			original := newReceiver(t, func(int) (int, string) {
				once.Do(func() { close(entered) })
				<-hold.Done()
				return outcome, ""
			})
			replacement := newReceiver(t, always(200, ""))
			channel := newChannel(t, kindWebhook, original.URL+"/hook", "")
			id := insertDelivery(t, channel.ID, "pending", 0)
			pending := insertDelivery(t, channel.ID, "retrying", 0)
			result := make(chan error, 1)
			go func() {
				result <- (&sendWorker{service: testService}).Work(ctx, &jobs.Job[sendArgs]{Attempt: 1, MaxAttempts: 6, Args: sendArgs{DeliveryID: id}})
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("receiver did not see the first request")
			}
			if err := workOnce(t, id); err != nil {
				t.Fatal(err)
			}
			if err := testService.updateChannel(ctx, channel.ID, channelInput{Name: channel.Name, URL: replacement.URL + "/hook"}, "admin"); err != nil {
				t.Fatal(err)
			}
			if got := deliveryByID(t, id); got.Status != "skipped" || got.ErrorCode != "notify.delivery_unknown" || got.SentAt != nil {
				t.Fatalf("in-flight send presented as a withdrawal: %+v", got)
			}
			release()
			if err := <-result; (err == nil) != (outcome == 200) {
				t.Fatalf("late response %d: %v", outcome, err)
			}
			got := deliveryByID(t, id)
			if outcome == 200 && (got.Status != "sent" || got.SentAt == nil || got.Error != "") {
				t.Fatalf("accepted send lost: %+v", got)
			}
			if outcome == 503 && (got.Status != "failed" || !got.RetryBlocked || got.ErrorCode != "notify.delivery_receiver_http") {
				t.Fatalf("late failure was not terminal: %+v", got)
			}
			for _, candidate := range []int64{id, pending} {
				if err := workOnce(t, candidate); err != nil {
					t.Fatal(err)
				}
			}
			if got := deliveryByID(t, pending); got.Status != "failed" || got.ErrorParams["reason"] != "target_changed" {
				t.Fatalf("pending send was not revoked: %+v", got)
			}
			if len(original.received()) != 1 || len(replacement.received()) != 0 {
				t.Fatalf("receiver counts: original=%d replacement=%d", len(original.received()), len(replacement.received()))
			}
		})
	}
}

func TestDisabledChannelDoesNotResumeOldJobsOrTests(t *testing.T) {
	setup(t)
	ctx := t.Context()
	receiver := newReceiver(t, always(200, ""))
	channel := newChannel(t, kindWebhook, receiver.URL+"/hook", "")
	first := insertDelivery(t, channel.ID, "retrying", 0)
	enable := func(value bool) {
		t.Helper()
		if err := testService.updateChannel(ctx, channel.ID, channelInput{Name: channel.Name, Enabled: &value}, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	enable(false)
	testID, err := testService.sendTest(ctx, channel.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	enable(true)
	// Simulate a pending and a previously failed row committed from a stale
	// snapshot after the channel editor released its lock.
	stale := insertDelivery(t, channel.ID, "pending", 0)
	failed := insertDelivery(t, channel.ID, "failed", 0)
	for _, id := range []int64{first, stale, testID} {
		if err := workOnce(t, id); err != nil {
			t.Fatal(err)
		}
		if got := deliveryByID(t, id); got.Status != "failed" || !got.RetryBlocked {
			t.Fatalf("old delivery was not stopped: %+v", got)
		}
	}
	if err := testService.retry(ctx, failed, "admin", nil); err != errRetryForbidden {
		t.Fatalf("retry after re-enable: %v", err)
	}
	if len(receiver.received()) != 0 {
		t.Fatal("re-enabling a channel revived an old intent")
	}
	// A new send uses the current address. A secret-only edit leaves that
	// address authorized and the attempt must pick up the rotated secret.
	var id int64
	snapshot, err := json.Marshal(sampleMessage)
	if err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message, target_revision)
		SELECT id, 'created', 'alert', $2, target_revision FROM notify_channels WHERE id=$1 RETURNING id`, channel.ID, snapshot).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := testService.updateChannel(ctx, channel.ID, channelInput{Name: channel.Name, Secret: "rotated"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := workOnce(t, id); err != nil {
		t.Fatal(err)
	}
	if calls := receiver.received(); len(calls) != 1 || calls[0].Header.Get("Authorization") != "Bearer rotated" {
		t.Fatal("new notification did not use exactly the current secret")
	}
}

func TestRetractedRecoveryStopsOnlyThatCyclesPendingNotifications(t *testing.T) {
	setup(t)
	ctx := t.Context()
	receiver := newReceiver(t, always(200, ""))
	channel := newChannel(t, kindWebhook, receiver.URL+"/hook", "")
	var affected []int64
	for _, state := range []string{"pending", "retrying", "held", "muted", "failed", "sent", "digested"} {
		var id int64
		if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries
			(channel_id, event, cycle_id, title, message, status) VALUES ($1,'resolved',17,'old','{}',$2) RETURNING id`,
			channel.ID, state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		affected = append(affected, id)
	}
	control := insertDelivery(t, channel.ID, "pending", 0)
	commitChange(t, sampleChange(incidents.ChangeCycleRecoveryRetracted, 17))
	for i, id := range affected {
		if err := workOnce(t, id); err != nil {
			t.Fatal(err)
		}
		d := deliveryByID(t, id)
		if d.Status != []string{"skipped", "skipped", "skipped", "skipped", "failed", "sent", "digested"}[i] ||
			d.RetryBlocked != (i < 5) || (i < 4 && d.ErrorParams["reason"] != "recovery_retracted") {
			t.Fatalf("unexpected retraction outcome: %+v", d)
		}
	}
	if err := workOnce(t, control); err != nil || len(receiver.received()) != 1 {
		t.Fatalf("unrelated delivery affected: %v", err)
	}
}

func TestManualRetryRefusesExpiredWorkflowStepBeforeSettlement(t *testing.T) {
	setup(t)
	ctx := t.Context()
	channel := newChannel(t, kindWebhook, newReceiver(t, always(200, "")).URL, "")
	var id int64
	err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries
		(channel_id,event,workflow_run_id,title,message,status,error,attempts)
		VALUES ($1,'workflow',42,'report','{}','failed','previous failure',3) RETURNING id`, channel.ID).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{pool: testPool, box: testBox, queue: testService.queue}
	svc.UseWorkflowDeadline(func(ctx context.Context, tx pgx.Tx, run, delivery int64) (*time.Time, error) {
		if run != 42 || delivery != id {
			t.Fatalf("manual retry checked the wrong step: %d/%d", run, delivery)
		}
		var deadline time.Time
		err := tx.QueryRow(ctx, `SELECT statement_timestamp() - interval '1 second'`).Scan(&deadline)
		return &deadline, err
	})
	if err := svc.retry(ctx, id, "admin", nil); err != errRetryForbidden {
		t.Fatalf("expired retry: %v", err)
	}
	got := deliveryByID(t, id)
	if got.Status != "failed" || got.RetryBlockedReason != "step_timeout" || got.Attempts != 3 || got.Error != "previous failure" {
		t.Fatalf("expired step was requeued or had its history rewritten: %+v", got)
	}
}
