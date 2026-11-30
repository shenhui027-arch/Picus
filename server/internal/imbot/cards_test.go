package imbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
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

func TestIncidentCardRunbookRendering(t *testing.T) {
	const (
		analysisURL  = "https://picus.example.com/analysis"
		runbookURL   = "https://docs.example.com/disk"
		runbookLine  = "[Runbook](" + runbookURL + ")"
		analysisLine = "Related fault，[View analysis](" + analysisURL + ")"
	)
	md := func(s string) map[string]any {
		return map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": s}}
	}
	for _, tt := range []struct {
		name, link string
		show       bool
	}{
		{name: "valid", link: runbookURL, show: true},
		{name: "invalid", link: "javascript:alert(1)"},
		{name: "empty"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := card{Text: "Disk is full", RelatedFault: "Related fault", AnalysisLabel: "View analysis", AnalysisLink: analysisURL,
				RunbookLabel: "Runbook", RunbookLink: tt.link}
			wantMarkdown := "Disk is full"
			wantElements := []any{md("Disk is full")}
			wantJumps := []map[string]any{{"type": 1, "title": "View analysis", "url": analysisURL}}
			if tt.show {
				wantMarkdown += "\n\n" + runbookLine
				wantElements = append(wantElements, md(runbookLine))
				wantJumps = append(wantJumps, map[string]any{"type": 1, "title": "Runbook", "url": runbookURL})
			}
			wantMarkdown += "\n\n" + analysisLine
			wantElements = append(wantElements, md(analysisLine))
			if got := connCardContent(c); got != wantMarkdown {
				t.Errorf("DingTalk content = %q", got)
			}
			if got := connFeishuCard(c)["elements"]; !reflect.DeepEqual(got, wantElements) {
				t.Errorf("Feishu elements = %v", got)
			}
			if got := connWecomCard(c, "task")["jump_list"]; !reflect.DeepEqual(got, wantJumps) {
				t.Errorf("WeCom jumps = %v", got)
			}
		})
	}
}

func TestIncidentCardResolveRequiresConsoleWhileAlertsFire(t *testing.T) {
	bot := &Module{}
	for _, status := range []string{incidents.StatusFiring, incidents.StatusAcknowledged} {
		t.Run(status, func(t *testing.T) {
			inc := incidents.Incident{ID: 42, Status: status, Activity: &incidents.AlertCycle{Status: "firing"}}
			ordinary, oldState, _ := bot.incidentCard(inc, "en")
			wantStyle := "primary"
			wantButtons := 1
			if status == incidents.StatusFiring {
				wantStyle = ""
				wantButtons = 2
			}
			wantResolve := button{Label: "Resolve", Token: "incident:42:resolve", Style: wantStyle}
			if len(ordinary.Buttons) != wantButtons || ordinary.Buttons[wantButtons-1] != wantResolve || ordinary.Text != "" {
				t.Fatalf("normal card: %+v", ordinary)
			}
			inc.FiringCount = 1
			restricted, newState, _ := bot.incidentCard(inc, "en")
			if len(restricted.Buttons) != wantButtons-1 ||
				(status == incidents.StatusFiring && restricted.Buttons[0] != ordinary.Buttons[0]) ||
				!strings.Contains(restricted.Text, "Confirm resolution in the console.") || oldState == newState {
				t.Fatalf("restricted card: %+v, old state = %q, new state = %q", restricted, oldState, newState)
			}
		})
	}
}

// A text message of DingTalk and a WeCom card without an unused code cannot be changed: the
// connectors say so. An alert card belongs to one alert cycle: a retried delivery of that cycle
// does not send it again, and a state change it cannot show ends its syncing instead of sending a
// new message (the notify module sends such channels the short "fixed" message).
func TestAFixedAlertCardIsNotSentAgain(t *testing.T) {
	ctx := context.Background()
	if err := (&dingtalk{}).updateCard(ctx, "text:1", "", card{}); !errors.Is(err, errNotUpdatable) {
		t.Fatalf("DingTalk text update: %v", err)
	}
	if err := (&wecom{}).updateCard(ctx, "task-1", "", card{}); !errors.Is(err, errNotUpdatable) {
		t.Fatalf("WeCom update without a code: %v", err)
	}
	conn := &fixedPlatform{fixed: true}
	bot := botWith(t, DingTalk, conn, Deps{})
	if _, err := testPool.Exec(ctx, `TRUNCATE incidents, notify_channels RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	var incidentID, cycleID, deliveryID int64
	err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('disk', '磁盘告警', 'P2', 'firing', now(), now()) RETURNING id`).Scan(&incidentID)
	if err == nil {
		err = testPool.QueryRow(ctx, `INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
			VALUES ($1, 'firing', now(), now()) RETURNING id`, incidentID).Scan(&cycleID)
	}
	if err == nil {
		err = testPool.QueryRow(ctx, `WITH c AS (INSERT INTO notify_channels (name, kind, target_hint, credentials)
			VALUES ('bot', 'imbot', 'imbot://bot/dingtalk/chat-1', '') RETURNING id)
			INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message)
			SELECT id, 'created', $1, '磁盘告警', jsonb_build_object('incident', jsonb_build_object('title', '磁盘告警',
				'activity', jsonb_build_object('id', $2::bigint))) FROM c RETURNING id`, incidentID, cycleID).Scan(&deliveryID)
	}
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := bot.Deliver(ctx, deliveryID, DingTalk, "chat-1", incidentID, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE incidents SET status = 'acknowledged'`); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncCards(ctx); err != nil {
		t.Fatal(err)
	}
	var ref string
	var cardCycle int64
	var final bool
	if err := testPool.QueryRow(ctx, `SELECT message_ref, cycle_id, final FROM imbot_cards`).Scan(&ref, &cardCycle, &final); err != nil {
		t.Fatal(err)
	}
	if len(conn.keys) != 1 || ref != "message-1" || cardCycle != cycleID || !final {
		t.Fatalf("%d messages sent, tracking %q of cycle %d (want %d), final %v", len(conn.keys), ref, cardCycle, cycleID, final)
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
