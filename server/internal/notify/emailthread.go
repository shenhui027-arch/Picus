package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertpolicy"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

const emailRecipientLockKey = `hashtextextended('notify.email:' || lower($1::text), 0)`

// Digests reserve a slot when queued. Ordinary mail reserves one before SMTP.
// A retry reuses its own slot ($2); the scheduler has no delivery id and passes 0.
const emailRecipientUsage = `SELECT count(*) FROM notify_deliveries
	WHERE lower(recipient) = lower($1::text) AND event NOT IN ('test', 'workflow')
	AND ((status = 'sent' AND sent_at > statement_timestamp() - interval '1 hour')
		OR (status IN ('pending', 'retrying') AND
			(event = 'digest' OR (id <> $2 AND email_reserved_until > statement_timestamp()))))`

const markEmailPending = `UPDATE notify_email_threads SET pending_since = COALESCE(pending_since, now())
	WHERE channel_id = $1 AND thread_key = $2 AND recipient = ANY($3::text[])`

func (s *Service) markTriggered(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	if change.Incident.Suppressed {
		return nil
	}
	channels, err := s.destinations(ctx, tx, change.Incident.Labels, 0, "updated")
	if err != nil {
		return err
	}
	if change.Escalated && len(channels) > 0 {
		if err := s.enqueueEscalation(ctx, tx, change, channels); err != nil {
			return err
		}
	}
	key := fmt.Sprintf("cycle:%d", change.Cycle.ID)
	for _, ch := range channels {
		if ch.Kind != kindEmail {
			continue
		}
		c, err := s.openCredentials(ch.Sealed)
		if err != nil || c.Email == nil {
			continue
		}
		if _, err := tx.Exec(ctx, markEmailPending, ch.ID, key, c.Email.Recipients); err != nil {
			return fmt.Errorf("标记待发送的邮件更新：%w", err)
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
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			// A delayed update inherits the original thread's authorization, even if
			// someone removes and re-adds the mailbox before the window opens.
			rows, err := tx.Query(ctx, `SELECT t.channel_id, t.recipient, t.thread_key, t.subject,
					t.incident_id, t.cycle_id, cycle.id IS NOT NULL, t.target_revision
				FROM notify_email_threads t
				LEFT JOIN incident_alert_cycles cycle ON cycle.id = t.cycle_id
				WHERE t.pending_since IS NOT NULL
				AND (t.last_sent_at IS NULL OR t.last_sent_at <= now() - make_interval(secs => $1))
				ORDER BY t.channel_id, t.recipient, t.thread_key FOR UPDATE OF t SKIP LOCKED`,
				s.cfg.Notifications.Email.UpdateWindow.Seconds())
			if err != nil {
				return fmt.Errorf("查找待发送的邮件更新：%w", err)
			}
			due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
				ChannelID                     int64
				Recipient, ThreadKey, Subject string
				IncidentID, CycleID           int64
				CycleExists                   bool
				TargetRevision                int64
			}])
			if err != nil {
				return fmt.Errorf("读取待发送的邮件更新：%w", err)
			}
			intervals, now := alertpolicy.ActiveIntervals(), time.Now()
			for _, thread := range due {
				var msg Message
				var policy string
				if thread.CycleExists {
					// Thread locks are already held. Skip a busy cycle to avoid waiting for
					// a trigger that holds the cycle lock and needs one of those threads.
					var status string
					var queued bool
					err := tx.QueryRow(ctx, `SELECT c.status, EXISTS (
						SELECT 1 FROM notify_deliveries d WHERE d.channel_id = $2
						AND d.recipient = $3 AND d.thread_key = $4 AND d.event = 'updated'
						AND d.status IN ('pending', 'retrying'))
						FROM incident_alert_cycles c WHERE c.id = $1 FOR NO KEY UPDATE OF c SKIP LOCKED`,
						thread.CycleID, thread.ChannelID, thread.Recipient, thread.ThreadKey).Scan(&status, &queued)
					if errors.Is(err, pgx.ErrNoRows) {
						continue
					}
					if err != nil {
						return fmt.Errorf("读取邮件更新的告警周期：%w", err)
					}
					if status != "resolved" {
						inc, err := incidents.CardIncident(ctx, tx, thread.IncidentID, thread.CycleID)
						if err != nil {
							return err
						}
						if !inc.Suppressed {
							targets, err := s.destinations(ctx, tx, inc.Labels, 0, "updated")
							if err != nil {
								return err
							}
							index := slices.IndexFunc(targets, func(ch destination) bool { return ch.ID == thread.ChannelID })
							if index >= 0 {
								hit := targets[index].Hit
								if queued {
									continue
								}
								if muted, _ := intervals.Mutes(hit, now); muted {
									continue
								}
								msg = buildMessage(incidents.Change{Kind: incidents.ChangeCycleTriggered, Incident: inc, Cycle: inc.Activity}, s.loc, s.cfg.Server.PublicURL)
								msg.Event, msg.Title, policy = "updated", thread.Subject, hit.Name
							}
						}
					}
				}
				if msg.Event != "" {
					snapshot, err := json.Marshal(msg)
					if err != nil {
						return err
					}
					var id int64
					err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries
						(channel_id, event, incident_id, title, message, recipient, thread_key, cycle_id, policy, target_revision)
						VALUES ($1, 'updated', $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
						thread.ChannelID, thread.IncidentID, msg.Title, snapshot, thread.Recipient, thread.ThreadKey, thread.CycleID, policy, thread.TargetRevision).Scan(&id)
					if err != nil {
						return fmt.Errorf("记录邮件更新投递：%w", err)
					}
					if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
						return fmt.Errorf("将通知投递 %d 入队：%w", id, err)
					}
				}
				if _, err := tx.Exec(ctx, `UPDATE notify_email_threads SET pending_since = NULL
					WHERE channel_id = $1 AND recipient = $2 AND thread_key = $3`, thread.ChannelID, thread.Recipient, thread.ThreadKey); err != nil {
					return fmt.Errorf("清除邮件更新的待发标记：%w", err)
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
			if err := tx.QueryRow(ctx, emailRecipientUsage, recipient, int64(0)).Scan(&used); err != nil {
				return fmt.Errorf("count emails to digest recipient: %w", err)
			}
			slots := max(0, s.cfg.Notifications.Email.PerRecipientHourly-used)
			// Skip suppressed reminders even if the recipient still has no digest slots.
			rows, err := tx.Query(ctx, `WITH skipped AS (
				UPDATE notify_deliveries SET status = 'skipped', error = '', error_info = NULL
				WHERE lower(recipient) = $1 AND status = 'held' AND event = 'updated'
				  AND incident_id IN (`+incidents.SuppressedIncidentIDsSQL+`)
				RETURNING id
			), held AS (
				SELECT d.* FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id AND c.enabled
				WHERE lower(d.recipient) = $1 AND d.status = 'held'
				  AND d.id NOT IN (SELECT id FROM skipped)
				ORDER BY d.id FOR UPDATE OF d
			)
			SELECT d.channel_id, d.target_revision, (array_agg(d.recipient ORDER BY d.id))[1], array_agg(d.id ORDER BY d.id),
					jsonb_agg(jsonb_build_object('event', d.event, 'title', d.title, 'link', d.message->>'link',
						'incident', jsonb_build_object('status', COALESCE(d.message #>> '{incident,activity,status}',
							d.message #>> '{incident,status}', ''),
							'activity', CASE WHEN d.event = 'resolved'
								THEN jsonb_build_object('id', d.cycle_id, 'status', 'resolved',
									'manual_resolve_while_firing', d.message #>> '{incident,activity,manual_resolve_while_firing}' = 'true') END)) ORDER BY d.id)
				FROM held d
				GROUP BY d.channel_id, d.target_revision ORDER BY min(d.id) LIMIT $2`, recipient, slots)
			if err != nil {
				return fmt.Errorf("read held email deliveries: %w", err)
			}
			groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
				ChannelID      int64
				TargetRevision int64
				Recipient      string
				IDs            []int64
				Items          []Message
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
				err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message, recipient, target_revision)
					VALUES ($1, 'digest', $2, $3, $4, $5) RETURNING id`, group.ChannelID, msg.Title, snapshot, group.Recipient, group.TargetRevision).Scan(&id)
				if err != nil {
					return fmt.Errorf("record email digest: %w", err)
				}
				// Keep the source-to-digest link private to the stored recovery.
				if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'digested',
					message = CASE WHEN event = 'resolved' THEN message || jsonb_build_object('digest_id', $2::bigint) ELSE message END
					WHERE id = ANY($1::bigint[]) AND status = 'held'`, group.IDs, id); err != nil {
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

// The source rows were locked when the digest was assembled. After stopping
// held recoveries, this fresh snapshot also sees a concurrent flush's commit.
func retractDigestRecovery(ctx context.Context, tx pgx.Tx, cycleID int64) error {
	// Older senders copied the title and link but neither ID. Require a
	// one-to-one match between a source and an untagged entry, including
	// already sent digests in the count. IDs only rule out impossible pairs.
	rows, err := tx.Query(ctx, `WITH sources AS (
		SELECT id, channel_id, lower(recipient) AS recipient, title, COALESCE(message->>'link', '') AS link,
			(message->>'digest_id')::bigint AS digest_id
		FROM notify_deliveries WHERE cycle_id = $1 AND event = 'resolved' AND status = 'digested'
	), affected AS (
		SELECT DISTINCT digest_id AS id, NULL::jsonb AS legacy FROM sources WHERE digest_id IS NOT NULL
		UNION ALL
		SELECT d.id, jsonb_agg(jsonb_build_object('title', s.title, 'link', s.link))
		FROM sources s CROSS JOIN LATERAL (
			SELECT min(m.id) AS id
			FROM notify_deliveries m CROSS JOIN LATERAL jsonb_array_elements(m.message->'digest') item
			WHERE m.channel_id = s.channel_id AND m.id > s.id AND m.event = 'digest'
				AND lower(m.recipient) = s.recipient AND item->>'event' = 'resolved'
				AND COALESCE(item #>> '{incident,activity,id}', '0') = '0'
				AND item->>'title' = s.title AND COALESCE(item->>'link', '') = s.link
			HAVING count(*) = 1
		) d
		WHERE s.digest_id IS NULL AND NOT EXISTS (
			SELECT 1 FROM notify_deliveries other
			WHERE other.channel_id = s.channel_id AND other.id < d.id AND other.id <> s.id
				AND other.event = 'resolved' AND other.status = 'digested' AND other.message->>'digest_id' IS NULL
				AND lower(other.recipient) = s.recipient AND other.title = s.title
				AND COALESCE(other.message->>'link', '') = s.link
		)
		GROUP BY d.id
	)
	SELECT d.id, d.message, a.legacy FROM affected a JOIN notify_deliveries d ON d.id = a.id
		WHERE d.event = 'digest' AND d.retry_blocked_reason = ''
		AND (d.status IN ('pending','retrying','failed') OR
			(d.status = 'skipped' AND d.error_info->>'code' = 'notify.delivery_unknown'))
		ORDER BY d.id FOR UPDATE OF d`, cycleID)
	if err != nil {
		return err
	}
	digests, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID     int64
		Msg    Message
		Legacy []Message
	}])
	if err != nil {
		return err
	}
	for _, d := range digests {
		msg := d.Msg
		msg.Digest = slices.DeleteFunc(msg.Digest, func(item Message) bool {
			if item.Event != "resolved" {
				return false
			}
			if item.Incident != nil && item.Incident.Activity != nil && item.Incident.Activity.ID != 0 {
				return item.Incident.Activity.ID == cycleID
			}
			return slices.ContainsFunc(d.Legacy, func(source Message) bool {
				return source.Title == item.Title && source.Link == item.Link
			})
		})
		if len(msg.Digest) == len(d.Msg.Digest) {
			continue
		}
		if len(msg.Digest) == 0 {
			if err := stopDeliveries(ctx, tx, []int64{d.ID}, "recovery_retracted", "system"); err != nil {
				return err
			}
			continue
		}
		// Keep the existing job, backoff, claim and attempt history. A sender
		// already past hand-off has its own snapshot and can record its receipt.
		msg.Title = fmt.Sprintf("%d 条告警通知已合并", len(msg.Digest))
		if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET message = $2, title = $3 WHERE id = $1`,
			d.ID, msg, msg.Title); err != nil {
			return err
		}
	}
	return nil
}
