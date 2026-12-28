package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/jobs"
	"picus/internal/pages"
	"picus/internal/secrets"
)

type pageBotStub struct {
	Bot
	calls, delivered int
	fails            bool
	title, body      string
	lastID           int64
}

func (*pageBotStub) BoundRecipientEnabled(platform string) bool { return platform == "feishu" }

func (b *pageBotStub) DeliverToBoundUser(_ context.Context, deliveryID int64, platform, person, title, body string) error {
	b.calls++
	if platform != "feishu" || person != "personal-recipient" || b.fails {
		return errors.New("delivery rejected")
	}
	// Feishu deduplicates a retried page delivery by this id.
	if deliveryID != b.lastID {
		b.delivered++
		b.lastID = deliveryID
	}
	b.title, b.body = title, body
	return nil
}

type pageRow func(...any) error

func (r pageRow) Scan(out ...any) error { return r(out...) }

type pageRecipientRows struct {
	pgx.Rows
	visited bool
	sealed  []byte
}

func (r *pageRecipientRows) Next() bool {
	first := !r.visited
	r.visited = true
	return first
}
func (r *pageRecipientRows) Close()     {}
func (r *pageRecipientRows) Err() error { return nil }
func (r *pageRecipientRows) Scan(out ...any) error {
	*out[0].(*int64), *out[1].(*int64) = 3, 4
	*out[2].(*string), *out[3].(*string) = "feishu", "personal-recipient"
	*out[4].(*[]byte) = r.sealed
	return nil
}

type pageDeliveryTx struct {
	pgx.Tx
	status     string
	sealed     []byte
	failRecord bool
}

func (tx *pageDeliveryTx) Begin(context.Context) (pgx.Tx, error) { return tx, nil }
func (*pageDeliveryTx) Commit(context.Context) error             { return nil }
func (*pageDeliveryTx) Rollback(context.Context) error           { return nil }

func (tx *pageDeliveryTx) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	return pageRow(func(out ...any) error {
		if at, ok := out[0].(*time.Time); ok {
			*at = time.Now()
			return nil
		}
		if len(args) == 1 {
			*out[0].(*string) = tx.status
			if len(out) == 11 {
				*out[3].(*bool), *out[4].(*string), *out[5].(*[]byte) = true, kindIMBot, tx.sealed
				*out[7].(*string) = pagePublished
				return nil
			}
			if len(out) == 1 {
				return nil
			}
			*out[1].(*int64), *out[2].(*int), *out[3].(*int64) = 12, 5, 8
			*out[4].(*int64), *out[5].(*int64) = 3, 4
		} else {
			*out[0].(*bool) = true
		}
		return nil
	})
}

func (tx *pageDeliveryTx) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return &pageRecipientRows{sealed: tx.sealed}, nil
}

func (tx *pageDeliveryTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	if tx.failRecord {
		return pgconn.CommandTag{}, errors.New("could not record the delivery")
	}
	tx.status = args[1].(string)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func TestPageDeliveryRetriesWithoutRepeatingSuccessAndRechecksAccess(t *testing.T) {
	box, err := secrets.New("picus-test-material-12345678901234")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal(secretPurpose, []byte(`{"url":"imbot://feishu/@bound"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"retry", "revoked", "restart"} {
		revoked := scenario == "revoked"
		bot := &pageBotStub{fails: true}
		tx := &pageDeliveryTx{status: "pending", sealed: sealed}
		svc := &Service{box: box, bot: bot, cfg: config.Config{Server: config.Server{PublicURL: "https://picus.example.com"}}}
		reads := 0
		svc.UsePageReader(func(_ context.Context, _ pgx.Tx, page int64, version int, person int64) (string, string, error) {
			if page != 12 || version != 5 || person != 8 {
				t.Fatalf("unexpected read scope: %d/%d/%d", page, version, person)
			}
			reads++
			if revoked && reads > 1 {
				return "", "", nil
			}
			return "Visible heading", "/reports/12/v/5", nil
		})
		if err := svc.sendPageDelivery(t.Context(), tx.Begin, 42, false); err == nil || tx.status != "retrying" {
			t.Fatalf("first attempt = %v, state = %s", err, tx.status)
		}
		bot.fails = false
		wantReads, wantCalls := 2, 2
		if !revoked {
			tx.failRecord = true
			if err := svc.sendPageDelivery(t.Context(), tx.Begin, 42, false); err == nil || tx.status != "retrying" || bot.delivered != 1 {
				t.Fatalf("record failure = %v, state = %s, delivered = %d", err, tx.status, bot.delivered)
			}
			tx.failRecord = false
			if scenario == "restart" {
				// No in-memory ack survives a restart. Recheck permissions and use
				// the same delivery id so idempotent receivers can deduplicate.
				svc = &Service{box: box, bot: bot, cfg: svc.cfg, pageReader: svc.pageReader}
				wantReads, wantCalls = 3, 3
			}
		}
		for range 2 { // retry followed by a duplicate job
			if err := svc.sendPageDelivery(t.Context(), tx.Begin, 42, false); err != nil {
				t.Fatalf("later attempt = %v", err)
			}
		}
		if revoked {
			if tx.status != "failed" || bot.calls != 1 || bot.delivered != 0 {
				t.Fatalf("delivery reached a revoked reader: state=%s bot=%+v", tx.status, bot)
			}
		} else if tx.status != "sent" || bot.calls != wantCalls || bot.delivered != 1 || bot.lastID != 42 ||
			bot.title != "Visible heading" || bot.body != "v5\nhttps://picus.example.com/reports/12/v/5" {
			t.Fatalf("unexpected delivery or retry: state=%s bot=%+v", tx.status, bot)
		}
		if reads != wantReads {
			t.Fatalf("expected one current permission check per attempt, got %d", reads)
		}
	}
}

func TestBriefSeriesDeliversOnlyNewIssuesOfTheSubscribedStep(t *testing.T) {
	setup(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	users := auth.NewService(testPool)
	cfg := config.Config{Server: config.Server{PublicURL: "https://picus.example.com"}}
	svc := New(testPool, users, testBox, jobs.New(testPool, log), cfg, log)
	bot := &pageBotStub{}
	svc.bot = bot
	reports := pages.New(testPool, log, 180, 20)
	reports.UseSubscriptions(svc)
	svc.UsePageReader(reports.NotificationPage)
	router := httpapi.New(users, cfg, "test", fstest.MapFS{}, log, testPool.Ping, reports)
	sealed, err := testBox.Seal(secretPurpose, []byte(`{"url":"imbot://feishu/%40bound"}`))
	if err != nil {
		t.Fatal(err)
	}
	var workflow, other int64
	for name, id := range map[string]*int64{"series": &workflow, "same template": &other} {
		if err := testPool.QueryRow(ctx, `INSERT INTO workflows (name, trigger_type) VALUES ($1, 'manual') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id)
		SELECT 'feishu', 'personal-recipient', id FROM users WHERE username = 'viewer'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(ctx, `DELETE FROM imbot_bindings WHERE platform = 'feishu' AND im_user_id = 'personal-recipient'`); err != nil {
			t.Error(err)
		}
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('brief-test', 'imbot', 'imbot://feishu/%40bound', $1)`, sealed); err != nil {
		t.Fatal(err)
	}
	publish := func(tx pgx.Tx, workflow int64, step string, retry bool) pages.Receipt {
		t.Helper()
		var run int64
		if err := tx.QueryRow(ctx, `INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
			VALUES ($1, 1, 'manual', 'succeeded') RETURNING id`, workflow).Scan(&run); err != nil {
			t.Fatal(err)
		}
		in := pages.Publication{Kind: "brief", SourceType: "workflow_run", SourceID: run, WorkflowID: workflow,
			PublishKey: "workflow_step:" + step, Actor: "admin", Language: "en", Status: "published", TemplateKey: "daily-health-brief",
			Snapshot: pages.Snapshot{Header: pages.ResolvedHeader{Title: "Daily brief"}, Sources: []pages.Source{},
				Blocks: []pages.ResolvedBlock{{Key: "check", Type: "text", State: "ok"}}}}
		receipt, err := reports.PublishWithReceipt(ctx, tx, in)
		if err != nil {
			t.Fatal(err)
		}
		if retry {
			replayed, err := reports.PublishWithReceipt(ctx, tx, in)
			if err != nil || replayed.PageID != receipt.PageID || replayed.Version != receipt.Version {
				t.Fatalf("retry changed receipt: %+v, %v", replayed, err)
			}
		}
		return receipt
	}
	var first pages.Receipt
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		first = publish(tx, workflow, "daily", false)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/pages/%d/subscription", first.PageID), nil)
	request.AddCookie(testCookies["viewer"])
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	mustStatus(t, http.StatusOK, response.Code, response.Body.Bytes())
	if !decode[struct{ Subscribed bool }](t, response.Body.Bytes()).Subscribed {
		t.Fatalf("subscription was not recorded: %s", response.Body)
	}

	// Keep the queued delivery in this transaction so the regular worker cannot claim it.
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	second := publish(tx, workflow, "daily", true)
	publish(tx, other, "daily", false)
	publish(tx, workflow, "another-step", false)
	var deliveryID, pageID, userID, channelID, bindingID int64
	var count, version int
	err = tx.QueryRow(ctx, `SELECT count(*), min(id), min(page_id), min(page_version), min(page_user_id), min(channel_id), min(page_binding_id)
		FROM notify_deliveries WHERE event = 'page_published'`).Scan(&count, &deliveryID, &pageID, &version, &userID, &channelID, &bindingID)
	if err != nil || count != 1 || pageID != second.PageID || pageID == first.PageID || version != 1 {
		t.Fatalf("expected one notification for the second issue, got %d for %d/v%d: %v", count, pageID, version, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE pages SET visibility = 'private' WHERE id = $1`, second.PageID); err != nil {
		t.Fatal(err)
	}
	prep, err := svc.preparePageDelivery(ctx, tx, pageDelivery{pageID, userID, channelID, bindingID, version})
	if err != nil || prep.reason != "page_version_unavailable" || bot.calls != 0 {
		t.Fatalf("private issue reached the subscriber: %q, %v, calls=%d", prep.reason, err, bot.calls)
	}
	if _, err := tx.Exec(ctx, `UPDATE pages SET visibility = 'platform' WHERE id = $1`, second.PageID); err != nil {
		t.Fatal(err)
	}
	// A disabled channel must be stopped even if its subscription and account
	// still match. Roll this edit back to exercise the valid send afterwards.
	revoked, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := revoked.Exec(ctx, `UPDATE notify_channels SET enabled = false WHERE id = $1`, channelID); err != nil {
		t.Fatal(err)
	}
	if err := svc.sendPageDelivery(ctx, revoked.Begin, deliveryID, false); err != nil {
		t.Fatal(err)
	}
	var stopped bool
	if err := revoked.QueryRow(ctx, `SELECT status = 'failed' AND attempts = 0 AND retry_blocked_reason = 'channel_disabled'
		FROM notify_deliveries WHERE id = $1`, deliveryID).Scan(&stopped); err != nil || !stopped || bot.calls != 0 {
		t.Fatalf("page notification escaped a disabled channel: stopped=%v calls=%d err=%v", stopped, bot.calls, err)
	}
	if err := revoked.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := svc.sendPageDelivery(ctx, tx.Begin, deliveryID, false); err != nil {
			t.Fatalf("delivery failed: %v", err)
		}
	}
	if bot.calls != 1 || bot.body != fmt.Sprintf("v1\nhttps://picus.example.com/reports/%d/v/1", second.PageID) {
		t.Fatalf("unexpected notification: %+v", bot)
	}
}

func TestBoundBindingSnapshotUsesDecodedIMTarget(t *testing.T) {
	setup(t)
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var userID, bindingID int64
	err = tx.QueryRow(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id)
		SELECT 'feishu', 'personal-recipient', id FROM users WHERE username = 'viewer'
		RETURNING user_id, id`).Scan(&userID, &bindingID)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{box: testBox, bot: &pageBotStub{}}
	for _, chat := range []string{"@bound", "%40bound", "%2540bound", "regular-chat"} {
		channel, err := testService.createChannel(ctx, tx, channelInput{
			Name: "bound-" + chat, Kind: kindIMBot, URL: "imbot://feishu/" + chat,
		}, "admin", nil)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := testService.SendTo(ctx, tx, Outgoing{ChannelID: channel, Title: "snapshot", Actor: "admin"})
		if err != nil || len(ids) != 1 {
			t.Fatalf("%s: queue returned %v, %v", chat, ids, err)
		}
		var snapshot []int64
		if err := tx.QueryRow(ctx, `SELECT bound_binding_ids FROM notify_deliveries WHERE id = $1`, ids[0]).Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		gotChannel, gotBinding, err := svc.PageTarget(ctx, tx, userID, channel, bindingID)
		if err != nil {
			t.Fatal(err)
		}
		if chat == "@bound" || chat == "%40bound" {
			if len(snapshot) != 1 || snapshot[0] != bindingID || gotChannel != channel || gotBinding != bindingID {
				t.Fatalf("%s: missing original binding: snapshot=%v page=%d/%d", chat, snapshot, gotChannel, gotBinding)
			}
		} else if snapshot != nil || gotChannel != 0 || gotBinding != 0 {
			t.Fatalf("%s was incorrectly treated as a bound broadcast", chat)
		}
	}
}
