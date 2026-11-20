package notify

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

const emailRecipientLockKey = `hashtextextended('notify.email:' || lower($1::text), 0)`

// Pending digests reserve one slot each, so a new alert cannot use a slot between the
// digest's enqueue and send. A digest itself skips this check.
const emailRecipientUsage = `SELECT count(*) FROM notify_deliveries
	WHERE lower(recipient) = lower($1::text) AND event <> 'test'
	AND ((status = 'sent' AND sent_at > statement_timestamp() - interval '1 hour')
		OR (event = 'digest' AND status IN ('pending', 'retrying')))`

func (s *Service) markTriggered(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	rows, err := tx.Query(ctx, `SELECT id, credentials FROM notify_channels WHERE enabled AND kind = $1 ORDER BY id`, kindEmail)
	if err != nil {
		return fmt.Errorf("read email channels: %w", err)
	}
	channels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID     int64
		Sealed []byte
	}])
	if err != nil {
		return fmt.Errorf("read email channels: %w", err)
	}
	key := fmt.Sprintf("cycle:%d", change.Cycle.ID)
	for _, ch := range channels {
		c, err := s.openCredentials(ch.Sealed)
		if err != nil || c.Email == nil {
			continue
		}
		_, err = tx.Exec(ctx, `UPDATE notify_email_threads SET pending_since = COALESCE(pending_since, now())
			WHERE channel_id = $1 AND thread_key = $2 AND recipient = ANY($3::text[])`, ch.ID, key, c.Email.Recipients)
		if err != nil {
			return fmt.Errorf("mark email update pending: %w", err)
		}
	}
	return nil
}

type emailFlushArgs struct{}

func (emailFlushArgs) Kind() string { return "notify_email_flush" }

type emailFlushWorker struct {
	service *Service
}

func (w *emailFlushWorker) Work(ctx context.Context, _ *jobs.Job[emailFlushArgs]) error {
	s := w.service
	if s.cfg.Notifications.Mode != config.NotifyConclusionsOnly {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT t.channel_id, t.recipient, t.thread_key, t.subject,
					t.incident_id, t.cycle_id, cycle.id IS NOT NULL
				FROM notify_email_threads t
				JOIN notify_channels c ON c.id = t.channel_id AND c.enabled
				LEFT JOIN incident_alert_cycles cycle ON cycle.id = t.cycle_id
				WHERE t.pending_since IS NOT NULL
				AND (t.last_sent_at IS NULL OR t.last_sent_at <= now() - make_interval(secs => $1))
				AND NOT EXISTS (
					SELECT 1 FROM notify_deliveries d WHERE d.channel_id = t.channel_id
					AND d.recipient = t.recipient AND d.thread_key = t.thread_key AND d.event = 'updated'
					AND d.status IN ('pending', 'retrying'))
				ORDER BY t.channel_id, t.recipient, t.thread_key FOR UPDATE OF t SKIP LOCKED`,
				s.cfg.Notifications.Email.UpdateWindow.Seconds())
			if err != nil {
				return fmt.Errorf("find due email updates: %w", err)
			}
			due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
				ChannelID                     int64
				Recipient, ThreadKey, Subject string
				IncidentID, CycleID           int64
				CycleExists                   bool
			}])
			if err != nil {
				return fmt.Errorf("read due email updates: %w", err)
			}
			for _, thread := range due {
				if thread.CycleExists {
					inc, err := incidents.CardIncident(ctx, tx, thread.IncidentID, thread.CycleID)
					if err != nil {
						return err
					}
					if inc.Activity.Status != "resolved" {
						msg := buildMessage(incidents.Change{Kind: incidents.ChangeCycleTriggered, Incident: inc, Cycle: inc.Activity}, s.loc, s.cfg.Server.PublicURL)
						msg.Event, msg.Title = "updated", thread.Subject
						snapshot, err := json.Marshal(msg)
						if err != nil {
							return err
						}
						var id int64
						err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries
							(channel_id, event, incident_id, title, message, recipient, thread_key)
							VALUES ($1, 'updated', $2, $3, $4, $5, $6) RETURNING id`,
							thread.ChannelID, thread.IncidentID, msg.Title, snapshot, thread.Recipient, thread.ThreadKey).Scan(&id)
						if err != nil {
							return fmt.Errorf("record email update: %w", err)
						}
						if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
							return err
						}
					}
				}
				if _, err := tx.Exec(ctx, `UPDATE notify_email_threads SET pending_since = NULL
					WHERE channel_id = $1 AND recipient = $2 AND thread_key = $3`, thread.ChannelID, thread.Recipient, thread.ThreadKey); err != nil {
					return fmt.Errorf("clear pending email update: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	rows, err := s.pool.Query(ctx, `SELECT DISTINCT lower(d.recipient) FROM notify_deliveries d
		JOIN notify_channels c ON c.id = d.channel_id AND c.enabled
		WHERE d.status = 'held' AND d.recipient <> '' ORDER BY 1`)
	if err != nil {
		return fmt.Errorf("find recipients with held emails: %w", err)
	}
	recipients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("read recipients with held emails: %w", err)
	}
	for _, recipient := range recipients {
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			// Skip busy recipients and try them on the next tick.
			var locked bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(`+emailRecipientLockKey+`)`, recipient).Scan(&locked); err != nil || !locked {
				return err
			}
			var used int
			if err := tx.QueryRow(ctx, emailRecipientUsage, recipient).Scan(&used); err != nil {
				return fmt.Errorf("count emails to digest recipient: %w", err)
			}
			slots := s.cfg.Notifications.Email.PerRecipientHourly - used
			if slots <= 0 {
				return nil
			}
			rows, err := tx.Query(ctx, `SELECT d.channel_id, (array_agg(d.recipient ORDER BY d.id))[1], array_agg(d.id ORDER BY d.id),
					jsonb_agg(jsonb_build_object('event', d.event, 'title', d.title, 'link', d.message->>'link',
						'incident', jsonb_build_object('status', COALESCE(d.message #>> '{incident,activity,status}',
							d.message #>> '{incident,status}', ''))) ORDER BY d.id)
				FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id AND c.enabled
				WHERE lower(d.recipient) = $1 AND d.status = 'held'
				GROUP BY d.channel_id ORDER BY min(d.id) LIMIT $2`, recipient, slots)
			if err != nil {
				return fmt.Errorf("read held email deliveries: %w", err)
			}
			groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
				ChannelID int64
				Recipient string
				IDs       []int64
				Items     []Message
			}])
			if err != nil {
				return fmt.Errorf("read held email deliveries: %w", err)
			}
			for _, group := range groups {
				msg := Message{Event: "digest", Title: fmt.Sprintf("%d 条告警通知已合并", len(group.IDs)), Digest: group.Items}
				snapshot, err := json.Marshal(msg)
				if err != nil {
					return err
				}
				var id int64
				err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message, recipient)
					VALUES ($1, 'digest', $2, $3, $4) RETURNING id`, group.ChannelID, msg.Title, snapshot, group.Recipient).Scan(&id)
				if err != nil {
					return fmt.Errorf("record email digest: %w", err)
				}
				if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'digested' WHERE id = ANY($1::bigint[])`, group.IDs); err != nil {
					return fmt.Errorf("merge held email deliveries: %w", err)
				}
				if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
