package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/jobs"
	"picus/internal/secrets"
)

// recordingHandler keeps the levels of the log records it sees.
type recordingHandler struct {
	mu     *sync.Mutex
	levels *[]slog.Level
}

func (h recordingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	*h.levels = append(*h.levels, r.Level)
	return nil
}
func (h recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h recordingHandler) WithGroup(string) slog.Handler      { return h }

// serviceWithKey is a service on the shared database that seals and opens with the given master key.
// Its queue is never started: these tests only use the API and the startup check.
func serviceWithKey(t *testing.T, key string) (*Service, http.Handler, *[]slog.Level) {
	t.Helper()
	box, err := secrets.New(key)
	if err != nil {
		t.Fatal(err)
	}
	var levels []slog.Level
	log := slog.New(recordingHandler{mu: &sync.Mutex{}, levels: &levels})
	cfg := config.Config{SiteTimezone: "Asia/Shanghai"}
	authService := auth.NewService(testPool)
	service := New(testPool, authService, box, jobs.New(testPool, log), cfg, log)
	handler := httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, testPool.Ping, service)
	return service, handler, &levels
}

func apiVia(t *testing.T, handler http.Handler, method, path string, body any) (int, []byte) {
	t.Helper()
	old := testHandler
	testHandler = handler
	defer func() { testHandler = old }()
	return api(t, "admin", method, path, body)
}

func TestChannelCanBeRepairedAfterTheMasterKeyChanged(t *testing.T) {
	setup(t)
	good := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", good.URL+"/robot/send?access_token=old-token", "plain secret one")
	path := fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID)
	status, raw := api(t, "admin", "POST", path+"/test", nil)
	mustStatus(t, 200, status, raw)
	sentBefore := decode[Delivery](t, raw)

	// With the original key nothing is wrong and nothing is logged.
	sameKey, _, sameKeyLevels := serviceWithKey(t, "test-master-key-test-master-key-00")
	sameKey.CheckCredentials(context.Background())
	if len(*sameKeyLevels) != 0 {
		t.Fatalf("healthy credentials logged %v", *sameKeyLevels)
	}

	other, handler, levels := serviceWithKey(t, "another-master-key-another-master-k")
	status, raw = apiVia(t, handler, "GET", "/api/v1/notify/channels", nil)
	mustStatus(t, 200, status, raw)
	if items := decode[struct{ Items []Channel }](t, raw).Items; len(items) != 1 || items[0].CredentialsOK {
		t.Fatalf("with another key: %s", raw)
	}
	status, raw = api(t, "admin", "GET", "/api/v1/notify/channels", nil)
	mustStatus(t, 200, status, raw)
	if items := decode[struct{ Items []Channel }](t, raw).Items; len(items) != 1 || !items[0].CredentialsOK {
		t.Fatalf("with the original key: %s", raw)
	}

	other.CheckCredentials(context.Background())
	if len(*levels) != 1 || (*levels)[0] != slog.LevelError {
		t.Fatalf("startup check logged %v, want one error", *levels)
	}

	// Without a new address there is nothing to rebuild the credentials from.
	if status, raw := apiVia(t, handler, "PUT", path, map[string]any{"name": channel.Name}); status != 400 {
		t.Fatalf("update without url: status %d, want 400: %s", status, raw)
	}
	newAddress := good.URL + "/robot/send?access_token=new-token"
	status, raw = apiVia(t, handler, "PUT", path, map[string]any{"name": channel.Name, "url": newAddress, "secret": "plain secret two"})
	mustStatus(t, 200, status, raw)
	if repaired := decode[Channel](t, raw); repaired.ID != channel.ID || !repaired.CredentialsOK || !repaired.HasSecret {
		t.Fatalf("repaired = %+v", repaired)
	}
	status, raw = apiVia(t, handler, "POST", path+"/test", nil)
	mustStatus(t, 200, status, raw)
	if sent := decode[Delivery](t, raw); sent.Status != "sent" || sent.ChannelID != channel.ID {
		t.Fatalf("test after repair: %s", raw)
	}
	if calls := good.received(); len(calls) != 2 || calls[1].Query.Get("access_token") != "new-token" || calls[1].Query.Get("sign") == "" {
		t.Fatalf("receiver got %+v", calls)
	}
	if got := deliveryByID(t, sentBefore.ID); got.ChannelID != channel.ID || got.Status != "sent" {
		t.Fatalf("earlier delivery changed: %+v", got)
	}
}

func insertDelivery(t *testing.T, channelID int64, status string, age time.Duration) int64 {
	t.Helper()
	snapshot, _ := json.Marshal(sampleMessage)
	var id int64
	if err := testPool.QueryRow(context.Background(),
		`INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message, status, attempts, created_at)
		 VALUES ($1, 'created', 1, 't', $2, $3, 1, now() - $4::interval) RETURNING id`,
		channelID, snapshot, status, fmt.Sprintf("%d seconds", int(age.Seconds()))).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func workOnce(t *testing.T, deliveryID int64) error {
	t.Helper()
	job := &river.Job[sendArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 6}, Args: sendArgs{DeliveryID: deliveryID}}
	return (&sendWorker{service: testService}).Work(context.Background(), job)
}

func TestWorkerSkipsDeliveriesThatAreNotWaiting(t *testing.T) {
	setup(t)
	receiver := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", receiver.URL+"/robot/send?access_token=tok", "")
	for _, status := range []string{"sent", "failed"} {
		id := insertDelivery(t, channel.ID, status, 0)
		if err := workOnce(t, id); err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		if got := deliveryByID(t, id); got.Status != status || got.Attempts != 1 {
			t.Fatalf("%s delivery changed: %+v", status, got)
		}
	}
	if calls := receiver.received(); len(calls) != 0 {
		t.Fatalf("a duplicate job sent %d requests", len(calls))
	}
}

func TestReconcileFailsDeliveriesWhoseJobIsGone(t *testing.T) {
	setup(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM river_job WHERE kind = 'notify_send' AND state = 'scheduled'`)
	})
	receiver := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", receiver.URL+"/robot/send?access_token=tok", "")

	lost := insertDelivery(t, channel.ID, "retrying", 3*time.Minute)
	queued := insertDelivery(t, channel.ID, "retrying", 3*time.Minute)
	fresh := insertDelivery(t, channel.ID, "pending", 30*time.Second)
	sent := insertDelivery(t, channel.ID, "sent", 3*time.Minute)
	// The job is parked in the future so it stays unfinished without running.
	if err := testService.queue.Insert(ctx, sendArgs{DeliveryID: queued}, &river.InsertOpts{MaxAttempts: maxAttempts, ScheduledAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	n, err := testService.reconcile(ctx)
	if err != nil || n != 1 {
		t.Fatalf("reconcile = %d, %v; want 1", n, err)
	}
	if got := deliveryByID(t, lost); got.Status != "failed" || got.Error != "发送任务已丢失，可以手动重发" {
		t.Fatalf("lost delivery: %+v", got)
	}
	for id, want := range map[int64]string{queued: "retrying", fresh: "pending", sent: "sent"} {
		if got := deliveryByID(t, id); got.Status != want {
			t.Errorf("delivery %d is %q, want %q", id, got.Status, want)
		}
	}

	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", lost), nil)
	mustStatus(t, 200, status, raw)
	waitFor(t, 15*time.Second, "the reconciled delivery to be resent", func() bool { return deliveryByID(t, lost).Status == "sent" })
}

func TestReconcileWaitsForRetryAndKeepsItsSendJob(t *testing.T) {
	setup(t)
	receiver := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", receiver.URL+"/robot/send?access_token=tok", "")
	id := insertDelivery(t, channel.ID, "retrying", 3*time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var lockedID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM notify_deliveries WHERE id = $1 FOR UPDATE`, id).Scan(&lockedID); err != nil {
		t.Fatal(err)
	}
	var blockerPID int32
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int64
		err error
	}
	results := make(chan result, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err := testService.reconcile(ctx)
		results <- result{n: n, err: err}
	}()
	t.Cleanup(func() {
		_ = tx.Rollback(context.Background())
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("reconcile did not stop")
		}
	})
	// Observe the database lock wait instead of assuming the goroutine has reached the query.
	waitFor(t, 5*time.Second, "reconcile to wait for the delivery lock", func() bool {
		var waiting bool
		err := testPool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			                 WHERE datname = current_database() AND wait_event_type = 'Lock'
			                   AND $1 = ANY(pg_blocking_pids(pid)) AND query LIKE '%notify_deliveries%')`, blockerPID).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	// Simulate the old attempt ending and a manual retry committing while reconcile is blocked.
	if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'pending' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := testService.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &river.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	got := <-results
	if got.err != nil || got.n != 0 {
		t.Fatalf("reconcile = %d, %v; want 0", got.n, got.err)
	}
	if delivery := deliveryByID(t, id); delivery.Status == "failed" {
		t.Fatalf("retry was marked failed: %+v", delivery)
	}
	waitFor(t, 15*time.Second, "the retried delivery to be sent", func() bool { return deliveryByID(t, id).Status == "sent" })
	if calls := receiver.received(); len(calls) != 1 {
		t.Fatalf("receiver got %d requests, want 1", len(calls))
	}
}

func TestNotificationsDoNotFollowRedirects(t *testing.T) {
	if testService == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	elsewhere := newReceiver(t, always(200, okDingTalk))
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, elsewhere.URL+"/steal", http.StatusFound)
	}))
	t.Cleanup(redirecting.Close)

	err := send(context.Background(), testService.client, kindWebhook, credentials{URL: redirecting.URL + "/hook"}, sampleMessage)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("send = %v, want a failure with HTTP 302", err)
	}
	if calls := elsewhere.received(); len(calls) != 0 {
		t.Fatalf("the redirect target got %d requests", len(calls))
	}
}
