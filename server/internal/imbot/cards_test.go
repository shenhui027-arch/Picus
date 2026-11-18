package imbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

// fixedPlatform is a platform that takes every card and, when fixed is set, can update none.
type fixedPlatform struct {
	fixed bool
	keys  []string // the key of every card sent, in order
}

func (*fixedPlatform) check(context.Context) error                          { return nil }
func (*fixedPlatform) run(context.Context, handler, func()) error           { return nil }
func (*fixedPlatform) callback(http.ResponseWriter, *http.Request, handler) {}
func (*fixedPlatform) sendText(context.Context, target, string) error       { return nil }
func (*fixedPlatform) displayName(context.Context, string) (string, error)  { return "", nil }
func (r *fixedPlatform) sendCard(_ context.Context, _ target, _ card, key string) (string, string, error) {
	r.keys = append(r.keys, key)
	return fmt.Sprintf("message-%d", len(r.keys)), "", nil
}
func (r *fixedPlatform) updateCard(context.Context, string, string, card) error {
	if r.fixed {
		return errNotUpdatable
	}
	return nil
}

type oneIncident struct{ status string }

func (o *oneIncident) Incident(context.Context, int64) (incidents.Incident, error) {
	return incidents.Incident{ID: 7, Title: "磁盘告警", Severity: "P2", Status: o.status}, nil
}
func (*oneIncident) Act(context.Context, int64, string, auth.User) error { return nil }

func botWith(t *testing.T, platform string, conn connector, deps Deps) *Module {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE imbot_cards, imbot_bindings CASCADE`); err != nil {
		t.Fatal(err)
	}
	bot := New(testPool, nil, deps, slog.New(slog.NewTextHandler(io.Discard, nil)))
	bot.running[platform] = &running{cfg: config{Platform: platform, Enabled: true, settings: settings{Language: "zh-CN"}}, conn: conn}
	return bot
}

// A text message of DingTalk and a WeCom card without an unused code cannot be changed: the
// connectors say so, and the new state of the incident goes out as a new message that replaces
// the tracked one, instead of being recorded as shown.
func TestAStateChangeOfAFixedMessageIsSentAsANewOne(t *testing.T) {
	ctx := context.Background()
	if err := (&dingtalk{}).updateCard(ctx, "text:1", "", card{}); !errors.Is(err, errNotUpdatable) {
		t.Fatalf("DingTalk text update: %v", err)
	}
	if err := (&wecom{}).updateCard(ctx, "task-1", "", card{}); !errors.Is(err, errNotUpdatable) {
		t.Fatalf("WeCom update without a code: %v", err)
	}
	conn, incident := &fixedPlatform{fixed: true}, &oneIncident{status: incidents.StatusFiring}
	bot := botWith(t, DingTalk, conn, Deps{Incidents: incident})
	if err := bot.Deliver(ctx, 0, DingTalk, "chat-1", 7, "", ""); err != nil {
		t.Fatal(err)
	}
	incident.status = incidents.StatusAcknowledged
	if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncCards(ctx); err != nil {
		t.Fatal(err)
	}
	var ref, state string
	if err := testPool.QueryRow(ctx, `SELECT message_ref, state FROM imbot_cards WHERE NOT final`).Scan(&ref, &state); err != nil {
		t.Fatal(err)
	}
	if len(conn.keys) != 2 || ref != "message-2" || state != incidents.StatusAcknowledged+"|" {
		t.Fatalf("%d messages sent, tracking %q in state %q", len(conn.keys), ref, state)
	}
}

// A reservation whose push never finished (the process stopped in between) is left alone while it
// may still be in flight, then taken over and sent under the key it reserved, so the platform sees
// one message however often it is tried.
func TestAnExpiredApprovalReservationIsTakenOver(t *testing.T) {
	conn := &fixedPlatform{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bot := botWith(t, Feishu, conn, Deps{})
	ctx := context.Background()
	var requesterID, approverID int64
	for name, id := range map[string]*int64{"reserve-requester": &requesterID, "reserve-approver": &approverID} {
		if err := testPool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', 'operator') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id) VALUES ('feishu', 'ou_reserve', $1)`, approverID); err != nil {
		t.Fatal(err)
	}
	approvals := actions.New(testPool, jobs.New(testPool, log), oneDevice{}, noIncidents{}, log)
	bot.deps.Users, bot.deps.Approvals = auth.NewService(testPool), approvals
	req, _, err := approvals.ProposeFromAI(ctx, actions.Proposal{Action: "diag.collect", DeviceID: 3, Reason: "check"},
		actions.Origin{Kind: actions.OriginConversation, ID: 1, OnBehalfOf: "reserve-requester", OnBehalfOfID: requesterID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO imbot_cards (kind, ref_id, platform, im_user_id, message_ref, state)
		VALUES ('approval', $1, 'feishu', 'ou_reserve', 'pending:reserved-key', 'pending')`, req.ID); err != nil {
		t.Fatal(err)
	}
	if err := bot.pushApprovals(ctx); err != nil || len(conn.keys) != 0 {
		t.Fatalf("a reservation still in flight was pushed again: %v, %v", conn.keys, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() - interval '5 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := bot.pushApprovals(ctx); err != nil {
		t.Fatal(err)
	}
	var ref string
	if err := testPool.QueryRow(ctx, `SELECT message_ref FROM imbot_cards WHERE ref_id = $1`, req.ID).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if len(conn.keys) != 1 || conn.keys[0] != "reserved-key" || ref != "message-1" {
		t.Fatalf("sent under %v, tracking %q", conn.keys, ref)
	}
}
