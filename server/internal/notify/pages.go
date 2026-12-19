package notify

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

const pagePublished = "page_published"

// Use the same scope and starting point when queuing and just before sending.
const eligiblePageSubscription = `((sub.page_id = p.id AND sub.start_version < $2) OR
	(sub.workflow_id = p.workflow_id AND sub.publish_step = p.publish_step AND $2 = 1 AND sub.start_page_id < p.id))`

func (s *Service) UsePageReader(read func(context.Context, pgx.Tx, int64, int, int64) (title, path string, err error)) {
	s.pageReader = read
}

type pageRecipient struct {
	channel, binding int64
	platform, person string
}

// PageTarget chooses an enabled channel for a verified personal binding, or verifies the
// stored pair when both IDs are supplied. Raw chat and email destinations have no account binding.
func (s *Service) PageTarget(ctx context.Context, tx pgx.Tx, user, channel, binding int64) (int64, int64, error) {
	to, err := s.pageRecipient(ctx, tx, user, channel, binding)
	return to.channel, to.binding, err
}

func (s *Service) pageRecipient(ctx context.Context, tx pgx.Tx, user, channel, binding int64) (pageRecipient, error) {
	if s.bot == nil {
		return pageRecipient{}, nil
	}
	rows, err := tx.Query(ctx, `SELECT c.id, b.id, b.platform, b.im_user_id, c.credentials
		FROM imbot_bindings b JOIN notify_channels c ON c.target_hint = 'imbot://' || b.platform || '/@bound'
		WHERE b.user_id = $1 AND c.kind = 'imbot' AND c.enabled
		AND ($2::bigint = 0 OR c.id = $2) AND ($3::bigint = 0 OR b.id = $3)
		ORDER BY b.id, c.id`, user, channel, binding)
	if err != nil {
		return pageRecipient{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var to pageRecipient
		var sealed []byte
		if err := rows.Scan(&to.channel, &to.binding, &to.platform, &to.person, &sealed); err != nil {
			return pageRecipient{}, err
		}
		if to.person == "" || !s.bot.BoundRecipientEnabled(to.platform) {
			continue
		}
		if c, err := s.openCredentials(sealed); err == nil && c.URL == "imbot://"+to.platform+"/@bound" {
			return to, nil
		}
	}
	return pageRecipient{}, rows.Err()
}

// QueuePagePublication records only delivery identities. The title is resolved for that
// subscriber at send time and never stored in the shared delivery history.
func (s *Service) QueuePagePublication(ctx context.Context, tx pgx.Tx, page int64, version int) error {
	rows, err := tx.Query(ctx, `INSERT INTO notify_deliveries
		(channel_id, event, title, message, page_id, page_version, page_user_id, page_binding_id)
		SELECT c.id, 'page_published', '', '{}', p.id, $2, sub.user_id, sub.binding_id
		FROM pages p JOIN page_subscriptions sub ON `+eligiblePageSubscription+`
		JOIN notify_channels c ON c.id = sub.channel_id
		WHERE p.id = $1 AND sub.binding_id IS NOT NULL AND c.enabled
		ON CONFLICT (page_id, page_version, page_user_id) WHERE event = 'page_published' DO NOTHING
		RETURNING id`, page, version)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
			return err
		}
	}
	return nil
}

func waitingForSend(status string) bool { return status == "pending" || status == "retrying" }

func (s *Service) sendPageDelivery(ctx context.Context, id int64, last bool) error {
	var prep preparedPageDelivery
	var ready, acknowledged bool
	if err := func() error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
			defer cancel()
			_ = tx.Rollback(cleanup)
		}()
		var d pageDelivery
		var status string
		err = tx.QueryRow(ctx, `SELECT status, page_id, page_version, page_user_id, channel_id, page_binding_id
			FROM notify_deliveries WHERE id = $1 AND event = 'page_published'`, id).
			Scan(&status, &d.page, &d.version, &d.user, &d.channel, &d.binding)
		if errors.Is(err, pgx.ErrNoRows) || err != nil || !waitingForSend(status) {
			return err
		}
		ready = true
		_, acknowledged = s.pageAcks.Load(id)
		if !acknowledged {
			prep, err = s.preparePageDelivery(ctx, tx, d)
			if err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}(); err != nil || !ready {
		return err
	}

	var sendErr error
	if !acknowledged && prep.reason == "" {
		sendErr = s.bot.DeliverToBoundUser(ctx, id, prep.platform, prep.person, prep.title, prep.body)
		if sendErr == nil {
			s.pageAcks.Store(id, struct{}{})
		}
	}
	recordErr := sendErr
	if prep.reason != "" {
		recordErr = &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": prep.reason}}
		last = true
	}

	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := func() error {
		tx, err := s.pool.Begin(recordCtx)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
			defer cancel()
			_ = tx.Rollback(cleanup)
		}()
		var status string
		err = tx.QueryRow(recordCtx, `SELECT status FROM notify_deliveries WHERE id = $1 AND event = 'page_published' FOR UPDATE`, id).
			Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) || err != nil || !waitingForSend(status) {
			return err
		}
		if err := s.record(recordCtx, tx, id, recordErr, last); err != nil {
			return err
		}
		return tx.Commit(recordCtx)
	}(); err != nil {
		return err
	}
	s.pageAcks.Delete(id)
	return sendErr
}

type pageDelivery struct {
	page, user, channel, binding int64
	version                      int
}

type preparedPageDelivery struct {
	reason   string
	platform string
	person   string
	title    string
	body     string
}

func (s *Service) attemptPageDelivery(ctx context.Context, tx pgx.Tx, id int64, last bool) (sendErr, err error) {
	var d pageDelivery
	var status string
	err = tx.QueryRow(ctx, `SELECT status, page_id, page_version, page_user_id, channel_id, page_binding_id
		FROM notify_deliveries WHERE id = $1 AND event = 'page_published' FOR UPDATE`, id).
		Scan(&status, &d.page, &d.version, &d.user, &d.channel, &d.binding)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || !waitingForSend(status) {
		return nil, err
	}
	var reason string
	if _, acknowledged := s.pageAcks.Load(id); !acknowledged {
		reason, sendErr = s.deliverPage(ctx, tx, id, d)
		if reason == "" && sendErr == nil {
			s.pageAcks.Store(id, struct{}{})
		}
	}
	recordErr := sendErr
	if reason != "" {
		recordErr = &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": reason}}
		last = true
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	return sendErr, s.record(recordCtx, tx, id, recordErr, last)
}

func (s *Service) deliverPage(ctx context.Context, tx pgx.Tx, id int64, d pageDelivery) (reason string, err error) {
	prep, err := s.preparePageDelivery(ctx, tx, d)
	if err != nil || prep.reason != "" {
		return prep.reason, err
	}
	return "", s.bot.DeliverToBoundUser(ctx, id, prep.platform, prep.person, prep.title, prep.body)
}

func (s *Service) preparePageDelivery(ctx context.Context, tx pgx.Tx, d pageDelivery) (preparedPageDelivery, error) {
	var active bool
	err := tx.QueryRow(ctx, `SELECT true FROM pages p JOIN page_subscriptions sub ON `+eligiblePageSubscription+`
		WHERE p.id = $1 AND sub.user_id = $3 AND sub.channel_id = $4 AND sub.binding_id = $5`,
		d.page, d.version, d.user, d.channel, d.binding).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return preparedPageDelivery{reason: "page_subscription_unavailable"}, nil
	}
	if err != nil {
		return preparedPageDelivery{}, err
	}
	to, err := s.pageRecipient(ctx, tx, d.user, d.channel, d.binding)
	if err != nil {
		return preparedPageDelivery{}, err
	}
	if to.channel == 0 {
		return preparedPageDelivery{reason: "page_target_unavailable"}, nil
	}
	if s.pageReader == nil {
		return preparedPageDelivery{reason: "page_version_unavailable"}, nil
	}
	title, path, err := s.pageReader(ctx, tx, d.page, d.version, d.user)
	if err != nil {
		return preparedPageDelivery{}, err
	}
	if path == "" {
		return preparedPageDelivery{reason: "page_version_unavailable"}, nil
	}
	body := fmt.Sprintf("v%d\n%s%s", d.version, s.cfg.Server.PublicURL, path)
	return preparedPageDelivery{platform: to.platform, person: to.person, title: title, body: body}, nil
}
