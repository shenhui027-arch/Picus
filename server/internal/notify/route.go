package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertpolicy"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/store"
)

const firingEvents = "('created', 'reopened', 'updated')"

// notifiedStatuses are the delivery states that count as "this channel was told about the alert":
// a held or digested email reached the recipient in a digest, so its recovery is sent too.
const notifiedStatuses = "('sent', 'pending', 'retrying', 'held', 'digested')"

type destination struct {
	ID                int64
	Name              string
	Kind              string
	Sealed            []byte
	TargetRevision    int64
	Hit               alertpolicy.Hit
	Policy            string
	RecoveryRecipient string
	RecoveryBindings  []int64
}

func (s *Service) destinations(ctx context.Context, tx pgx.Tx, labels map[string]string, targetChannel int64, event string) ([]destination, error) {
	var hits []alertpolicy.Hit
	if targetChannel == 0 {
		if event != "conclusion" && s.cfg.Notifications.Mode == config.NotifyConclusionsOnly {
			return nil, nil
		}
		hits = alertpolicy.Route(labels)
		if len(hits) == 0 {
			return nil, nil
		}
	}
	rows, err := tx.Query(ctx, `SELECT id, name, kind, CASE WHEN kind = $1 THEN credentials END, target_revision
		FROM notify_channels WHERE enabled AND ($2::bigint = 0 OR id = $2)
		AND ($3 <> 'conclusion' OR $4 OR kind = $1) ORDER BY id`,
		kindEmail, targetChannel, event, s.cfg.Notifications.Mode == config.NotifyConclusionsOnly)
	if err != nil {
		return nil, fmt.Errorf("读取可用通知渠道：%w", err)
	}
	channels, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (destination, error) {
		var ch destination
		err := row.Scan(&ch.ID, &ch.Name, &ch.Kind, &ch.Sealed, &ch.TargetRevision)
		return ch, err
	})
	if err != nil {
		return nil, fmt.Errorf("读取可用通知渠道：%w", err)
	}
	if targetChannel != 0 {
		return channels, nil
	}

	byName := make(map[string]destination, len(channels))
	for _, ch := range channels {
		byName[ch.Name] = ch
	}
	var selected []destination
	seen := make(map[int64]bool, len(channels))
	add := func(ch destination, hit alertpolicy.Hit) {
		if seen[ch.ID] {
			return
		}
		seen[ch.ID] = true
		ch.Hit = hit
		ch.Policy = hit.Name
		selected = append(selected, ch)
	}
	for _, hit := range hits {
		for _, name := range hit.Channels {
			if name == "*" {
				for _, ch := range channels {
					add(ch, hit)
				}
			} else if ch, ok := byName[name]; ok {
				add(ch, hit)
			}
		}
	}
	return selected, nil
}

// The trigger already holds the cycle lock. All attempts, including muted or failed
// ones, belong to their original delivery. Only newly reached channels get a first
// alert at the upgraded severity, with the same time windows and email threading.
func (s *Service) enqueueEscalation(ctx context.Context, tx pgx.Tx, change incidents.Change, channels []destination) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT channel_id FROM notify_deliveries
		WHERE cycle_id = $1 AND event IN `+firingEvents, change.Cycle.ID)
	if err != nil {
		return fmt.Errorf("读取告警周期已投递渠道：%w", err)
	}
	seen := make(map[int64]bool)
	var id int64
	if _, err := pgx.ForEachRow(rows, []any{&id}, func() error {
		seen[id] = true
		return nil
	}); err != nil {
		return fmt.Errorf("读取告警周期已投递渠道：%w", err)
	}
	var added []destination
	for _, ch := range channels {
		if !seen[ch.ID] {
			added = append(added, ch)
		}
	}
	if len(added) == 0 {
		return nil
	}
	msg := buildMessage(change, s.loc, s.cfg.Server.PublicURL)
	_, err = s.enqueueTargets(ctx, tx, &change.Incident.ID, &change.Cycle.ID, msg, added)
	return err
}

// Recover only the destinations reached in this cycle. Each email address keeps
// its own authorization revision. The current policy controls time windows.
func recoveryDestinations(ctx context.Context, tx pgx.Tx, cycleID *int64, current []destination) ([]destination, []int64, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (c.id, lower(d.recipient)) c.id, c.kind,
		c.enabled, d.policy, d.target_revision, d.recipient, d.bound_binding_ids
		FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id
		WHERE d.cycle_id = $1 AND d.event IN `+firingEvents+` AND d.status IN `+notifiedStatuses+`
		AND ((c.kind = $2 AND d.recipient <> '') OR (c.kind <> $2 AND c.target_revision = d.target_revision))
		ORDER BY c.id, lower(d.recipient), d.id DESC`, cycleID, kindEmail)
	if err != nil {
		return nil, nil, fmt.Errorf("读取本周期已通知的渠道：%w", err)
	}
	byID := make(map[int64]destination, len(current))
	for _, ch := range current {
		byID[ch.ID] = ch
	}
	var targets []destination
	var notified []int64
	var original destination
	var enabled bool
	_, err = pgx.ForEachRow(rows, []any{&original.ID, &original.Kind, &enabled, &original.Policy,
		&original.TargetRevision, &original.RecoveryRecipient, &original.RecoveryBindings}, func() error {
		if len(notified) == 0 || notified[len(notified)-1] != original.ID {
			notified = append(notified, original.ID)
		}
		if enabled {
			target := original
			if current, ok := byID[original.ID]; ok {
				target.Hit, target.Policy = current.Hit, current.Policy
			}
			targets = append(targets, target)
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("读取本周期已通知的渠道：%w", err)
	}
	return targets, notified, nil
}

type policyTickArgs struct{}

func (policyTickArgs) Kind() string { return "notify_policy_tick" }

type policyTickWorker struct {
	service *Service
}

// A tick can drain multiple batches, but each transaction holds at most this many cycle locks.
const policyTickBatchSize = 100

func (w *policyTickWorker) Work(ctx context.Context, _ *jobs.Job[policyTickArgs]) error {
	now := time.Now()
	var firstFailure error
	for _, orphaned := range []bool{false, true} {
		var after int64
		for {
			next, err := w.runBatch(ctx, now, after, orphaned)
			if err != nil {
				w.service.log.Warn("process notification policy batch", "orphaned", orphaned,
					"after_id", after, "last_claimed_id", next, "error", err)
				if firstFailure == nil {
					firstFailure = err
				}
			}
			if next == 0 {
				break
			}
			after = next
		}
	}
	return firstFailure
}

func (w *policyTickWorker) runBatch(ctx context.Context, now time.Time, after int64, orphaned bool) (int64, error) {
	s := w.service
	// Bound the time holding cycle locks independently of the job's one-minute timeout.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var next int64
	var batchSize int
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('notify.policy_tick', 0))`).Scan(&locked); err != nil || !locked {
			return err
		}
		restoredAt, err := store.LastRestore(ctx, tx)
		if err != nil {
			return err
		}
		intervals := alertpolicy.ActiveIntervals()
		full := s.cfg.Notifications.Mode != config.NotifyConclusionsOnly
		policyChanged := &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "policy_changed"}}
		mutedResolved := &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "muted_resolved"}}

		// Incident changes hold the cycle lock before their notification hook. Skip busy cycles
		// and read their deliveries only after taking the same lock in this transaction.
		query := `WITH locked_cycles AS (
			SELECT c.id, c.incident_id, c.status, c.quiet FROM incident_alert_cycles c
			WHERE c.id > $1 AND (
			   EXISTS (SELECT 1 FROM notify_deliveries d WHERE d.cycle_id = c.id AND d.status = 'muted')
			   OR ($3 AND c.status = 'firing' AND NOT c.quiet AND EXISTS (
			       SELECT 1 FROM notify_deliveries d WHERE d.cycle_id = c.id AND d.status = 'sent'
			       AND d.event IN ` + firingEvents + `)))
			ORDER BY c.id LIMIT $2 FOR NO KEY UPDATE SKIP LOCKED
		)
		SELECT i.id, i.labels, c.id, c.status, c.quiet, c.id
		FROM locked_cycles c JOIN incidents i ON i.id = c.incident_id ORDER BY c.id`
		args := []any{after, policyTickBatchSize, full}
		if orphaned {
			// A retained delivery may outlive its cycle or incident. Page these by delivery ID.
			query = `SELECT COALESCE(i.id, 0), i.labels, d.cycle_id, 'resolved', true, d.id
				FROM notify_deliveries d LEFT JOIN incidents i ON i.id = d.incident_id
				WHERE d.id > $1 AND d.status = 'muted'
				AND (i.id IS NULL OR NOT EXISTS (SELECT 1 FROM incident_alert_cycles c WHERE c.id = d.cycle_id))
				ORDER BY d.id LIMIT $2`
			args = args[:2]
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("查找需要处理的告警周期：%w", err)
		}
		cycles, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			IncidentID int64
			Labels     map[string]string
			CycleID    *int64
			Status     string
			Quiet      bool
			Cursor     int64
		}])
		if err != nil {
			return fmt.Errorf("读取需要处理的告警周期：%w", err)
		}
		batchSize = len(cycles)
		if batchSize > 0 {
			// A failed transaction rolls back the whole claim, including rows not yet processed.
			next = cycles[batchSize-1].Cursor
		}
		for _, cycle := range cycles {
			if cycle.IncidentID == 0 {
				if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'failed', error = $2, error_info = $3
					WHERE id = $1 AND status = 'muted'`, cycle.Cursor, policyChanged.Error(), policyChanged); err != nil {
					return fmt.Errorf("关闭事件已不存在的静默投递：%w", err)
				}
				continue
			}
			targets, err := s.destinations(ctx, tx, cycle.Labels, 0, "updated")
			if err != nil {
				return err
			}
			var deliveryID int64
			if orphaned {
				deliveryID = cycle.Cursor
			}
			rows, err := tx.Query(ctx, `SELECT id, channel_id, event FROM notify_deliveries
				WHERE status = 'muted' AND incident_id = $1
				AND (cycle_id = $2 OR (cycle_id IS NULL AND $2 IS NULL))
				AND ($3::bigint = 0 OR id = $3) ORDER BY id`, cycle.IncidentID, cycle.CycleID, deliveryID)
			if err != nil {
				return fmt.Errorf("查找静默投递：%w", err)
			}
			muted, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
				ID, ChannelID int64
				Event         string
			}])
			if err != nil {
				return fmt.Errorf("读取静默投递：%w", err)
			}
			var conclusionTargets, recoveryTargets []destination
			var notified []int64
			conclusionsLoaded, recoveryLoaded := false, false
			var suppressed *bool
			for _, d := range muted {
				selected := targets
				switch d.Event {
				case "conclusion":
					if !conclusionsLoaded {
						conclusionTargets, err = s.destinations(ctx, tx, cycle.Labels, 0, "conclusion")
						if err != nil {
							return err
						}
						conclusionsLoaded = true
					}
					selected = conclusionTargets
				case "resolved":
					if full && !recoveryLoaded {
						recoveryTargets, notified, err = recoveryDestinations(ctx, tx, cycle.CycleID, targets)
						if err != nil {
							return err
						}
						recoveryLoaded = true
					}
					selected = recoveryTargets
				default:
					if cycle.Quiet && cycle.Status != "resolved" {
						continue
					}
					if d.Event == "updated" && cycle.Status != "resolved" {
						if suppressed == nil {
							value, err := incidents.AlertsSuppressed(ctx, tx, cycle.IncidentID)
							if err != nil {
								return err
							}
							suppressed = &value
						}
						if *suppressed {
							if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'skipped', error = '', error_info = NULL
								WHERE id = $1 AND status = 'muted'`, d.ID); err != nil {
								return fmt.Errorf("skip suppressed reminder: %w", err)
							}
							continue
						}
					}
				}
				index := slices.IndexFunc(selected, func(ch destination) bool { return ch.ID == d.ChannelID })
				var failure *DeliveryFailure
				switch {
				case cycle.Status == "resolved" && d.Event != "resolved" && d.Event != "conclusion":
					failure = mutedResolved
				case d.Event == "resolved" && full && !slices.Contains(notified, d.ChannelID):
					failure = mutedResolved
				case index < 0:
					failure = policyChanged
				default:
					if blocked, _ := intervals.Mutes(selected[index].Hit, now); blocked {
						continue
					}
				}
				if failure != nil {
					if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'failed', error = $2, error_info = $3
						WHERE id = $1 AND status = 'muted'`, d.ID, failure.Error(), failure); err != nil {
						return fmt.Errorf("关闭静默投递：%w", err)
					}
					continue
				}
				tag, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'pending', policy = $2
					WHERE id = $1 AND status = 'muted'`, d.ID, selected[index].Policy)
				if err != nil {
					return fmt.Errorf("解除投递静默：%w", err)
				}
				if tag.RowsAffected() != 0 {
					if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: d.ID}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
						return fmt.Errorf("将通知投递 %d 入队：%w", d.ID, err)
					}
				}
			}

			if !full || cycle.Quiet || cycle.Status != "firing" || len(targets) == 0 {
				continue
			}
			// A replacement webhook never received this alert. Email reminders are
			// limited separately to the original thread of each recipient.
			rows, err = tx.Query(ctx, `SELECT d.channel_id, max(CASE WHEN d.status = 'failed' THEN d.created_at ELSE COALESCE(d.sent_at, d.created_at) END)
				FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id
				WHERE d.cycle_id = $1 AND (d.status <> 'skipped' OR d.error_info->>'code' = 'notify.delivery_unknown')
				GROUP BY d.channel_id
				HAVING bool_or(d.status = 'sent' AND d.event IN `+firingEvents+` AND (c.kind = $2 OR d.target_revision = c.target_revision))
				AND NOT bool_or(d.status IN ('pending', 'retrying', 'muted'))`, cycle.CycleID, kindEmail)
			if err != nil {
				return fmt.Errorf("查找可重复通知的渠道：%w", err)
			}
			lastSent := make(map[int64]time.Time)
			var channelID int64
			var lastAt time.Time
			if _, err := pgx.ForEachRow(rows, []any{&channelID, &lastAt}, func() error {
				lastSent[channelID] = lastAt
				return nil
			}); err != nil {
				return fmt.Errorf("读取最近的通知时间：%w", err)
			}
			var msg Message
			var snapshot []byte
			for _, ch := range targets {
				last, ok := lastSent[ch.ID]
				// Never catch up on the snapshot's overdue reminders. A still-firing
				// cycle can remind again after a full interval from the restore.
				if restoredAt != nil && last.Before(*restoredAt) {
					last = *restoredAt
				}
				if !ok || ch.Kind == kindIMBot || ch.Hit.RepeatInterval <= 0 || now.Sub(last) < ch.Hit.RepeatInterval {
					continue
				}
				if blocked, _ := intervals.Mutes(ch.Hit, now); blocked {
					continue
				}
				if msg.Incident == nil {
					inc, err := incidents.CardIncident(ctx, tx, cycle.IncidentID, *cycle.CycleID)
					if err != nil {
						return err
					}
					if inc.Suppressed {
						break
					}
					msg = buildMessage(incidents.Change{Kind: incidents.ChangeCycleTriggered, Incident: inc, Cycle: inc.Activity}, s.loc, s.cfg.Server.PublicURL)
					msg.Event = "updated"
				}
				if ch.Kind == kindEmail {
					c, err := s.openCredentials(ch.Sealed)
					if err != nil || c.Email == nil {
						continue
					}
					if _, err := tx.Exec(ctx, markEmailPending, ch.ID, fmt.Sprintf("cycle:%d", *cycle.CycleID), c.Email.Recipients); err != nil {
						return fmt.Errorf("标记待发送的邮件更新：%w", err)
					}
					continue
				}
				if snapshot == nil {
					snapshot, err = json.Marshal(msg)
					if err != nil {
						return err
					}
				}
				var id int64
				err := tx.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message, cycle_id, policy, target_revision)
					VALUES ($1, 'updated', $2, $3, $4, $5, $6, $7) RETURNING id`,
					ch.ID, cycle.IncidentID, msg.Title, snapshot, cycle.CycleID, ch.Hit.Name, ch.TargetRevision).Scan(&id)
				if err != nil {
					return fmt.Errorf("记录重复通知投递：%w", err)
				}
				if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
					return fmt.Errorf("将通知投递 %d 入队：%w", id, err)
				}
			}
		}
		return nil
	})
	if err == nil && batchSize < policyTickBatchSize {
		return 0, nil
	}
	return next, err
}
