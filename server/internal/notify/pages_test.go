package notify

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/config"
	"picus/internal/secrets"
)

type pageBotStub struct {
	Bot
	calls, delivered int
	fails            bool
	title, body      string
}

func (*pageBotStub) BoundRecipientEnabled(platform string) bool { return platform == "feishu" }

func (b *pageBotStub) DeliverToBoundUser(_ context.Context, _ int64, platform, person, title, body string) error {
	b.calls++
	if platform != "feishu" || person != "personal-recipient" || b.fails {
		return errors.New("delivery rejected")
	}
	b.delivered++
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

func (tx *pageDeliveryTx) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	return pageRow(func(out ...any) error {
		if len(args) == 1 {
			*out[0].(*string) = tx.status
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
	for _, revoked := range []bool{false, true} {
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
		sendErr, err := svc.attemptPageDelivery(context.Background(), tx, 42, false)
		if err != nil || sendErr == nil || tx.status != "retrying" {
			t.Fatalf("first attempt = (%v, %v), state = %s", sendErr, err, tx.status)
		}
		bot.fails = false
		if !revoked {
			tx.failRecord = true
			sendErr, err := svc.attemptPageDelivery(context.Background(), tx, 42, false)
			if err == nil || sendErr != nil || tx.status != "retrying" {
				t.Fatalf("record failure = (%v, %v), state = %s", sendErr, err, tx.status)
			}
			tx.failRecord = false
		}
		for range 2 { // retry followed by a duplicate job
			sendErr, err := svc.attemptPageDelivery(context.Background(), tx, 42, false)
			if err != nil || sendErr != nil {
				t.Fatalf("later attempt = (%v, %v)", sendErr, err)
			}
		}
		if revoked {
			if tx.status != "failed" || bot.calls != 1 || bot.delivered != 0 {
				t.Fatalf("delivery reached a revoked reader: state=%s bot=%+v", tx.status, bot)
			}
		} else if tx.status != "sent" || bot.calls != 2 || bot.delivered != 1 ||
			bot.title != "Visible heading" || bot.body != "v5\nhttps://picus.example.com/reports/12/v/5" {
			t.Fatalf("unexpected delivery or retry: state=%s bot=%+v", tx.status, bot)
		}
		if reads != 2 {
			t.Fatalf("expected one current permission check per attempt, got %d", reads)
		}
	}
}
