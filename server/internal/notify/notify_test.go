package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/secrets"
	"picus/internal/store"
)

var channelSeq atomic.Int64

var (
	testPool    *pgxpool.Pool
	testService *Service
	testBox     *secrets.Box
	testHandler http.Handler
	testCookies map[string]*http.Cookie // role -> session
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_notify"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Server: config.Server{Timezone: "Asia/Shanghai", PublicURL: "https://picus.example.com"}}
	authService := auth.NewService(testPool)
	if testBox, err = secrets.New("test-master-key-test-master-key-00"); err != nil {
		panic(err)
	}
	queue := jobs.New(testPool, log)
	testService = New(testPool, authService, testBox, queue, cfg, log)
	testService.retryAt = func(int) time.Time { return time.Now() }
	if err := queue.Start(ctx); err != nil {
		panic(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = queue.Stop(stopCtx)
	}()

	testHandler = httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, testPool.Ping, testService)
	testCookies = map[string]*http.Cookie{}
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	for _, role := range []string{"admin", "operator", "viewer"} {
		if _, err := testPool.Exec(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, $2, $1)`, role, string(hash)); err != nil {
			panic(err)
		}
		recorder := httptest.NewRecorder()
		login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"pw"}`, role)))
		login.Header.Set("Content-Type", "application/json")
		testHandler.ServeHTTP(recorder, login)
		testCookies[role] = recorder.Result().Cookies()[0]
	}
	return m.Run()
}

func setup(t *testing.T) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE notify_channels CASCADE`); err != nil {
		t.Fatal(err)
	}
}

// api calls the HTTP API as the given role ("" for nobody) and returns the status and body.
func api(t *testing.T, role, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	if role != "" {
		request.AddCookie(testCookies[role])
	}
	recorder := httptest.NewRecorder()
	testHandler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.Bytes()
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("not JSON: %v: %s", err, raw)
	}
	return value
}

func mustStatus(t *testing.T, want int, status int, body []byte) {
	t.Helper()
	if status != want {
		t.Fatalf("status %d, want %d: %s", status, want, body)
	}
}

func newChannel(t *testing.T, kind, address, secret string) Channel {
	t.Helper()
	status, body := api(t, "admin", "POST", "/api/v1/notify/channels",
		map[string]any{"name": fmt.Sprintf("%s-%d", kind, channelSeq.Add(1)), "kind": kind, "url": address, "secret": secret})
	mustStatus(t, 201, status, body)
	return decode[Channel](t, body)
}

func deliveryByID(t *testing.T, id int64) Delivery {
	t.Helper()
	items, _, err := testService.deliveries(context.Background(), id, 1, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("delivery %d: %v %v", id, items, err)
	}
	return items[0]
}

func allDeliveries(t *testing.T) []Delivery {
	t.Helper()
	items, _, err := testService.deliveries(context.Background(), 0, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// waitFor polls until cond holds, failing after the timeout.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestChannelCRUDAndValidation(t *testing.T) {
	setup(t)
	const address = "https://oapi.dingtalk.com/robot/send?access_token=PLAIN-TOKEN-1"

	for name, body := range map[string]map[string]any{
		"no name":      {"name": " ", "kind": "dingtalk", "url": address},
		"unknown kind": {"name": "x", "kind": "email", "url": address},
		"no url":       {"name": "x", "kind": "dingtalk"},
		"not http":     {"name": "x", "kind": "dingtalk", "url": "ftp://example.com/hook"},
		"relative":     {"name": "x", "kind": "dingtalk", "url": "/robot/send"},
	} {
		if status, raw := api(t, "admin", "POST", "/api/v1/notify/channels", body); status != 400 {
			t.Errorf("%s: status %d, want 400: %s", name, status, raw)
		}
	}

	status, raw := api(t, "admin", "POST", "/api/v1/notify/channels",
		map[string]any{"name": "运维群", "kind": "dingtalk", "url": address, "secret": "plain secret one"})
	mustStatus(t, 201, status, raw)
	created := decode[Channel](t, raw)
	if !created.Enabled || !created.HasSecret || created.Kind != "dingtalk" || created.Target != "https://oapi.dingtalk.com/robot/…" || created.LastDelivery != nil {
		t.Fatalf("created = %+v", created)
	}
	if status, raw := api(t, "admin", "POST", "/api/v1/notify/channels", map[string]any{"name": "运维群", "kind": "wecom", "url": address}); status != 409 {
		t.Fatalf("duplicate name: status %d: %s", status, raw)
	}

	// Neither the API nor the database column in clear text may hold the address or secret.
	var credentialsColumn []byte
	var hint string
	if err := testPool.QueryRow(context.Background(), `SELECT credentials, target_hint FROM notify_channels WHERE id = $1`, created.ID).Scan(&credentialsColumn, &hint); err != nil {
		t.Fatal(err)
	}
	status, listed := api(t, "admin", "GET", "/api/v1/notify/channels", nil)
	mustStatus(t, 200, status, listed)
	for _, leak := range []string{"PLAIN-TOKEN-1", "plain secret one", "access_token"} {
		for where, haystack := range map[string][]byte{"create response": raw, "list response": listed, "credentials column": credentialsColumn, "target_hint": []byte(hint)} {
			if bytes.Contains(haystack, []byte(leak)) {
				t.Errorf("%s contains %q", where, leak)
			}
		}
	}
	if list := decode[struct {
		Items []Channel `json:"items"`
		Total int       `json:"total"`
	}](t, listed); list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("list = %s", listed)
	}

	stored := func() credentials {
		var sealed []byte
		if err := testPool.QueryRow(context.Background(), `SELECT credentials FROM notify_channels WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		plain, err := testBox.Open(secretPurpose, sealed)
		if err != nil {
			t.Fatal(err)
		}
		return decode[credentials](t, plain)
	}
	path := fmt.Sprintf("/api/v1/notify/channels/%d", created.ID)

	// Empty url and secret keep what is stored; omitting enabled keeps it too.
	status, raw = api(t, "admin", "PUT", path, map[string]any{"name": "值班群"})
	mustStatus(t, 200, status, raw)
	if updated := decode[Channel](t, raw); updated.Name != "值班群" || !updated.Enabled || !updated.HasSecret {
		t.Fatalf("renamed = %+v", updated)
	}
	if c := stored(); c.URL != address || c.Secret != "plain secret one" {
		t.Fatalf("stored credentials changed: %+v", c)
	}

	// A new address and secret replace the old; enabled can be turned off.
	status, raw = api(t, "admin", "PUT", path, map[string]any{"name": "值班群", "url": "https://hooks.example.com/a/b", "secret": "plain secret two", "enabled": false})
	mustStatus(t, 200, status, raw)
	if updated := decode[Channel](t, raw); updated.Enabled || updated.Target != "https://hooks.example.com/a/…" {
		t.Fatalf("replaced = %+v", updated)
	}
	if c := stored(); c.URL != "https://hooks.example.com/a/b" || c.Secret != "plain secret two" {
		t.Fatalf("stored credentials = %+v", c)
	}

	status, raw = api(t, "admin", "PUT", path, map[string]any{"name": "值班群", "clear_secret": true})
	mustStatus(t, 200, status, raw)
	if updated := decode[Channel](t, raw); updated.HasSecret {
		t.Fatalf("secret not cleared: %+v", updated)
	}
	if c := stored(); c.URL != "https://hooks.example.com/a/b" || c.Secret != "" {
		t.Fatalf("stored credentials = %+v", c)
	}

	// A secret belongs to its address: a new address alone does not take the stored secret along.
	status, raw = api(t, "admin", "PUT", path, map[string]any{"name": "值班群", "secret": "plain secret three"})
	mustStatus(t, 200, status, raw)
	status, raw = api(t, "admin", "PUT", path, map[string]any{"name": "值班群", "url": "https://other.example.com/hook"})
	mustStatus(t, 200, status, raw)
	if updated := decode[Channel](t, raw); updated.HasSecret {
		t.Fatalf("secret carried to the new address: %+v", updated)
	}
	if c := stored(); c.URL != "https://other.example.com/hook" || c.Secret != "" {
		t.Fatalf("stored credentials = %+v", c)
	}

	other := newChannel(t, "wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k", "")
	if status, raw := api(t, "admin", "PUT", path, map[string]any{"name": other.Name}); status != 409 {
		t.Fatalf("rename onto an existing name: status %d: %s", status, raw)
	}
	if status, raw := api(t, "admin", "PUT", path, map[string]any{"name": "x", "url": "nope"}); status != 400 {
		t.Fatalf("bad url on update: status %d: %s", status, raw)
	}
	if status, raw := api(t, "admin", "PUT", "/api/v1/notify/channels/9999", map[string]any{"name": "x"}); status != 404 {
		t.Fatalf("update of a missing channel: status %d: %s", status, raw)
	}

	status, raw = api(t, "admin", "DELETE", path, nil)
	mustStatus(t, 204, status, raw)
	if status, raw := api(t, "admin", "DELETE", path, nil); status != 404 {
		t.Fatalf("second delete: status %d: %s", status, raw)
	}

	var audited int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action LIKE 'notify.channel.%' AND target = $1`, fmt.Sprintf("notify_channel:%d", created.ID)).Scan(&audited); err != nil || audited < 5 {
		t.Fatalf("audit rows for the channel: %d, %v", audited, err)
	}
}

func TestOnlyAdminsCanUseTheAPI(t *testing.T) {
	setup(t)
	for _, role := range []string{"viewer", "operator"} {
		for _, route := range []string{
			"GET /api/v1/notify/channels", "POST /api/v1/notify/channels", "PUT /api/v1/notify/channels/1",
			"DELETE /api/v1/notify/channels/1", "POST /api/v1/notify/channels/1/test",
			"GET /api/v1/notify/deliveries", "POST /api/v1/notify/deliveries/1/retry",
		} {
			method, path, _ := strings.Cut(route, " ")
			if status, raw := api(t, role, method, path, map[string]any{}); status != 403 {
				t.Errorf("%s %s: status %d, want 403: %s", role, route, status, raw)
			}
		}
	}
	if status, _ := api(t, "", "GET", "/api/v1/notify/channels", nil); status != 401 {
		t.Errorf("anonymous: status %d, want 401", status)
	}
}

func TestSendTestRecordsADelivery(t *testing.T) {
	setup(t)
	good := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", good.URL+"/robot/send?access_token=LEAKY-TOKEN", "LEAKY-SECRET")

	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/channels/%d/test", channel.ID), nil)
	mustStatus(t, 200, status, raw)
	sent := decode[Delivery](t, raw)
	if sent.Status != "sent" || sent.Event != "test" || sent.IncidentID != nil || sent.Attempts != 1 || sent.SentAt == nil || sent.Error != "" || sent.ChannelName != channel.Name {
		t.Fatalf("delivery = %+v", sent)
	}
	if calls := good.received(); len(calls) != 1 || calls[0].Query.Get("access_token") != "LEAKY-TOKEN" {
		t.Fatalf("receiver got %+v", calls)
	}

	// A refusing receiver and an unreachable one both end as a failed delivery whose error hides the address.
	refusing := newReceiver(t, always(200, `{"errcode":310000,"errmsg":"keywords not in content"}`))
	refused := newChannel(t, "wecom", refusing.URL+"/cgi-bin/webhook/send?key=LEAKY-TOKEN", "")
	gone := newReceiver(t, always(200, okDingTalk))
	unreachable := newChannel(t, "feishu", gone.URL+"/open-apis/bot/v2/hook/LEAKY-TOKEN", "LEAKY-SECRET")
	gone.Close()
	for _, ch := range []Channel{refused, unreachable} {
		status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/channels/%d/test", ch.ID), nil)
		mustStatus(t, 200, status, raw)
		failed := decode[Delivery](t, raw)
		if failed.Status != "failed" || failed.Error == "" || failed.Attempts != 1 || failed.SentAt != nil {
			t.Fatalf("%s: delivery = %+v", ch.Kind, failed)
		}
		var stored string
		if err := testPool.QueryRow(context.Background(), `SELECT error FROM notify_deliveries WHERE id = $1`, failed.ID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{string(raw), stored} {
			if strings.Contains(text, "LEAKY") || strings.Contains(text, "webhook/send") || strings.Contains(text, "open-apis") {
				t.Errorf("%s: error leaks the address: %s", ch.Kind, text)
			}
		}
	}

	status, raw = api(t, "admin", "GET", "/api/v1/notify/channels", nil)
	mustStatus(t, 200, status, raw)
	for _, ch := range decode[struct{ Items []Channel }](t, raw).Items {
		if ch.LastDelivery == nil || ch.LastDelivery.Event != "test" {
			t.Errorf("channel %d last_delivery = %+v", ch.ID, ch.LastDelivery)
		}
		if (ch.ID == channel.ID) != (ch.LastDelivery.Status == "sent") {
			t.Errorf("channel %d last_delivery status = %q", ch.ID, ch.LastDelivery.Status)
		}
	}
	if status, raw := api(t, "admin", "POST", "/api/v1/notify/channels/9999/test", nil); status != 404 {
		t.Fatalf("test of a missing channel: status %d: %s", status, raw)
	}
}

// sampleChange is a change of incident id with its alert cycle (the cycle has the same id).
func sampleChange(kind incidents.ChangeKind, id int64) incidents.Change {
	started := time.Now().Add(-time.Hour)
	cycle := &incidents.AlertCycle{ID: id, Status: "firing", TriggerCount: 1, OpenedAt: started, LastTriggeredAt: started}
	if kind == incidents.ChangeCycleSettled {
		resolved := time.Now()
		cycle.Status, cycle.TriggerCount, cycle.ResolvedAt = "resolved", 3, &resolved
	}
	return incidents.Change{Kind: kind, Cycle: cycle, Incident: incidents.Incident{
		ID: id, Title: "磁盘将满", Severity: "P1", Status: incidents.StatusFiring, AlertCount: 1, StartedAt: started,
	}}
}

// commitChange runs the incident hook in a transaction, the way the incident service does.
func commitChange(t *testing.T, change incidents.Change) {
	t.Helper()
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := testService.onChange(ctx, tx, change); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestChangeNotifiesEnabledChannelsOnly(t *testing.T) {
	setup(t)
	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 1))
	if got := allDeliveries(t); len(got) != 0 {
		t.Fatalf("no channels, yet deliveries = %+v", got)
	}

	on := newReceiver(t, always(200, okDingTalk))
	off := newReceiver(t, always(200, okDingTalk))
	enabled := newChannel(t, "wecom", on.URL+"/send?key=k", "")
	disabled := newChannel(t, "wecom", off.URL+"/send?key=k", "")
	if status, raw := api(t, "admin", "PUT", fmt.Sprintf("/api/v1/notify/channels/%d", disabled.ID), map[string]any{"name": disabled.Name, "enabled": false}); status != 200 {
		t.Fatalf("disable: %d %s", status, raw)
	}

	// Incident lifecycle changes are not notified: only the start and end of an alert cycle are.
	commitChange(t, sampleChange(incidents.ChangeCreated, 2))
	commitChange(t, sampleChange(incidents.ChangeResolved, 2))
	if got := allDeliveries(t); len(got) != 0 {
		t.Fatalf("lifecycle changes queued deliveries = %+v", got)
	}

	// A change whose transaction rolls back queues nothing.
	ctx := context.Background()
	tx, _ := testPool.Begin(ctx)
	if err := testService.onChange(ctx, tx, sampleChange(incidents.ChangeCycleOpened, 2)); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if got := allDeliveries(t); len(got) != 0 {
		t.Fatalf("rolled back, yet deliveries = %+v", got)
	}

	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 3))
	waitFor(t, 15*time.Second, "the delivery to be sent", func() bool {
		got := allDeliveries(t)
		return len(got) == 1 && got[0].Status == "sent"
	})
	delivery := allDeliveries(t)[0]
	if delivery.ChannelID != enabled.ID || delivery.Event != "created" || delivery.IncidentID == nil || *delivery.IncidentID != 3 ||
		delivery.Title != "【P1 告警】磁盘将满" || delivery.Attempts != 1 {
		t.Fatalf("delivery = %+v", delivery)
	}
	calls := on.received()
	if len(calls) != 1 || !strings.Contains(string(calls[0].Body), "【P1 告警】磁盘将满") || !strings.Contains(string(calls[0].Body), "https://picus.example.com/incidents/3") {
		t.Fatalf("receiver got %+v", calls)
	}
	if len(off.received()) != 0 {
		t.Fatal("a disabled channel was notified")
	}
}

func TestFailedSendIsRetriedUntilItWorks(t *testing.T) {
	setup(t)
	flaky := newReceiver(t, func(n int) (int, string) {
		if n < 3 {
			return 500, "boom"
		}
		return 200, okDingTalk
	})
	newChannel(t, "dingtalk", flaky.URL+"/robot/send?access_token=tok", "")
	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 1))

	// The queue takes a failed job again on a later poll.
	seen := map[string]bool{}
	waitFor(t, 40*time.Second, "the third attempt to succeed", func() bool {
		got := allDeliveries(t)
		if len(got) != 1 {
			return false
		}
		seen[got[0].Status] = true
		return got[0].Status == "sent"
	})
	delivery := allDeliveries(t)[0]
	if !seen["retrying"] || delivery.Attempts != 3 || delivery.Error != "" || delivery.SentAt == nil || len(flaky.received()) != 3 {
		t.Fatalf("seen %v, delivery = %+v, receiver calls = %d", seen, delivery, len(flaky.received()))
	}
}

func TestLastAttemptMarksFailedAndRetryRequeues(t *testing.T) {
	setup(t)
	receiver := newReceiver(t, always(500, "boom"))
	channel := newChannel(t, "webhook", receiver.URL+"/hook?token=TOKEN-XYZ", "")
	// The delivery is inserted without a job, so the queue does not retry it behind the test's back.
	snapshot, _ := json.Marshal(sampleMessage)
	var id int64
	if err := testPool.QueryRow(context.Background(),
		`INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message) VALUES ($1, 'created', 1, 't', $2) RETURNING id`,
		channel.ID, snapshot).Scan(&id); err != nil {
		t.Fatal(err)
	}

	// Drive the worker directly so the attempt budget is exercised without waiting for the queue's backoff.
	worker := &sendWorker{service: testService}
	attempt := func(n, max int) error {
		return worker.Work(context.Background(), &jobs.Job[sendArgs]{Attempt: n, MaxAttempts: max, Args: sendArgs{DeliveryID: id}})
	}
	if err := attempt(2, 6); err == nil {
		t.Fatal("a failed send must return an error so the queue retries it")
	}
	if got := deliveryByID(t, id); got.Status != "retrying" || !strings.Contains(got.Error, "HTTP 500") || strings.Contains(got.Error, "TOKEN-XYZ") {
		t.Fatalf("before the last attempt: %+v", got)
	}
	if err := attempt(6, 6); err == nil {
		t.Fatal("the last failed attempt still reports the error")
	}
	failed := deliveryByID(t, id)
	if failed.Status != "failed" || failed.SentAt != nil {
		t.Fatalf("after the last attempt: %+v", failed)
	}

	// Retrying only works on failed deliveries, and keeps the attempt count.
	if status, raw := api(t, "admin", "POST", "/api/v1/notify/deliveries/9999/retry", nil); status != 404 {
		t.Fatalf("retry of a missing delivery: status %d: %s", status, raw)
	}
	receiver.setRespond(always(200, ""))
	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", id), nil)
	mustStatus(t, 200, status, raw)
	if queued := decode[Delivery](t, raw); queued.Status != "pending" || queued.Attempts != failed.Attempts {
		t.Fatalf("after retry: %+v, want pending with %d attempts", queued, failed.Attempts)
	}
	waitFor(t, 15*time.Second, "the retried delivery to be sent", func() bool { return deliveryByID(t, id).Status == "sent" })
	if got := deliveryByID(t, id); got.Attempts != failed.Attempts+1 || got.Error != "" {
		t.Fatalf("after the retried send: %+v", got)
	}
	if status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/deliveries/%d/retry", id), nil); status != 409 {
		t.Fatalf("retry of a sent delivery: status %d: %s", status, raw)
	}
}

func TestDeletedChannelLeavesNothingToSend(t *testing.T) {
	setup(t)
	channel := newChannel(t, "wecom", "http://127.0.0.1:1/send?key=k", "")
	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 1))
	if got := allDeliveries(t); len(got) != 1 {
		t.Fatalf("deliveries = %+v", got)
	}
	status, raw := api(t, "admin", "DELETE", fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID), nil)
	mustStatus(t, 204, status, raw)
	if got := allDeliveries(t); len(got) != 0 {
		t.Fatalf("deliveries survived the channel: %+v", got)
	}
	worker := &sendWorker{service: testService}
	job := &jobs.Job[sendArgs]{Attempt: 1, MaxAttempts: 6, Args: sendArgs{DeliveryID: 12345}}
	if err := worker.Work(context.Background(), job); err != nil {
		t.Fatalf("a job for a vanished delivery must succeed, got %v", err)
	}
}

// A channel that cannot edit the alert card gets a short "fixed" message when the cycle settles,
// titled like the original card; a quiet settlement sends nothing.
func TestSettledCycleSendsAShortFixedMessage(t *testing.T) {
	setup(t)
	receiver := newReceiver(t, always(204, ""))
	newChannel(t, "webhook", receiver.URL+"/hook", "")
	commitChange(t, sampleChange(incidents.ChangeCycleOpened, 5))

	quiet := sampleChange(incidents.ChangeCycleSettled, 6)
	quiet.Quiet = true
	commitChange(t, quiet)

	settled := sampleChange(incidents.ChangeCycleSettled, 5)
	settled.Incident.Title = "磁盘将满（已改名）"
	commitChange(t, settled)
	waitFor(t, 15*time.Second, "both messages to be sent", func() bool {
		got := allDeliveries(t)
		return len(got) == 2 && got[0].Status == "sent" && got[1].Status == "sent"
	})
	fixed := allDeliveries(t)[0] // newest first
	if fixed.Event != "resolved" || fixed.Title != "已修复：磁盘将满" || fixed.IncidentID == nil || *fixed.IncidentID != 5 {
		t.Fatalf("fixed delivery = %+v", fixed)
	}
	calls := receiver.received()
	if len(calls) != 2 {
		t.Fatalf("receiver got %d calls", len(calls))
	}
	var body map[string]any
	for _, c := range calls {
		if b := decodeBody(t, c); b["event"] == "resolved" {
			body = b
		}
	}
	if text, _ := body["text"].(string); body["title"] != "已修复：磁盘将满" ||
		!strings.Contains(text, "共触发 3 次") || !strings.Contains(text, "/incidents/5") {
		t.Fatalf("fixed body = %v", body)
	}
}

func TestDeliveryListIsPagedNewestFirst(t *testing.T) {
	setup(t)
	receiver := newReceiver(t, always(200, okDingTalk))
	channel := newChannel(t, "dingtalk", receiver.URL+"/robot/send?access_token=tok", "")
	for range 3 {
		if status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/channels/%d/test", channel.ID), nil); status != 200 {
			t.Fatalf("test send: %d %s", status, raw)
		}
	}
	type page struct {
		Items []Delivery `json:"items"`
		Total int        `json:"total"`
	}
	status, raw := api(t, "admin", "GET", "/api/v1/notify/deliveries?page=1&page_size=2", nil)
	mustStatus(t, 200, status, raw)
	first := decode[page](t, raw)
	if first.Total != 3 || len(first.Items) != 2 || first.Items[0].ID <= first.Items[1].ID || first.Items[0].ChannelName != channel.Name {
		t.Fatalf("first page = %+v", first)
	}
	status, raw = api(t, "admin", "GET", "/api/v1/notify/deliveries?page=2&page_size=2", nil)
	mustStatus(t, 200, status, raw)
	if second := decode[page](t, raw); len(second.Items) != 1 || second.Items[0].ID >= first.Items[1].ID {
		t.Fatalf("second page = %+v", second)
	}
	for _, query := range []string{"page=0", "page_size=101", "page=x"} {
		if status, raw := api(t, "admin", "GET", "/api/v1/notify/deliveries?"+query, nil); status != 400 {
			t.Errorf("%s: status %d: %s", query, status, raw)
		}
	}
}
