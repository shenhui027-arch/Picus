package imbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	serverconfig "picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/notify"
)

type textPlatform struct {
	fixedPlatform
	send func(target) error
}

func (p *textPlatform) sendText(_ context.Context, to target, _ string) error {
	return p.send(to)
}

func (p *textPlatform) sendTextOnce(ctx context.Context, to target, text, key string) error {
	p.keys = append(p.keys, key)
	return p.sendText(ctx, to, text)
}

func TestPageDeliveryKeepsPlatformResult(t *testing.T) {
	var recipients []string
	conn := &textPlatform{send: func(to target) error {
		recipients = append(recipients, to.User)
		if to.User == "unavailable" {
			return failure(reasonUnreachable, "")
		}
		return nil
	}}
	bot := New(nil, nil, Deps{}, nil)
	bot.running[Feishu] = &running{cfg: config{Platform: Feishu, Enabled: true}, conn: conn}
	if err := bot.DeliverToBoundUser(t.Context(), 1, Feishu, "subscriber", "title", "body"); err != nil {
		t.Fatalf("successful personal delivery reported as failed: %v", err)
	}
	err := bot.DeliverToBoundUser(t.Context(), 2, Feishu, "unavailable", "title", "body")
	var failed *notify.DeliveryFailure
	if !errors.As(err, &failed) || failed.Code != "notify.delivery_im_failed" || failed.Params["reason"] != reasonUnreachable {
		t.Fatalf("platform failure lost: %v", err)
	}
	if !slices.Equal(recipients, []string{"subscriber", "unavailable"}) {
		t.Fatalf("page recipients %v", recipients)
	}
}

func TestIMDeliveryDistinguishesTokenFailureFromLostReceipt(t *testing.T) {
	const token = `{"code":0,"tenant_access_token":"test","expire":3600}`
	for _, tc := range []struct {
		name, tokenResponse, messageResponse, reason string
		sends                                        int32
		unknown                                      bool
	}{
		{"token disconnected", "", "", reasonUnreachable, 0, false},
		{"token malformed", "{}", "", reasonProtocol, 0, false},
		{"message disconnected", token, "", reasonUnreachable, 1, true},
		{"message malformed", token, "{}", reasonProtocol, 1, true},
		{"message rejected", token, `{"code":400,"msg":"rejected"}`, reasonRejected, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sends atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				var response string
				switch r.URL.Path {
				case "/open-apis/auth/v3/tenant_access_token/internal":
					response = tc.tokenResponse
				case "/open-apis/im/v1/messages":
					sends.Add(1)
					response = tc.messageResponse
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if response == "" {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				_, _ = io.WriteString(w, response)
			}))
			defer server.Close()
			cfg := config{Platform: Feishu, Enabled: true, AppID: "test", settings: settings{BaseURL: server.URL}, credentials: credentials{AppSecret: "test"}}
			bot := New(nil, nil, Deps{}, nil)
			bot.running[Feishu] = &running{cfg: cfg, conn: newConnector(cfg, server.Client())}
			err := bot.DeliverToBoundUser(t.Context(), 1, Feishu, "subscriber", "title", "body")
			var failed *notify.DeliveryFailure
			if !errors.As(err, &failed) || failed.Params["reason"] != tc.reason || sends.Load() != tc.sends || notify.IsUnconfirmed(err) != tc.unknown {
				t.Fatalf("sends %d, error %v, unknown %v", sends.Load(), err, notify.IsUnconfirmed(err))
			}
		})
	}
}

func TestPartialWeComDeliveryRemainsUnconfirmed(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_, _ = io.WriteString(w, `{"errcode":0,"access_token":"test","expires_in":3600}`)
		case "/cgi-bin/message/send":
			if sends.Add(1) == 1 {
				_, _ = io.WriteString(w, `{"errcode":0}`)
				return
			}
			_, _ = io.WriteString(w, `{"errcode":400,"errmsg":"rejected"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cfg := config{Platform: WeCom, Enabled: true, AppID: "test", settings: settings{BaseURL: server.URL, AgentID: "1"}, credentials: credentials{AppSecret: "test"}}
	bot := New(nil, nil, Deps{}, nil)
	bot.running[WeCom] = &running{cfg: cfg, conn: newConnector(cfg, server.Client())}
	err := bot.DeliverToBoundUser(t.Context(), 1, WeCom, "subscriber", "", strings.Repeat("x", 2050))
	if sends.Load() != 2 || !notify.IsUnconfirmed(err) {
		t.Fatalf("partial delivery: sends %d, error %v", sends.Load(), err)
	}
}

func TestBoundDeliveryKeepsOriginalRecipients(t *testing.T) {
	ctx := t.Context()
	conn := &textPlatform{}
	bot := botWith(t, Feishu, conn, Deps{Users: auth.NewService(testPool)})
	exec := func(query string) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH accounts AS (
		INSERT INTO users (username, password_hash, role, must_change_password)
		SELECT name, 'x', 'operator', name = 'bound-reset'
		FROM unnest(ARRAY['bound-a','bound-b','bound-c','bound-d','bound-reset']) AS name
		RETURNING id, username)
		INSERT INTO imbot_bindings (platform, im_user_id, user_id)
		SELECT 'feishu', username, id FROM accounts ORDER BY username`)
	var channelID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO notify_channels (name, kind, target_hint, credentials)
		VALUES ('bound-delivery', 'imbot', 'imbot://feishu/%40bound', '') RETURNING id`).Scan(&channelID); err != nil {
		t.Fatal(err)
	}
	service := notify.New(testPool, nil, nil, jobs.New(testPool, bot.log), serverconfig.Config{}, bot.log)
	var ids []int64
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		var err error
		ids, err = service.SendTo(ctx, tx, notify.Outgoing{ChannelID: channelID, Actor: "system", Title: "snapshot"})
		return err
	}); err != nil || len(ids) != 1 {
		t.Fatalf("queued %v: %v", ids, err)
	}
	// Becoming eligible after enqueue must not add a recipient.
	exec(`UPDATE users SET must_change_password = false WHERE username = 'bound-reset'`)
	var recipients []string
	conn.send = func(to target) error {
		recipients = append(recipients, to.User)
		if to.User == "bound-a" {
			// Revoke a later recipient while this fan-out is still in progress.
			exec(`DELETE FROM imbot_bindings WHERE im_user_id = 'bound-d'`)
			return nil
		}
		return failure(reasonUnreachable, "")
	}
	send := func(id int64) error {
		return bot.Deliver(ctx, id, "bound-test", Feishu, "@bound", 0, "snapshot", "body")
	}
	if err := send(ids[0]); err == nil || !slices.Equal(recipients, []string{"bound-a", "bound-b", "bound-c"}) {
		t.Fatalf("first attempts %v: %v", recipients, err)
	}
	exec(`DELETE FROM imbot_bindings WHERE im_user_id = 'bound-b';
		INSERT INTO users (username, password_hash, role) VALUES ('bound-new', 'x', 'operator');
		INSERT INTO imbot_bindings (platform, im_user_id, user_id)
		SELECT 'feishu', username, id FROM users WHERE username IN ('bound-b','bound-new')`)
	recipients = nil
	conn.send = func(to target) error {
		recipients = append(recipients, to.User)
		return nil
	}
	if err := send(ids[0]); err != nil || !slices.Equal(recipients, []string{"bound-c"}) {
		t.Fatalf("retry recipients %v: %v", recipients, err)
	}
	if len(conn.keys) != 4 || conn.keys[0] == "" || conn.keys[0] == conn.keys[1] || conn.keys[1] == conn.keys[2] ||
		conn.keys[0] == conn.keys[2] || conn.keys[2] != conn.keys[3] {
		t.Fatalf("expected separate stable keys per binding: %v", conn.keys)
	}
	exec(`UPDATE users SET disabled = true WHERE username = 'bound-a';
		UPDATE users SET must_change_password = true WHERE username = 'bound-c'`)
	var legacy int64
	if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message)
		VALUES ($1, 'test', 'legacy', '{}') RETURNING id`, channelID).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{ids[0], legacy, 0} {
		err := send(id)
		var failed *notify.DeliveryFailure
		if !errors.As(err, &failed) || failed.Code != "notify.delivery_abandoned" || failed.Params["reason"] != "recipient_removed" {
			t.Fatalf("delivery %d with no original recipients: %v", id, err)
		}
	}
	if !slices.Equal(recipients, []string{"bound-c"}) {
		t.Fatalf("sent without a currently authorized binding: %v", recipients)
	}
}

type acceptedIncidentAction struct{}

func (acceptedIncidentAction) Act(context.Context, int64, string, auth.User) error { return nil }

func TestBoundIncidentCardRequiresOriginalGrant(t *testing.T) {
	ctx := t.Context()
	conn := &fixedPlatform{}
	bot := botWith(t, Feishu, conn, Deps{Users: auth.NewService(testPool), Incidents: acceptedIncidentAction{}})
	if _, err := testPool.Exec(ctx, `WITH accounts AS (
		INSERT INTO users (username, password_hash, role) VALUES ('card-a','x','operator'), ('card-b','x','operator')
		RETURNING id, username)
		INSERT INTO imbot_bindings (platform, im_user_id, user_id)
		SELECT 'feishu', username, id FROM accounts ORDER BY username`); err != nil {
		t.Fatal(err)
	}
	var deliveryID, incidentID, channelID int64
	err := testPool.QueryRow(ctx, `WITH incident AS (
			INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
			VALUES ('bound-card', 'Disk', 'P2', 'firing', now(), now()) RETURNING id),
		cycle AS (INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
			SELECT id, 'firing', now(), now() FROM incident RETURNING id, incident_id),
		channel AS (INSERT INTO notify_channels (name, kind, target_hint, credentials)
			VALUES ('bound-card', 'imbot', 'imbot://feishu/@bound', '') RETURNING id)
		INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, bound_binding_ids, status)
		SELECT channel.id, 'created', cycle.incident_id, cycle.id, 'Disk',
			jsonb_build_object('incident', jsonb_build_object('title', 'Disk', 'activity', jsonb_build_object('id', cycle.id))),
			ARRAY(SELECT id FROM imbot_bindings ORDER BY id), 'sent' FROM channel, cycle
		RETURNING id, incident_id, channel_id`).Scan(&deliveryID, &incidentID, &channelID)
	if err != nil {
		t.Fatal(err)
	}
	// A second channel muted for this cycle cannot take over a revoked grant.
	if _, err := testPool.Exec(ctx, `WITH muted AS (
			INSERT INTO notify_channels (name, kind, target_hint, credentials)
			VALUES ('bound-card-muted', 'imbot', 'imbot://feishu/@bound', '') RETURNING id)
		INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, bound_binding_ids, status)
		SELECT muted.id, d.event, d.incident_id, d.cycle_id, d.title, d.message, d.bound_binding_ids, 'muted'
		FROM notify_deliveries d, muted WHERE d.id = $1`, deliveryID); err != nil {
		t.Fatal(err)
	}
	if err := bot.Deliver(ctx, deliveryID, "bound-card", Feishu, "@bound", incidentID, "", ""); err != nil || len(conn.cards) != 2 {
		t.Fatalf("sent %d cards: %v", len(conn.cards), err)
	}
	if conn.keys[0] == "" || conn.keys[0] == conn.keys[1] {
		t.Fatalf("personal cards shared a key: %v", conn.keys)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM imbot_bindings WHERE im_user_id = 'card-a';
		INSERT INTO imbot_bindings (platform, im_user_id, user_id) SELECT 'feishu', username, id FROM users WHERE username = 'card-a';
		UPDATE incidents SET status = 'acknowledged' WHERE group_key = 'bound-card'`); err != nil {
		t.Fatal(err)
	}
	sync := func(user string, wantFinal bool, wantUpdates int) {
		t.Helper()
		var id int64
		if err := testPool.QueryRow(ctx, `SELECT id FROM imbot_cards WHERE im_user_id = $1`, user).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err := bot.syncCard(ctx, id); err != nil {
			t.Fatal(err)
		}
		var final bool
		if err := testPool.QueryRow(ctx, `SELECT final FROM imbot_cards WHERE id = $1`, id).Scan(&final); err != nil || final != wantFinal || len(conn.updates) != wantUpdates {
			t.Fatalf("%s: final %v, updates %d: %v", user, final, len(conn.updates), err)
		}
	}
	sync("card-a", true, 0)
	sync("card-b", false, 1)
	press := func() actionResult {
		return bot.action(ctx, inAction{Platform: Feishu, UserID: "card-b", MessageRef: "message-2",
			Token: fmt.Sprintf("incident:%d:acknowledge", incidentID)})
	}
	if result := press(); result.Card == nil {
		t.Fatalf("authorized card callback: %+v", result)
	}
	if _, err := testPool.Exec(ctx, `UPDATE notify_channels SET target_revision = target_revision + 1 WHERE id = $1`, channelID); err != nil {
		t.Fatal(err)
	}
	if result := press(); result.Card != nil {
		t.Fatal("callback refreshed a card after revocation")
	}
	sync("card-b", true, 1)
}

func TestGroupIncidentCardRequiresOriginalGrant(t *testing.T) {
	ctx := t.Context()
	conn := &fixedPlatform{}
	bot := botWith(t, Feishu, conn, Deps{Users: auth.NewService(testPool), Incidents: acceptedIncidentAction{}})
	if _, err := testPool.Exec(ctx, `WITH account AS (
		INSERT INTO users (username, password_hash, role) VALUES ('group-operator','x','operator') RETURNING id)
		INSERT INTO imbot_bindings (platform, im_user_id, user_id) SELECT 'feishu', 'operator', id FROM account`); err != nil {
		t.Fatal(err)
	}
	var incidentID, cycleID int64
	if err := testPool.QueryRow(ctx, `WITH incident AS (
			INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
			VALUES ('group-card', 'Disk', 'P2', 'firing', now(), now()) RETURNING id)
		INSERT INTO incident_alert_cycles (incident_id, status, opened_at, last_triggered_at)
		SELECT id, 'firing', now(), now() FROM incident RETURNING incident_id, id`).Scan(&incidentID, &cycleID); err != nil {
		t.Fatal(err)
	}
	// An independent grant on another platform has the same chat ID.
	if _, err := testPool.Exec(ctx, `WITH channel AS (
			INSERT INTO notify_channels (name, kind, target_hint, credentials)
			VALUES ('group-other-platform', 'imbot', 'imbot://dingtalk/stopped', '') RETURNING id)
		INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, status)
		SELECT id, 'created', $1, $2, 'Disk', '{}', 'sent' FROM channel`, incidentID, cycleID); err != nil {
		t.Fatal(err)
	}
	groups := []struct {
		chat, path string
		revoked    bool
	}{
		{"stopped", "stopped", true},
		{"changed", "changed", true},
		{"recreated", "recreated", true},
		{"active/ops+", "active%2Fops%2B", false},
	}
	for _, group := range groups {
		var deliveryID int64
		err := testPool.QueryRow(ctx, `WITH channel AS (
				INSERT INTO notify_channels (name, kind, target_hint, credentials) VALUES ($1, 'imbot', $2, '') RETURNING id)
			INSERT INTO notify_deliveries (channel_id, event, incident_id, cycle_id, title, message, status)
			SELECT id, 'created', $3, $4, 'Disk',
				jsonb_build_object('incident', jsonb_build_object('title', 'Disk', 'activity', jsonb_build_object('id', $4::bigint))),
				'sent' FROM channel RETURNING id`, "group-"+group.chat, "imbot://feishu/"+group.path, incidentID, cycleID).Scan(&deliveryID)
		if err != nil {
			t.Fatal(err)
		}
		if err := bot.Deliver(ctx, deliveryID, "group-"+group.chat, Feishu, group.chat, incidentID, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE notify_channels SET enabled = false WHERE name = 'group-stopped';
		UPDATE notify_channels SET target_hint = 'imbot://feishu/other', target_revision = 1 WHERE name = 'group-changed';
		UPDATE notify_channels SET target_revision = 2 WHERE name = 'group-recreated'`); err != nil {
		t.Fatal(err)
	}
	for i, group := range groups {
		result := bot.action(ctx, inAction{Platform: Feishu, UserID: "operator", MessageRef: fmt.Sprintf("message-%d", i+1),
			Token: fmt.Sprintf("incident:%d:acknowledge", incidentID)})
		if (result.Card == nil) != group.revoked {
			t.Fatalf("%s callback returned card %v", group.chat, result.Card != nil)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE incidents SET status = 'acknowledged' WHERE id = $1`, incidentID); err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		var cardID int64
		if err := testPool.QueryRow(ctx, `SELECT id FROM imbot_cards WHERE chat_id = $1`, group.chat).Scan(&cardID); err != nil {
			t.Fatal(err)
		}
		before := len(conn.updates)
		if err := bot.syncCard(ctx, cardID); err != nil {
			t.Fatal(err)
		}
		var final bool
		err := testPool.QueryRow(ctx, `SELECT final FROM imbot_cards WHERE id = $1`, cardID).Scan(&final)
		if err != nil || final != group.revoked || (len(conn.updates) == before) != group.revoked {
			t.Fatalf("%s final %v updates %d: %v", group.chat, final, len(conn.updates)-before, err)
		}
	}
}
