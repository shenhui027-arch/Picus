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

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/managed"
	"picus/internal/store"
	"picus/internal/testdb"
)

// fixedPlatform is a platform that takes every card and, when fixed is set, can update none.
type fixedPlatform struct {
	fixed   bool
	keys    []string // the key of every card sent, in order
	cards   []card
	updates []card
}

func (*fixedPlatform) check(context.Context) error                          { return nil }
func (*fixedPlatform) run(context.Context, handler, func()) error           { return nil }
func (*fixedPlatform) callback(http.ResponseWriter, *http.Request, handler) {}
func (*fixedPlatform) sendText(context.Context, target, string) error       { return nil }
func (*fixedPlatform) displayName(context.Context, string) (string, error)  { return "", nil }
func (r *fixedPlatform) sendCard(_ context.Context, _ target, c card, key string) (string, string, error) {
	r.keys = append(r.keys, key)
	r.cards = append(r.cards, c)
	return fmt.Sprintf("message-%d", len(r.keys)), "", nil
}

func TestManagedDeliveryApprovalCards(t *testing.T) {
	conn := &fixedPlatform{}
	bot := botWith(t, Feishu, conn, Deps{PublicURL: "https://picus.example.com"})
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(testPool, log)
	approvals := actions.New(testPool, queue, oneDevice{}, noIncidents{}, log)
	deliveries := managed.New(testPool, queue, nil, nil, approvals.SelfApprovalAllowed, nil, log)
	approvals.UseManagedDecisions(deliveries.DecideApproval)
	bot.deps.Users, bot.deps.Approvals = auth.NewService(testPool), approvals
	for username, role := range map[string]string{"managed-requester": "admin", "managed-approver": "admin", "managed-operator": "operator"} {
		var userID int64
		if err := testPool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', $2) RETURNING id`, username, role).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		if _, err := testPool.Exec(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id) VALUES ('feishu', $1, $2)`, "ou_"+username, userID); err != nil {
			t.Fatal(err)
		}
	}
	var targetID int64
	if err := testPool.QueryRow(ctx, `WITH host AS (INSERT INTO devices (name) VALUES ('managed-card-host') RETURNING id)
		INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		SELECT 'prometheus_rules', id, 'managed-requester', 'managed-requester' FROM host RETURNING id`).Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	var approveID, rejectID int64
	for _, id := range []*int64{&approveID, &rejectID} {
		if err := testPool.QueryRow(ctx, `INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by)
			VALUES ($1, 'digest', 20, 'pending', 'manual', 'managed-requester') RETURNING approval_id`, targetID).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := bot.pushApprovals(ctx); err != nil {
		t.Fatal(err)
	}
	token := fmt.Sprintf("approval:%d:approve", approveID)
	var found bool
	for _, c := range conn.cards {
		if len(c.Buttons) == 2 && c.Buttons[0].Token == token && c.Link == fmt.Sprintf("https://picus.example.com/approvals?id=%d", approveID) {
			found = true
		}
	}
	var recipients string
	if err := testPool.QueryRow(ctx, `SELECT COALESCE(string_agg(im_user_id, ',' ORDER BY im_user_id), '')
		FROM imbot_cards WHERE kind = 'approval' AND ref_id = $1`, approveID).Scan(&recipients); err != nil || recipients != "ou_managed-approver" || !found {
		t.Fatalf("approval card found %v, recipients %q: %v", found, recipients, err)
	}
	for _, op := range []string{"approve", "reject"} {
		value := fmt.Sprintf("approval:%d:%s", approveID, op)
		if result := bot.action(ctx, inAction{Platform: Feishu, UserID: "ou_managed-operator", Token: value}); result.Toast != text("zh-CN", "refuse.forbidden") {
			t.Fatalf("operator pressed %s on a managed card: %+v", op, result)
		}
	}
	bot.handleMessage(ctx, inMessage{Platform: Feishu, UserID: "ou_managed-operator", Text: fmt.Sprintf("reject #%d denied", rejectID)})
	if req, err := approvals.Request(ctx, rejectID); err != nil || req.Status != actions.StatusPending {
		t.Fatalf("operator rejected a managed request: %+v: %v", req, err)
	}
	if result := bot.action(ctx, inAction{Platform: Feishu, UserID: "ou_managed-requester", Token: token}); result.Toast != text("zh-CN", "refuse.self_approval") {
		t.Fatalf("self-approval from IM: %+v", result)
	}
	if result := bot.action(ctx, inAction{Platform: Feishu, UserID: "ou_managed-approver", Token: token}); result.Toast != text("zh-CN", "done_approved") {
		t.Fatalf("approval from IM: %+v", result)
	}
	for _, want := range []struct {
		status, tone, footer string
		final                bool
	}{
		{actions.StatusApproved, "blue", "已批准，等待执行", false},
		{actions.StatusRunning, "blue", "执行中", false},
		{actions.StatusFailed, "red", "执行失败", true},
	} {
		if _, err := testPool.Exec(ctx, `UPDATE managed_deliveries SET status = $2 WHERE approval_id = $1`, approveID, want.status); err != nil {
			t.Fatal(err)
		}
		if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() - interval '1 minute'
			WHERE kind = 'approval' AND ref_id = $1`, approveID); err != nil {
			t.Fatal(err)
		}
		count := len(conn.updates)
		if err := bot.syncCards(ctx); err != nil {
			t.Fatal(err)
		}
		if len(conn.updates) != count+1 {
			t.Fatalf("%s: got %d card updates, want 1", want.status, len(conn.updates)-count)
		}
		c := conn.updates[count]
		if c.Tone != want.tone || len(c.Buttons) != 0 || !strings.HasPrefix(c.Footer, want.footer) {
			t.Fatalf("%s card: %+v", want.status, c)
		}
		var final bool
		if err := testPool.QueryRow(ctx, `SELECT final FROM imbot_cards WHERE kind = 'approval' AND ref_id = $1`, approveID).Scan(&final); err != nil || final != want.final {
			t.Fatalf("%s card final = %v, want %v: %v", want.status, final, want.final, err)
		}
		if want.status == actions.StatusApproved {
			if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET final = true
				WHERE kind = 'approval' AND ref_id = $1`, approveID); err != nil {
				t.Fatal(err)
			}
			if err := bot.resumeApprovalCards(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	var cardID int64
	if err := testPool.QueryRow(ctx, `UPDATE imbot_cards SET created_at = now() - interval '8 days'
		WHERE kind = 'approval' AND ref_id = $1 RETURNING id`, rejectID).Scan(&cardID); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncCard(ctx, cardID); err != nil {
		t.Fatal(err)
	}
	var final bool
	if err := testPool.QueryRow(ctx, `SELECT final FROM imbot_cards WHERE id = $1`, cardID).Scan(&final); err != nil || !final {
		t.Fatalf("managed card still tracked after seven days: %v: %v", final, err)
	}
	bot.handleMessage(ctx, inMessage{Platform: Feishu, UserID: "ou_managed-approver", Text: fmt.Sprintf("reject #%d incorrect target", rejectID)})
	if req, err := approvals.Request(ctx, rejectID); err != nil || req.Status != actions.StatusRejected || !strings.Contains(req.DecisionNote, "incorrect target") {
		t.Fatalf("rejection from IM: %+v: %v", req, err)
	}
}
func (r *fixedPlatform) updateCard(_ context.Context, _, _ string, c card) error {
	if r.fixed {
		return errNotUpdatable
	}
	r.updates = append(r.updates, c)
	return nil
}

type approvalCardRequest struct {
	Approvals
	status string
}

func (r *approvalCardRequest) Request(_ context.Context, id int64) (actions.Request, error) {
	return actions.Request{ID: id, Status: r.status}, nil
}

func TestFixedApprovalCardOnlySendsTerminalReplacement(t *testing.T) {
	conn := &fixedPlatform{fixed: true}
	approval := &approvalCardRequest{}
	bot := botWith(t, DingTalk, conn, Deps{Approvals: approval})
	ctx := t.Context()
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO imbot_cards (kind, ref_id, platform, chat_id, message_ref, state)
		VALUES ('approval', 1, 'dingtalk', 'chat', 'text:original', 'pending') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	assertState := func(wantState string, wantFinal bool, wantSends int) {
		t.Helper()
		var state string
		var final bool
		if err := testPool.QueryRow(ctx, `SELECT state, final FROM imbot_cards WHERE id = $1`, id).Scan(&state, &final); err != nil {
			t.Fatal(err)
		}
		if state != wantState || final != wantFinal || len(conn.cards) != wantSends {
			t.Fatalf("state=%q final=%v sent=%d, want %q, %v, %d", state, final, len(conn.cards), wantState, wantFinal, wantSends)
		}
	}
	for _, status := range []string{actions.StatusApproved, actions.StatusRunning, actions.StatusFailed} {
		approval.status = status
		if err := bot.syncCard(ctx, id); err != nil {
			t.Fatal(err)
		}
		if status != actions.StatusFailed {
			assertState(status, false, 0)
		}
	}
	// Syncing an already finalized result must not send it a second time.
	if err := bot.syncCard(ctx, id); err != nil {
		t.Fatal(err)
	}
	assertState(actions.StatusFailed, true, 1)
	if c := conn.cards[0]; len(c.Buttons) != 0 || !strings.HasPrefix(c.Footer, "执行失败") {
		t.Fatalf("replacement card: %+v", c)
	}
	if _, err := testPool.Exec(ctx, `UPDATE imbot_cards SET created_at = now() - interval '8 days',
		final = false, state = 'running' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncCard(ctx, id); err != nil {
		t.Fatal(err)
	}
	assertState(actions.StatusRunning, true, 1)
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
			VALUES ('bot', 'imbot', 'imbot://dingtalk/chat-1', '') RETURNING id)
			INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, status, title, message)
			SELECT id, 'created', $1, $2, 'sent', '磁盘告警', jsonb_build_object('incident', jsonb_build_object('title', '磁盘告警',
				'activity', jsonb_build_object('id', $2::bigint))) FROM c RETURNING id`, incidentID, cycleID).Scan(&deliveryID)
	}
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := bot.Deliver(ctx, deliveryID, "incident-card", DingTalk, "chat-1", incidentID, "", ""); err != nil {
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
	if len(conn.keys) != 1 || conn.keys[0] != "incident-card" || ref != "message-1" || cardCycle != cycleID || !final {
		t.Fatalf("%d messages sent, tracking %q of cycle %d (want %d), final %v", len(conn.keys), ref, cardCycle, cycleID, final)
	}
}

func TestQuarantineRestored(t *testing.T) {
	db := testdb.New("imbot_restore")
	defer db.Close()
	pool := db.Pool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	approvals := actions.New(pool, jobs.New(pool, log), oneDevice{}, noIncidents{}, log)
	bot := New(pool, nil, Deps{Users: auth.NewService(pool), Approvals: approvals}, log)
	conn := &fixedPlatform{}
	bot.running[Feishu] = &running{cfg: config{Platform: Feishu, Enabled: true}, conn: conn}
	if _, err := pool.Exec(ctx, `WITH approver AS (
			INSERT INTO users (username, password_hash, role) VALUES ('approver', 'x', 'operator') RETURNING id
		)
		INSERT INTO imbot_bindings (platform, im_user_id, user_id) SELECT 'feishu', 'ou_restore', id FROM approver;
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
		SELECT 'diag.collect', '[]', 'low', 3, 'test', 'manual', 'requester', state, now() + interval '1 hour'
		FROM (VALUES ('pending'), ('pending'), ('pending'), ('unknown')) r(state);
		INSERT INTO imbot_cards (kind, ref_id, platform, im_user_id, message_ref, state, final, tried_at) VALUES
			('approval', 1, 'feishu', 'ou_restore', 'pending:old', 'pending', false, now() - interval '2 hours'),
			('approval', 3, 'feishu', 'ou_restore', 'live', 'pending', false, now() - interval '2 hours'),
			('approval', 4, 'feishu', 'ou_restore', 'ended', 'approved', true, now() - interval '2 hours')`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, want := range []int64{2, 0} {
			if n, err := QuarantineRestored(ctx, tx); err != nil || n != want {
				return fmt.Errorf("retired %d cards, want %d, err %v", n, want, err)
			}
		}
		_, err := store.RecordRestoreBoundary(ctx, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	bot.cleanup(ctx)
	if err := bot.resumeApprovalCards(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncOnce(ctx); err != nil || len(conn.cards) != 0 || len(conn.updates) != 0 {
		t.Fatalf("snapshot sent %d cards and %d updates, err %v", len(conn.cards), len(conn.updates), err)
	}
	if _, err := pool.Exec(ctx, `UPDATE action_requests SET status = 'rejected' WHERE id = 3;
		UPDATE imbot_cards SET tried_at = now() - interval '1 minute';
		INSERT INTO action_requests (action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
		VALUES ('diag.collect', '[]', 'low', 3, 'new', 'manual', 'requester', 'pending', now() + interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	if err := bot.syncOnce(ctx); err != nil || len(conn.cards) != 1 || len(conn.updates) != 1 ||
		len(conn.cards[0].Buttons) != 2 || conn.cards[0].Buttons[0].Token != "approval:5:approve" {
		t.Fatalf("post-restore cards %+v, updates %+v, err %v", conn.cards, conn.updates, err)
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
