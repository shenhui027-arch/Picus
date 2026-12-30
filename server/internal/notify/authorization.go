package notify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// A webhook URL (including its query) or IM address is the destination. SMTP
// hosts, sender addresses and secrets can rotate independently of recipients.
// An address removed and later re-added starts a new authorization interval.
func reviseTarget(next *credentials, before credentials, revision *int64, reset bool) bool {
	if next.Email == nil {
		if !reset {
			if before.URL == next.URL {
				return false
			}
			if platform := boundPlatform(next.URL); platform != "" && platform == boundPlatform(before.URL) {
				return false
			}
		}
		*revision++
		return true
	}
	old := map[string]int64{}
	if !reset && before.Email != nil {
		for _, address := range before.Email.Recipients {
			key := strings.ToLower(address)
			old[key] = before.RecipientSince[key]
		}
	}
	current := make(map[string]int64, len(next.Email.Recipients))
	changed := reset || len(old) != len(next.Email.Recipients)
	for _, address := range next.Email.Recipients {
		key := strings.ToLower(address)
		since, ok := old[key]
		if !ok {
			since = *revision + 1
			changed = true
		}
		current[key] = since
	}
	if changed {
		*revision++
		next.RecipientSince = current
	}
	return changed
}

// net/url decodes the console's %40bound and a literal @bound identically.
func boundPlatform(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != kindIMBot || u.Path != "/@bound" {
		return ""
	}
	return u.Host
}

func boundBindingIDs(ctx context.Context, tx pgx.Tx, channelID int64) ([]int64, error) {
	var address string
	if err := tx.QueryRow(ctx, `SELECT target_hint FROM notify_channels WHERE id = $1`, channelID).Scan(&address); err != nil {
		return nil, err
	}
	platform := boundPlatform(address)
	if platform == "" {
		return nil, nil
	}
	var ids []int64
	err := tx.QueryRow(ctx, `SELECT ARRAY(
		SELECT b.id FROM imbot_bindings b JOIN users u ON u.id = b.user_id
		WHERE b.platform = $1 AND NOT u.disabled AND NOT u.must_change_password ORDER BY b.id)`, platform).Scan(&ids)
	return ids, err
}

// UseWorkflowDeadline checks the active step on the sender's transaction.
// Bind it before starting the queue. A finished step has no active deadline.
func (s *Service) UseWorkflowDeadline(read func(context.Context, pgx.Tx, int64, int64) (*time.Time, error)) {
	s.workflowDeadline = read
}

// The channel editor, manual retry and sender take the channel lock before
// touching a delivery. A committed claim is the hand-off to external I/O.
// Never keep a database lock or a connection while waiting for the receiver.
type deliveryTarget struct {
	status, reason string
	sealed         []byte
	busy           bool
	unknown        bool
	attempts       int
	key            string
	deadline       *time.Time
}

func (s *Service) lockTarget(ctx context.Context, tx pgx.Tx, id int64) (deliveryTarget, error) {
	var target deliveryTarget
	var enabled bool
	var kind, recipient, event string
	var queued, current, runID int64
	err := tx.QueryRow(ctx, `SELECT d.status, d.retry_blocked_reason, d.claimed_at IS NOT NULL,
			c.enabled, c.kind, c.credentials, d.recipient, d.event, d.target_revision, c.target_revision, COALESCE(d.workflow_run_id, 0),
			d.status IN ('failed','skipped') AND COALESCE(d.error_info->>'code' = 'notify.delivery_unknown', false),
			d.attempts, COALESCE(d.delivery_key::text, '')
		FROM notify_channels c JOIN notify_deliveries d ON d.channel_id = c.id WHERE d.id = $1
		FOR SHARE OF c FOR UPDATE OF d`, id).
		Scan(&target.status, &target.reason, &target.busy, &enabled, &kind, &target.sealed, &recipient, &event, &queued, &current, &runID,
			&target.unknown, &target.attempts, &target.key)
	if err != nil || target.reason != "" {
		return target, err
	}
	switch {
	case !enabled:
		target.reason = "channel_disabled"
	case queued < 0 || queued > current:
		target.reason = "target_changed"
	case kind == kindEmail && event != "test":
		creds, err := s.openCredentials(target.sealed)
		if err != nil || creds.Email == nil {
			// dispatch reports a credential failure without contacting a receiver.
			break
		}
		if !slices.ContainsFunc(creds.Email.Recipients, func(to string) bool { return strings.EqualFold(to, recipient) }) ||
			queued < creds.RecipientSince[strings.ToLower(recipient)] {
			target.reason = "recipient_removed"
		}
	case queued != current:
		target.reason = "target_changed"
	}
	if event == "workflow" && runID > 0 && target.reason == "" && !target.busy && (waitingForSend(target.status) || target.status == "failed" || target.unknown) {
		if s.workflowDeadline == nil {
			return target, errors.New("workflow delivery deadline reader is unavailable")
		}
		target.deadline, err = s.workflowDeadline(ctx, tx, runID, id)
	}
	return target, err
}

type sendClaim struct {
	at         time.Time
	sealed     []byte
	key        string
	httpStatus int
}

func (s *Service) claimDelivery(ctx context.Context, tx pgx.Tx, id int64) (sendClaim, error) {
	target, err := s.lockTarget(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return sendClaim{}, nil
	}
	if err != nil {
		return sendClaim{}, err
	}
	if !waitingForSend(target.status) || target.busy {
		return sendClaim{}, nil
	}
	if target.reason != "" {
		return sendClaim{}, stopDeliveries(ctx, tx, []int64{id}, target.reason, "system")
	}
	claim := sendClaim{sealed: target.sealed}
	// Record the attempt in the same transaction as the hand-off. Never
	// overwrite an expired claim: the previous send may already have arrived.
	err = tx.QueryRow(ctx, `WITH claimed AS (
		UPDATE notify_deliveries SET claimed_at = statement_timestamp(), delivery_key = COALESCE(delivery_key, gen_random_uuid())
		WHERE id = $1 AND claimed_at IS NULL AND ($2::timestamptz IS NULL OR statement_timestamp() < $2)
		RETURNING id, attempts, claimed_at, delivery_key
	), attempt AS (
		INSERT INTO notify_delivery_attempts (delivery_id, number, started_at)
		SELECT id, attempts + 1, claimed_at FROM claimed
	)
	SELECT claimed_at, delivery_key::text FROM claimed`, id, target.deadline).Scan(&claim.at, &claim.key)
	if errors.Is(err, pgx.ErrNoRows) {
		return sendClaim{}, stopDeliveries(ctx, tx, []int64{id}, "step_timeout", "system")
	}
	return claim, err
}

// Cancel only unsent work. Preserve an earlier failure verbatim and freeze
// further attempts. A worker already past the hand-off can still report the
// actual result with its original claim, even if cancellation committed first.
const stopDeliverySQL = `UPDATE notify_deliveries SET
	retry_blocked_reason = $1,
	status = CASE WHEN status = 'skipped' OR claimed_at IS NOT NULL OR ($1 = 'recovery_retracted' AND status <> 'failed') THEN 'skipped' ELSE 'failed' END,
	error = CASE WHEN status IN ('failed','skipped') THEN error WHEN claimed_at IS NOT NULL THEN $4 ELSE $2 END,
	error_info = CASE WHEN status = 'failed' THEN error_info WHEN claimed_at IS NOT NULL OR status = 'skipped' THEN $5::jsonb ELSE $3::jsonb END
	WHERE (status IN ('pending','retrying','held','muted','failed') OR
		(status = 'skipped' AND error_info->>'code' = 'notify.delivery_unknown')) AND retry_blocked_reason = '' AND `

func stopArgs(reason string) []any {
	params := map[string]any{"reason": reason}
	stopped := &DeliveryFailure{Code: "notify.delivery_abandoned", Params: params}
	unknown := &DeliveryFailure{Code: "notify.delivery_unknown", Params: params}
	return []any{reason, stopped.Error(), stopped, unknown.Error(), unknown}
}

func revokeChannel(ctx context.Context, tx pgx.Tx, id int64, reason string, retained []string) error {
	// The channel update audit and all revocations commit together. A test
	// addresses the entire list and cannot be replayed against a changed list.
	var keep []string
	for _, to := range retained {
		keep = append(keep, strings.ToLower(to))
	}
	_, err := tx.Exec(ctx, stopDeliverySQL+`channel_id = $6
		AND ($7::text[] IS NULL OR event = 'test' OR NOT lower(recipient) = ANY($7::text[]))`,
		append(stopArgs(reason), id, keep)...)
	return err
}

// StopWorkflowDeliveriesOf locks only the deliveries, in the same order as
// Abandon. In-flight claims keep their token and can still record the receipt.
func StopWorkflowDeliveriesOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `SELECT d.id FROM notify_deliveries d JOIN workflow_runs r ON r.id=d.workflow_run_id
		JOIN users u ON u.id=r.on_behalf_of_id WHERE u.username=$1 AND d.event='workflow'
		AND d.retry_blocked_reason='' AND (d.status IN ('pending','retrying','held','muted','failed') OR
			(d.status='skipped' AND d.error_info->>'code'='notify.delivery_unknown'))
		ORDER BY d.id FOR UPDATE OF d`, username)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(ids) == 0 {
		return err
	}
	return stopDeliveries(ctx, tx, ids, "user_revoked", actor)
}

func stopDeliveries(ctx context.Context, tx pgx.Tx, ids []int64, reason, actor string) error {
	rows, err := tx.Query(ctx, stopDeliverySQL+`id = ANY($6::bigint[]) RETURNING id`, append(stopArgs(reason), ids)...)
	if err != nil {
		return fmt.Errorf("abandon deliveries: %w", err)
	}
	blocked, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(blocked) == 0 {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, actor, "notify.delivery.abandon", "notify_deliveries",
		map[string]any{"delivery_ids": blocked, "reason": reason})
}

// Abandon returns a snapshot taken under the same locks as workflow cancellation.
// A run also owns manual retries on branches whose wait state has already ended.
// Passing runID == 0 limits a timeout to the IDs of the expired step.
func (s *Service) Abandon(ctx context.Context, tx pgx.Tx, runID int64, ids []int64, reason string) ([]DeliveryState, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM notify_deliveries WHERE event = 'workflow'
		AND (workflow_run_id = NULLIF($1::bigint, 0) OR
			(id = ANY($2::bigint[]) AND ($1 = 0 OR workflow_run_id IS NULL)))
		ORDER BY id FOR UPDATE`, runID, ids)
	if err != nil {
		return nil, fmt.Errorf("lock workflow deliveries: %w", err)
	}
	owned, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if len(owned) == 0 {
		return []DeliveryState{}, nil
	}
	if err := stopDeliveries(ctx, tx, owned, reason, "system"); err != nil {
		return nil, err
	}
	return deliveryStates(ctx, tx, owned)
}
