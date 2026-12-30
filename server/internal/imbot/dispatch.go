package imbot

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
)

var (
	leadingMentions = regexp.MustCompile(`^(@\S+\s+)+`)
	rejectCommand   = regexp.MustCompile(`(?i)^(拒绝|拒絕|reject)\s*#?(\d+)(?:\s+(\S[\s\S]*))?$`)
)

func (m *Module) fresh(ctx context.Context, platform, eventID string, at time.Time) bool {
	now := time.Now()
	if eventID == "" || at.Before(now.Add(-replayWindow)) || at.After(now.Add(replayWindow)) {
		return false
	}
	tag, err := m.pool.Exec(ctx, `INSERT INTO imbot_events (platform, event_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, platform, eventID)
	if err != nil {
		m.logUnexpected("record IM event", err)
		return false
	}
	return tag.RowsAffected() == 1
}

func (m *Module) seen(ctx context.Context, platform, chatID, name string) {
	if chatID == "" {
		return
	}
	_, err := m.pool.Exec(ctx, `INSERT INTO imbot_chats (platform, chat_id, name) VALUES ($1, $2, $3)
		ON CONFLICT (platform, chat_id) DO UPDATE SET name = COALESCE(NULLIF(EXCLUDED.name, ''), imbot_chats.name), seen_at = now()`, platform, chatID, name)
	if err != nil {
		m.logUnexpected("record IM chat", err)
	}
}

func (m *Module) language(platform string) string {
	_, cfg, ok := m.connectorOf(platform)
	if !ok || cfg.Language == "" {
		return "zh-CN"
	}
	return cfg.Language
}

func (m *Module) sendText(ctx context.Context, platform string, to target, value string) error {
	conn, _, ok := m.connectorOf(platform)
	if !ok {
		return failure(reasonIncomplete, "")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return conn.sendText(ctx, to, plain(value))
}

func (m *Module) reply(ctx context.Context, platform string, to target, value string) {
	if err := m.sendText(ctx, platform, to, value); err != nil {
		m.logPlatform("send IM reply", platform, err)
	}
}

func (m *Module) message(in inMessage) {
	m.mu.Lock()
	if m.stopping {
		m.mu.Unlock()
		return
	}
	select {
	case m.inflight <- struct{}{}:
	default:
		m.mu.Unlock()
		m.log.Warn("IM message dropped: too many in flight", "platform", in.Platform)
		return
	}
	m.work.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.work.Done()
		defer func() { <-m.inflight }()
		ctx, cancel := context.WithTimeout(m.ctx, 6*time.Minute)
		defer cancel()
		m.handleMessage(ctx, in)
	}()
}

func (m *Module) handleMessage(ctx context.Context, in inMessage) {
	if in.Group {
		if !in.Mentioned {
			return
		}
		if !m.chats.allow(in.Platform + ":" + in.ChatID) {
			return
		}
		m.seen(ctx, in.Platform, in.ChatID, in.ChatName)
	}
	to := target{User: in.UserID}
	if in.Group {
		to = target{Chat: in.ChatID}
	}
	lang := m.language(in.Platform)
	in.Text = strings.TrimSpace(in.Text)
	if in.Group {
		// Some platforms leave the "@bot" that addressed us at the start of the text.
		in.Text = strings.TrimSpace(leadingMentions.ReplaceAllString(in.Text, ""))
	}
	command := strings.ToLower(in.Text)
	b, user, bound, err := m.bindingOf(ctx, in.Platform, in.UserID)
	if errors.Is(err, errPasswordChangeRequired) {
		m.reply(ctx, in.Platform, to, text(lang, "password_change_required"))
		return
	}
	if err != nil {
		m.logUnexpected("look up IM identity", err)
		m.reply(ctx, in.Platform, to, text(lang, "failed"))
		return
	}
	switch command {
	case "绑定", "綁定", "bind":
		if in.Group {
			m.reply(ctx, in.Platform, to, text(lang, "bind_private"))
			return
		}
		if bound {
			m.reply(ctx, in.Platform, to, text(lang, "already_bound", user.Username))
			return
		}
		name := in.UserName
		if name == "" {
			if conn, _, enabled := m.connectorOf(in.Platform); enabled {
				nameCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				name, err = conn.displayName(nameCtx, in.UserID)
				cancel()
				if err != nil {
					m.logUnexpected("look up IM display name", err)
					name = ""
				}
			}
		}
		if name == "" {
			name = in.UserID
		}
		code, err := m.newBindCode(ctx, in.Platform, in.UserID, plain(name))
		if err != nil {
			m.logUnexpected("create IM binding code", err)
			m.reply(ctx, in.Platform, to, text(lang, "failed"))
			return
		}
		value := text(lang, "bind_code", code, int(bindCodeTTL/time.Minute))
		if m.deps.PublicURL != "" {
			value += "\n" + text(lang, "bind_link", m.deps.PublicURL+"/settings/account?bind="+code)
		}
		m.reply(ctx, in.Platform, to, value)
		return
	}
	if !bound {
		m.reply(ctx, in.Platform, to, text(lang, "bind_guide"))
		return
	}
	switch command {
	case "帮助", "幫助", "help":
		m.reply(ctx, in.Platform, to, text(lang, "help"))
		return
	}
	if !in.Group {
		if parts := rejectCommand.FindStringSubmatch(in.Text); parts != nil {
			id, err := strconv.ParseInt(parts[2], 10, 64)
			if err != nil || id <= 0 {
				m.reply(ctx, in.Platform, to, text(lang, "refuse.not_found"))
				return
			}
			if parts[3] == "" {
				m.reply(ctx, in.Platform, to, text(lang, "reject_how", id))
				return
			}
			toast, _ := m.decide(ctx, in.Platform, b, user, id, false, parts[3])
			m.reply(ctx, in.Platform, to, toast)
			return
		}
	}
	m.ask(ctx, in, b, user, to, lang)
}

func (m *Module) action(ctx context.Context, in inAction) actionResult {
	lang := m.language(in.Platform)
	missing := actionResult{Toast: text(lang, "not_found")}
	parts := strings.Split(in.Token, ":")
	if len(parts) != 3 {
		return missing
	}
	kind, action := parts[0], parts[2]
	if kind == "incident" {
		if action != "acknowledge" && action != "resolve" {
			return missing
		}
	} else if kind == "approval" {
		if action != "approve" && action != "reject" {
			return missing
		}
	} else {
		return missing
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 {
		return missing
	}
	b, user, bound, err := m.bindingOf(ctx, in.Platform, in.UserID)
	if errors.Is(err, errPasswordChangeRequired) {
		return actionResult{Toast: text(lang, "password_change_required")}
	}
	if err != nil {
		m.logUnexpected("look up IM action identity", err)
		return actionResult{Toast: text(lang, "failed")}
	}
	if !bound {
		return actionResult{Toast: text(lang, "not_bound_action")}
	}
	if !user.Can("operator") {
		return actionResult{Toast: text(lang, "no_permission")}
	}
	ctx = auth.WithSource(ctx, "im:"+in.Platform+":"+in.UserID)
	if kind == "approval" {
		if action == "approve" {
			toast, c := m.decide(ctx, in.Platform, b, user, id, true, "")
			return actionResult{Toast: toast, Card: c}
		}
		if toast := m.approvalRefusal(ctx, id, user, lang); toast != "" {
			return actionResult{Toast: toast}
		}
		m.reply(ctx, in.Platform, target{User: in.UserID}, text(lang, "reject_how", id))
		return actionResult{}
	}
	var cardID int64
	var cycleID *int64
	var cardFinal bool
	if in.MessageRef != "" {
		var chat string
		var targets []string
		err := m.pool.QueryRow(ctx, `SELECT id, cycle_id, final, chat_id, `+incidentCardTargets+` FROM imbot_cards card
			WHERE platform = $1 AND message_ref = $2 AND kind = 'incident' AND ref_id = $3`,
			in.Platform, in.MessageRef, id).Scan(&cardID, &cycleID, &cardFinal, &chat, &targets)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			m.logUnexpected("read cycle before IM action", err)
			return actionResult{Toast: text(lang, "failed")}
		}
		cardFinal = cardFinal || !matchesIMTarget(in.Platform, chat, targets...)
	}
	if cycleID != nil {
		ctx = context.WithValue(ctx, incidents.AlertCycle{}, *cycleID)
	}
	err = m.deps.Incidents.Act(ctx, id, action, user)
	if errors.Is(err, incidents.ErrNotFound) {
		return missing
	}
	toast := text(lang, "done_acknowledged")
	if action == "resolve" {
		toast = text(lang, "done_resolved")
	}
	if err != nil {
		if code, conflict := incidents.ConflictCode(err); conflict {
			if _, known := messages["conflict."+code]; known {
				toast = text(lang, "conflict."+code)
			} else {
				toast = text(lang, "failed")
			}
		} else {
			m.logUnexpected("act on incident from IM", err)
			return actionResult{Toast: text(lang, "failed")}
		}
	}
	if cycleID == nil || cardFinal {
		return actionResult{Toast: toast}
	}
	inc, readErr := incidents.CardIncident(ctx, m.pool, id, *cycleID)
	if readErr != nil {
		m.logUnexpected("read incident after IM action", readErr)
		return actionResult{Toast: toast}
	}
	c, state, final := m.incidentCard(inc, lang)
	if err == nil {
		if err := m.recordCardState(ctx, cardID, state, final); err != nil {
			m.logUnexpected("record incident card action", err)
		}
	}
	return actionResult{Toast: toast, Card: &c}
}

func (m *Module) approvalRefusal(ctx context.Context, requestID int64, user auth.User, lang string) string {
	req, err := m.deps.Approvals.Request(ctx, requestID)
	if errors.Is(err, actions.ErrNotFound) {
		return text(lang, "refuse.not_found")
	}
	if err != nil {
		m.logUnexpected("read approval before IM decision", err)
		return text(lang, "failed")
	}
	if !req.CanDecideRole(user) {
		return text(lang, "refuse.forbidden")
	}
	if actions.ConsoleOnly(req) {
		return text(lang, "refuse.console_only")
	}
	return ""
}

func (m *Module) decide(ctx context.Context, platform string, b binding, user auth.User, requestID int64, approve bool, note string) (string, *card) {
	lang := m.language(platform)
	ctx = auth.WithSource(ctx, "im:"+platform+":"+b.IMUserID)
	if toast := m.approvalRefusal(ctx, requestID, user, lang); toast != "" {
		return toast, nil
	}
	req, err := m.deps.Approvals.Decide(ctx, requestID, user, approve, note)
	if err != nil {
		var refusal *actions.Error
		if errors.As(err, &refusal) {
			return text(lang, "refuse."+refusal.Code), nil
		}
		if errors.Is(err, actions.ErrNotFound) {
			return text(lang, "refuse.not_found"), nil
		}
		m.logUnexpected("decide approval from IM", err)
		return text(lang, "failed"), nil
	}
	c, _, _ := m.approvalCard(req, lang)
	if approve {
		return text(lang, "done_approved"), &c
	}
	return text(lang, "done_rejected"), &c
}
