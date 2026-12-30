package imbot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/notify"
	"picus/internal/redact"
	"picus/internal/store"
)

const reservationLease = time.Minute

// QuarantineRestored cancels stale card work, never the underlying approvals.
// Keep genuine, still-pending cards live for decisions made after the restore.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	// Rollback targets before unified managed approvals only have action_requests.
	var unified bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.approval_requests') IS NOT NULL`).Scan(&unified); err != nil {
		return 0, err
	}
	requests := "action_requests"
	if unified {
		requests = "approval_requests"
	}
	// Preserve the reservation key, but retire its pending prefix: an older
	// binary takes over an expired reservation regardless of its final flag.
	tag, err := tx.Exec(ctx, `UPDATE imbot_cards c SET final = true, state = 'restore_cancelled',
		message_ref = CASE WHEN message_ref LIKE 'pending:%' THEN 'restored:' || message_ref ELSE message_ref END
		WHERE (kind = 'approval' AND (message_ref LIKE 'pending:%' OR (
			(NOT final OR state IN ('approved', 'running')) AND NOT EXISTS (
				SELECT 1 FROM `+requests+` r WHERE r.id = c.ref_id AND r.status = 'pending'
					AND (r.expires_at IS NULL OR r.expires_at > now())))))
		OR (kind = 'incident' AND NOT final AND EXISTS (
			SELECT 1 FROM incident_alert_cycles a WHERE a.id = c.cycle_id AND a.status = 'resolved'))`)
	return tag.RowsAffected(), err
}

func (m *Module) incidentCard(inc incidents.Incident, lang string) (c card, state string, final bool) {
	c.Title = plain("[" + inc.Severity + "] " + inc.Title)
	c.Tone = map[string]string{"P1": "red", "P2": "orange", "P3": "yellow", "P4": "blue"}[inc.Severity]
	if c.Tone == "" {
		c.Tone = "blue"
	}
	cycle := inc.Activity
	status := cycle.Status
	if status == "resolved" && inc.ClosedAt != nil && cycle.ResolvedAt.Equal(*inc.ClosedAt) {
		status = "closed"
	}
	switch status {
	case "resolving":
		c.Tone = "orange"
	case "resolved":
		c.Tone = "green"
	case "closed":
		c.Tone = "grey"
	}
	statusText := cardValue(lang, "card.incident.status.", status)
	if status == "resolved" && cycle.ManualResolveWhileFiring {
		statusText += " · " + text(lang, "card.incident.manual_resolved_firing")
	}
	c.Fields = []field{{text(lang, "card.incident.status"), statusText}}
	if inc.Service != "" {
		c.Fields = append(c.Fields, field{text(lang, "card.incident.service"), plain(inc.Service)})
	}
	c.Fields = append(c.Fields,
		field{text(lang, "card.incident.started"), m.formatTime(cycle.OpenedAt)},
		field{text(lang, "card.incident.triggers"), text(lang, "card.incident.trigger_summary", cycle.TriggerCount, m.formatTime(cycle.LastTriggeredAt))})
	if inc.Assignee != "" {
		name := inc.AssigneeName
		if name == "" {
			name = inc.Assignee
		}
		c.Fields = append(c.Fields, field{text(lang, "card.incident.assignee"), plain(name)})
	}
	c.Text = cut(plain(inc.Description), 300)
	if link := incidents.SafeLink(inc.RunbookURL); link != "" {
		link, _ = redact.String(link)
		c.RunbookLink, c.RunbookLabel = link, text(lang, "card.incident.runbook")
	}
	if m.deps.PublicURL != "" {
		c.Link = fmt.Sprintf("%s/incidents/%d", m.deps.PublicURL, inc.ID)
	}
	c.LinkTo = text(lang, "card.incident.view")
	var reportID int64
	if fault := inc.RelatedFault; fault != nil {
		reportID = fault.ReportID
		c.RelatedFault = text(lang, "card.incident.related_fault", plain(fault.Title))
		if m.deps.PublicURL != "" {
			c.AnalysisLink = fmt.Sprintf("%s/incidents/%d?report=%d#investigation", m.deps.PublicURL, fault.ReportIncidentID, reportID)
			c.AnalysisLabel = text(lang, "card.incident.view_analysis")
		}
	}
	final = cycle.Status == "resolved"
	if !final {
		token := fmt.Sprintf("incident:%d:", inc.ID)
		resolve := button{Label: text(lang, "card.incident.btn_resolve"), Token: token + "resolve"}
		switch inc.Status {
		case incidents.StatusFiring:
			c.Buttons = []button{{Label: text(lang, "card.incident.btn_acknowledge"), Token: token + "acknowledge", Style: "primary"}}
		case incidents.StatusAcknowledged:
			resolve.Style = "primary"
		}
		if inc.Status == incidents.StatusFiring || inc.Status == incidents.StatusAcknowledged {
			if inc.FiringCount == 0 {
				c.Buttons = append(c.Buttons, resolve)
			} else {
				c.Text = strings.TrimSpace(text(lang, "conflict.alerts_still_firing") + "\n\n" + c.Text)
			}
		}
	}
	state = fmt.Sprintf("%s|%s|%s|%d|%d|%t", inc.Status, inc.Assignee, status, cycle.TriggerCount, reportID, inc.FiringCount > 0)
	return c, state, final
}

func (m *Module) approvalCard(req actions.Request, lang string) (c card, state string, final bool) {
	c.Title = text(lang, "card.approval.title", req.ID)
	c.Tone = "grey"
	switch req.Status {
	case actions.StatusPending:
		c.Tone = "orange"
	case actions.StatusApproved, actions.StatusRunning:
		c.Tone = "blue"
	case actions.StatusSucceeded:
		c.Tone = "green"
	case actions.StatusRejected, actions.StatusFailed:
		c.Tone = "red"
	case actions.StatusUnknown:
		c.Tone = "yellow"
	}
	keys := make([]string, 0, len(req.Params))
	for key := range req.Params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	params := make([]string, 0, len(keys))
	for _, key := range keys {
		params = append(params, plain(key)+" = "+plain(req.Params[key]))
	}
	parameters := "—"
	if len(params) > 0 {
		parameters = strings.Join(params, "\n")
	}
	device := req.DeviceName
	if device == "" {
		device = fmt.Sprintf("#%d", req.DeviceID)
	}
	source := cardValue(lang, "card.approval.source.", req.Source)
	if req.OriginKind != "" {
		source += " · " + cardValue(lang, "card.approval.origin.", req.OriginKind)
		if req.OriginID != nil {
			source += fmt.Sprintf(" #%d", *req.OriginID)
		}
	}
	requester := req.RequestedByName
	if requester == "" {
		requester = req.RequestedBy
	}
	reason := plain(req.Reason)
	if req.Source == actions.SourceManaged {
		parameters = "SHA-256 = " + plain(req.Params["sha256"])
		reason = cardValue(lang, "card.approval.managed.trigger.", req.Params["trigger"])
	}
	c.Fields = []field{
		{text(lang, "card.approval.action"), cardValue(lang, "card.approval.action.", req.Action)},
		{text(lang, "card.approval.device"), plain(device)},
		{text(lang, "card.approval.params"), parameters},
		{text(lang, "card.approval.reason"), reason},
		{text(lang, "card.approval.source"), plain(source)},
		{text(lang, "card.approval.requested_by"), plain(requester)},
		{text(lang, "card.approval.risk"), cardValue(lang, "card.approval.risk.", req.Risk)},
	}
	if req.Status == actions.StatusPending {
		if !req.ExpiresAt.IsZero() {
			c.Fields = append(c.Fields, field{text(lang, "card.approval.expires"), m.formatTime(req.ExpiresAt)})
		}
		token := fmt.Sprintf("approval:%d:", req.ID)
		c.Buttons = []button{
			{Label: text(lang, "card.approval.btn_approve"), Token: token + "approve", Style: "primary"},
			{Label: text(lang, "card.approval.btn_reject"), Token: token + "reject", Style: "danger"},
		}
	} else {
		c.Footer = cardValue(lang, "card.approval.status.", req.Status)
		if req.DecidedBy != "" {
			name := req.DecidedByName
			if name == "" {
				name = req.DecidedBy
			}
			c.Footer += " · " + text(lang, "card.approval.decided_by", plain(name), plain(req.DecisionNote))
		}
	}
	if m.deps.PublicURL != "" {
		c.Link = fmt.Sprintf("%s/approvals?id=%d", m.deps.PublicURL, req.ID)
	}
	c.LinkTo = text(lang, "card.approval.view")
	switch req.Status {
	case actions.StatusSucceeded, actions.StatusFailed, actions.StatusUnknown,
		actions.StatusRejected, actions.StatusExpired, actions.StatusCancelled:
		final = true
	}
	return c, req.Status, final
}

type trackedCard struct {
	ID                         int64
	Kind                       string
	RefID                      int64
	CycleID                    *int64
	Platform, ChatID, IMUserID string
	MessageRef, Aux, State     string
	Final                      bool
	CreatedAt                  time.Time
}

func insertCard(ctx context.Context, db rowQuerier, item trackedCard) error {
	var id int64
	return db.QueryRow(ctx, `INSERT INTO imbot_cards
		(kind, ref_id, platform, chat_id, im_user_id, message_ref, aux, state, final, cycle_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		item.Kind, item.RefID, item.Platform, item.ChatID, item.IMUserID, item.MessageRef, item.Aux, item.State, item.Final, item.CycleID).Scan(&id)
}

func (m *Module) sendCard(ctx context.Context, conn connector, to target, c card, key string) (string, string, error) {
	if key == "" {
		var err error
		key, err = connUUID()
		if err != nil {
			return "", "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ref, aux, err := conn.sendCard(ctx, to, c, key)
	if err == nil && ref == "" {
		err = failure(reasonProtocol, "")
	}
	return ref, aux, err
}

func (m *Module) updateCard(ctx context.Context, conn connector, ref, aux string, c card) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return conn.updateCard(ctx, ref, aux, c)
}

func deliveryError(err error) error {
	if err == nil {
		return nil
	}
	result := &notify.DeliveryFailure{Code: "notify.delivery_failed", Unconfirmed: true}
	var platformErr *platformError
	if errors.As(err, &platformErr) && platformErr != nil {
		result.Code = "notify.delivery_im_failed"
		result.Params = map[string]any{"reason": platformErr.Code}
		if platformErr.Detail != "" {
			result.Params["detail"] = platformErr.Detail
		}
		result.Unconfirmed = platformErr.Code == reasonUnreachable || platformErr.Code == reasonProtocol
	}
	var stage sendStageError
	if errors.As(err, &stage) {
		result.Unconfirmed = stage.partial
	}
	return result
}

// Deliver implements notify.Bot. Each incident delivery is tied to the cycle that queued it.
func (m *Module) Deliver(ctx context.Context, deliveryID int64, deliveryKey, platform, chat string, incidentID int64, title, body string) error {
	conn, cfg, enabled := m.connectorOf(platform)
	if !enabled {
		return &notify.DeliveryFailure{Code: "notify.delivery_im_disabled"}
	}
	var c card
	var state string
	var final bool
	var cycleID int64
	if incidentID != 0 {
		var initialTitle string
		err := m.pool.QueryRow(ctx, `SELECT (message #>> '{incident,activity,id}')::bigint,
			message #>> '{incident,title}' FROM notify_deliveries WHERE id = $1`, deliveryID).Scan(&cycleID, &initialTitle)
		if err != nil {
			m.logUnexpected("read IM delivery cycle", err)
			return &notify.DeliveryFailure{Code: "notify.delivery_im_incident_unavailable"}
		}
		inc, err := incidents.CardIncident(ctx, m.pool, incidentID, cycleID)
		if err != nil {
			m.logUnexpected("read IM notification incident", err)
			return &notify.DeliveryFailure{Code: "notify.delivery_im_incident_unavailable"}
		}
		inc.Title = initialTitle
		c, state, final = m.incidentCard(inc, cfg.Language)
	}
	removed := 0
	send := func(bindingID int64) error {
		// Wait for other card sends before checking this recipient's grant.
		if incidentID != 0 {
			m.cardsMu.Lock()
			defer m.cardsMu.Unlock()
		}
		to := target{Chat: chat}
		if chat == "@bound" {
			var err error
			to, err = m.deliveryBinding(ctx, deliveryID, bindingID, platform)
			if errors.Is(err, pgx.ErrNoRows) {
				removed++
				return nil
			}
			if err != nil {
				m.logUnexpected("check IM notification recipient", err)
				return &notify.DeliveryFailure{Code: "notify.delivery_im_bindings_unavailable"}
			}
		}
		// Each personal binding needs a separate key. It must survive a
		// process restart without exposing the user's upstream identifier.
		key := deliveryKey
		if bindingID != 0 {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", deliveryKey, bindingID)))
			key = fmt.Sprintf("%x", sum[:16])
		}
		if incidentID != 0 {
			return deliveryError(m.deliverIncidentLocked(ctx, conn, platform, to, incidentID, cycleID, c, state, final, key))
		}
		if chat == "@bound" && m.textSentTo(deliveryID, to.User, false) {
			return nil
		}
		err := m.sendDeliveryText(ctx, platform, to, plain(title)+"\n\n"+plain(body), key)
		if err == nil && chat == "@bound" {
			m.textSentTo(deliveryID, to.User, true)
		}
		return deliveryError(err)
	}
	if chat != "@bound" {
		return send(0)
	}

	// Each binding has its own ID, even if the same IM identity binds again.
	// A missing snapshot is never permission to broadcast to today's users.
	var ids []int64
	err := m.pool.QueryRow(ctx, `SELECT bound_binding_ids FROM notify_deliveries WHERE id = $1`, deliveryID).Scan(&ids)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		m.logUnexpected("load IM notification recipients", err)
		return &notify.DeliveryFailure{Code: "notify.delivery_im_bindings_unavailable"}
	}
	var lastErr error
	var failures int
	for index, id := range ids {
		if err := send(id); err != nil {
			failures++
			if lastErr == nil || notify.IsUnconfirmed(err) {
				lastErr = err
			}
			if ctx.Err() != nil {
				if index+1 > failures+removed {
					return &notify.DeliveryFailure{Code: "notify.delivery_unknown"}
				}
				return lastErr
			}
		}
	}
	if failures > 0 && len(ids) > failures+removed {
		// A partial fan-out may repeat already accepted messages after a restart.
		return &notify.DeliveryFailure{Code: "notify.delivery_unknown"}
	}
	if lastErr == nil && incidentID == 0 {
		m.mu.Lock()
		delete(m.textSent, deliveryID)
		m.mu.Unlock()
	}
	if removed == len(ids) {
		return &notify.DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "recipient_removed"}}
	}
	if removed != 0 {
		m.log.Info("skipped revoked IM recipients", "delivery_id", deliveryID, "removed", removed)
	}
	return lastErr
}

func (m *Module) BoundRecipientEnabled(platform string) bool {
	_, _, enabled := m.connectorOf(platform)
	return enabled
}

// DeliverToBoundUser takes a single IM identity already verified by the delivery worker.
func (m *Module) DeliverToBoundUser(ctx context.Context, deliveryID int64, platform, imUserID, title, body string) error {
	msg := body
	if title != "" {
		msg = title + "\n\n" + body
	}
	return deliveryError(m.sendDeliveryText(ctx, platform, target{User: imUserID}, msg, fmt.Sprintf("picus-page-%d", deliveryID)))
}

func (m *Module) sendDeliveryText(ctx context.Context, platform string, to target, msg, key string) error {
	conn, _, enabled := m.connectorOf(platform)
	if !enabled {
		return failure(reasonIncomplete, "")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if keyed, ok := conn.(interface {
		sendTextOnce(context.Context, target, string, string) error
	}); ok {
		return keyed.sendTextOnce(ctx, to, plain(msg), key)
	}
	return conn.sendText(ctx, to, plain(msg))
}

// textSentTo reports whether the plain text of a delivery already reached key; with mark, it
// records that it has.
func (m *Module) textSentTo(deliveryID int64, key string, mark bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mark {
		if m.textSent == nil {
			m.textSent = map[int64]map[string]bool{}
		}
		if m.textSent[deliveryID] == nil {
			m.textSent[deliveryID] = map[string]bool{}
		}
		m.textSent[deliveryID][key] = true
	}
	return m.textSent[deliveryID][key]
}

func (m *Module) deliverIncidentLocked(ctx context.Context, conn connector, platform string, to target, id, cycleID int64, c card, state string, final bool, key string) error {
	var sent bool
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM imbot_cards
		WHERE cycle_id = $1 AND platform = $2 AND chat_id = $3 AND im_user_id = $4)`,
		cycleID, platform, to.Chat, to.User).Scan(&sent)
	if err != nil {
		m.logUnexpected("find existing incident cycle card", err)
		return sendStageError{error: errors.New("读取 IM 卡片失败")}
	}
	if sent {
		return nil
	}
	ref, aux, err := m.sendCard(ctx, conn, to, c, key)
	if err != nil {
		return err
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
	defer cancel()
	item := trackedCard{Kind: "incident", RefID: id, CycleID: &cycleID, Platform: platform, ChatID: to.Chat,
		IMUserID: to.User, MessageRef: ref, Aux: aux, State: state, Final: final}
	if err := insertCard(recordCtx, m.pool, item); err != nil {
		m.logUnexpected("record incident cycle card delivery", err)
		return errors.New("记录 IM 卡片失败")
	}
	return nil
}

func (m *Module) syncLoop() {
	every := m.syncEvery
	if every <= 0 {
		every = syncInterval
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	cleanup := time.NewTicker(10 * time.Minute)
	defer cleanup.Stop()
	restored := false
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			if !restored {
				err := m.resumeApprovalCards(ctx)
				restored = err == nil
				if err != nil && m.ctx.Err() == nil {
					m.logUnexpected("resume approval cards", err)
				}
			}
			err := m.syncOnce(ctx)
			cancel()
			if err != nil && m.ctx.Err() == nil {
				m.logUnexpected("synchronize IM cards", err)
			}
		case <-cleanup.C:
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			m.cleanup(ctx)
			cancel()
		}
	}
}

// Earlier versions finalized approval cards before execution ended. Clear the stored state so
// the next sync refreshes the card even if the request is still in the same state.
func (m *Module) resumeApprovalCards(ctx context.Context) error {
	_, err := m.pool.Exec(ctx, `UPDATE imbot_cards SET final = false, state = ''
		WHERE kind = 'approval' AND final AND state IN ($1, $2)
		AND created_at > now() - interval '7 days'
		AND EXISTS (SELECT 1 FROM imbot_bindings b WHERE b.platform = imbot_cards.platform
			AND b.im_user_id = imbot_cards.im_user_id AND b.created_at <= imbot_cards.created_at)`,
		actions.StatusApproved, actions.StatusRunning)
	return err
}

func (m *Module) cleanup(ctx context.Context) {
	for _, query := range []string{
		`DELETE FROM imbot_events WHERE seen_at < now() - interval '24 hours'`,
		`DELETE FROM imbot_bind_codes WHERE expires_at <= now()`,
		`DELETE FROM imbot_cards WHERE message_ref LIKE 'pending:%' AND tried_at < now() - interval '1 hour'`,
	} {
		if _, err := m.pool.Exec(ctx, query); err != nil {
			m.logUnexpected("clean expired IM records", err)
		}
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, until := range m.cooldowns {
		if !until.After(now) {
			delete(m.cooldowns, key)
		}
	}
}

func (m *Module) syncOnce(ctx context.Context) error {
	lastErr := m.pushApprovals(ctx)
	if err := m.syncCards(ctx); err != nil {
		lastErr = err
	}
	return lastErr
}

func (m *Module) pushApprovals(ctx context.Context) error {
	requests, err := m.deps.Approvals.Pending(ctx)
	if err != nil || len(requests) == 0 {
		return err
	}
	// A snapshot may predate both the platform's receipt and our reservation.
	// Never create another card for it, even if a new user binds after restore.
	restoredAt, err := store.LastRestore(ctx, m.pool)
	if err != nil {
		return err
	}
	bindings, err := m.validBindings(ctx, "")
	if err != nil {
		return err
	}
	var lastErr error
	for _, req := range requests {
		if actions.ConsoleOnly(req) || (restoredAt != nil && !req.CreatedAt.After(*restoredAt)) {
			continue
		}
		for _, b := range bindings {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !m.deps.Approvals.MayDecide(req, b.user) || !req.AwaitingDecision(time.Now()) {
				continue
			}
			if err := m.pushApproval(ctx, req, b); err != nil {
				lastErr = err
			}
		}
	}
	return lastErr
}

func (m *Module) pushApproval(ctx context.Context, req actions.Request, b boundUser) error {
	cooldownKey := fmt.Sprintf("%d:%s:%s", req.ID, b.Platform, b.IMUserID)
	m.mu.Lock()
	until := m.cooldowns[cooldownKey]
	if !until.After(time.Now()) {
		delete(m.cooldowns, cooldownKey)
	}
	m.mu.Unlock()
	if until.After(time.Now()) {
		return nil
	}
	conn, cfg, enabled := m.connectorOf(b.Platform)
	if !enabled {
		return nil
	}
	m.cardsMu.Lock()
	defer m.cardsMu.Unlock()
	uuid, err := connUUID()
	if err != nil {
		return err
	}
	placeholder := "pending:" + uuid
	var id int64
	err = m.pool.QueryRow(ctx, `INSERT INTO imbot_cards (kind, ref_id, platform, im_user_id, message_ref, state)
		VALUES ('approval', $1, $2, $3, $4, 'pending')
		ON CONFLICT (ref_id, platform, im_user_id) WHERE kind = 'approval' DO UPDATE SET tried_at = now()
		WHERE imbot_cards.message_ref LIKE 'pending:%' AND imbot_cards.tried_at < now() - make_interval(secs => $5)
		RETURNING id, message_ref`,
		req.ID, b.Platform, b.IMUserID, placeholder, reservationLease.Seconds()).Scan(&id, &placeholder)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	c, state, final := m.approvalCard(req, cfg.Language)
	key := strings.TrimPrefix(placeholder, "pending:")
	ref, aux, err := m.sendCard(ctx, conn, target{User: b.IMUserID}, c, key)
	// The platform call may exhaust ctx; still finish recording or removing its reservation.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
	defer cancel()
	if err == nil {
		// Keep the key on a recording failure so takeover retries the same delivery.
		_, err = m.pool.Exec(recordCtx, `UPDATE imbot_cards SET message_ref = $2, aux = $3, state = $4,
			final = final OR $5, tried_at = now() WHERE id = $1 AND message_ref = $6`, id, ref, aux, state, final, placeholder)
	} else {
		m.logPlatform("push approval card", b.Platform, err)
		if code, _ := reasonOf(err); code != reasonUnreachable {
			if _, cleanupErr := m.pool.Exec(recordCtx, `DELETE FROM imbot_cards WHERE id = $1 AND message_ref = $2`, id, placeholder); cleanupErr != nil {
				m.logUnexpected("remove failed approval card reservation", cleanupErr)
			}
		}
	}
	if err != nil {
		m.mu.Lock()
		m.cooldowns[cooldownKey] = time.Now().Add(time.Minute)
		m.mu.Unlock()
	}
	return err
}

func (m *Module) syncCards(ctx context.Context) error {
	active := []string{}
	for _, platform := range platforms {
		if _, _, enabled := m.connectorOf(platform); enabled {
			active = append(active, platform)
		}
	}
	if len(active) == 0 {
		return nil
	}
	// Filter disabled platforms before the limit, or their old cards could starve active ones.
	rows, err := m.pool.Query(ctx, `SELECT id FROM imbot_cards WHERE NOT final
		AND message_ref NOT LIKE 'pending:%' AND platform = ANY($1::text[]) AND tried_at < now() - interval '4 seconds'
		AND (kind <> 'incident' OR (platform <> $2 AND message_ref NOT LIKE 'text:%'))
		ORDER BY tried_at, id LIMIT 200`, active, WeCom)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	var lastErr error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := m.syncCard(ctx, id); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

func (m *Module) syncCard(ctx context.Context, id int64) error {
	m.cardsMu.Lock()
	defer m.cardsMu.Unlock()
	var item trackedCard
	var targets []string
	err := m.pool.QueryRow(ctx, `SELECT id, kind, ref_id, platform, chat_id, im_user_id, message_ref, aux, state, final, created_at, cycle_id,
		`+incidentCardTargets+`
		FROM imbot_cards card WHERE id = $1 AND NOT final AND message_ref NOT LIKE 'pending:%'`, id).
		Scan(&item.ID, &item.Kind, &item.RefID, &item.Platform, &item.ChatID, &item.IMUserID,
			&item.MessageRef, &item.Aux, &item.State, &item.Final, &item.CreatedAt, &item.CycleID, &targets)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.Kind == "incident" && !matchesIMTarget(item.Platform, item.ChatID, targets...) {
		m.log.Info("stopped updating revoked IM incident card", "card_id", item.ID)
		return m.recordCardState(ctx, item.ID, item.State, true)
	}
	conn, cfg, enabled := m.connectorOf(item.Platform)
	if !enabled {
		return nil
	}
	// A card sent to one person follows that person's account: one who must change the password, is
	// disabled or no longer bound gets no more of it. The card is closed rather than skipped, so it
	// does not stay at the head of the sync queue.
	var recipient auth.User
	if item.Kind == "approval" && item.ChatID == "" && item.IMUserID != "" {
		_, user, bound, err := m.bindingOf(ctx, item.Platform, item.IMUserID)
		if err != nil && !errors.Is(err, errPasswordChangeRequired) {
			return err
		}
		if err != nil || !bound {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		recipient = user
	}
	var c card
	var state string
	var final bool
	switch item.Kind {
	case "incident":
		if item.CycleID == nil {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		inc, err := incidents.CardIncident(ctx, m.pool, item.RefID, *item.CycleID)
		if errors.Is(err, incidents.ErrNotFound) {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		if err != nil {
			return m.cardAttemptFailed(ctx, item.ID, err)
		}
		c, state, final = m.incidentCard(inc, cfg.Language)
	case "approval":
		if !item.CreatedAt.After(time.Now().Add(-7 * 24 * time.Hour)) {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		req, err := m.deps.Approvals.Request(ctx, item.RefID)
		if errors.Is(err, actions.ErrNotFound) {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		if err != nil {
			return m.cardAttemptFailed(ctx, item.ID, err)
		}
		if actions.ConsoleOnly(req) || (req.Source == actions.SourceManaged && !req.CanDecideRole(recipient)) {
			return m.recordCardState(ctx, item.ID, item.State, true)
		}
		c, state, final = m.approvalCard(req, cfg.Language)
	default:
		return m.recordCardState(ctx, item.ID, item.State, true)
	}
	if state != item.State {
		if err := m.updateCard(ctx, conn, item.MessageRef, item.Aux, c); err != nil {
			if errors.Is(err, errNotUpdatable) {
				if item.Kind == "incident" {
					return m.recordCardState(ctx, item.ID, item.State, true)
				}
				if !final {
					return m.recordCardState(ctx, item.ID, state, false)
				}
				ref, aux, err := m.sendCard(ctx, conn, target{Chat: item.ChatID, User: item.IMUserID}, c, "")
				if err != nil {
					return m.cardAttemptFailed(ctx, item.ID, err)
				}
				_, err = m.pool.Exec(ctx, `UPDATE imbot_cards SET message_ref = $2, aux = $3, state = $4,
					final = $5, tried_at = now() WHERE id = $1 AND NOT final`, item.ID, ref, aux, state, final)
				return err
			}
			m.logPlatform("synchronize IM card", item.Platform, err)
			// A platform rejection is final; transient failures are retried.
			if code, _ := reasonOf(err); code == reasonRejected {
				return m.recordCardState(ctx, item.ID, item.State, true)
			}
			_, err := m.pool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() WHERE id = $1 AND NOT final`, item.ID)
			return err
		}
	}
	return m.recordCardState(ctx, item.ID, state, final)
}

func (m *Module) recordCardState(ctx context.Context, id int64, state string, final bool) error {
	_, err := m.pool.Exec(ctx, `UPDATE imbot_cards SET state = $2, final = $3, tried_at = now() WHERE id = $1 AND NOT final`, id, state, final)
	return err
}

func (m *Module) cardAttemptFailed(ctx context.Context, id int64, cause error) error {
	if _, err := m.pool.Exec(ctx, `UPDATE imbot_cards SET tried_at = now() WHERE id = $1 AND NOT final`, id); err != nil {
		return err
	}
	return cause
}
