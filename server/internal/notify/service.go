// Package notify sends incident and workflow notifications to chat, webhooks and email.
// It queues notifications in the caller's transaction for a background job to send.
package notify

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertpolicy"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/secrets"
)

const (
	secretPurpose = "notify.channel"
	maxAttempts   = 6

	reconcileInterval = 5 * time.Minute
	// reconcileGrace keeps reconcile away from deliveries whose job may not be visible yet.
	reconcileGrace = 2 * time.Minute
	recordTimeout  = 5 * time.Second
	receiptReserve = time.Second
)

var (
	errNotFound                  = errors.New("not found")
	errNameTaken                 = &catalog.PublishError{Status: http.StatusConflict, Code: "notify.name_taken", Message: "已有同名的通知渠道"}
	errNotFailed                 = errors.New("delivery is not failed")
	errRetryForbidden            = errors.New("delivery retry is forbidden")
	errRetryConfirmationRequired = errors.New("delivery retry requires confirmation of the current attempts")
	// errTargetInvalid means the address is not of the channel's kind: only a channel of the IM
	// bot may name a chat of the bot, and it may name nothing else.
	errTargetInvalid = errors.New("这类渠道的地址不对：IM 机器人渠道要选择机器人会话，邮件渠道要填写 SMTP 设置，其它渠道要填 http 或 https 地址")

	// errCredentialsLost means the stored credentials cannot be opened with the current master key.
	errCredentialsLost = errors.New("stored credentials cannot be opened")
)

// DeliveryFailure is the stable reason for a failed delivery attempt.
type DeliveryFailure struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
	// Only the sender knows whether a failure happened before hand-off.
	Unconfirmed bool `json:"-"`
}

func (f *DeliveryFailure) Error() string {
	switch f.Code {
	case "notify.delivery_credentials_lost":
		return "渠道凭据无法解密，请重新填写渠道设置"
	case "notify.delivery_message_invalid":
		return "消息内容已损坏"
	case "notify.delivery_lost":
		return "发送任务已丢失，可以手动重发"
	case "notify.delivery_unknown":
		return "接收结果未确认，请先核对接收端，重发可能导致重复通知"
	case "notify.delivery_abandoned":
		switch f.Params["reason"] {
		case "email_update_superseded":
			return "触发次数更新已过时，停止投递"
		case "workflow_cancelled":
			return "工作流已取消，停止投递"
		case "workflow_owner_unverified":
			return "原工作流归属无法核实，停止投递"
		case "channel_disabled":
			return "通知渠道已停用，停止投递"
		case "recovery_retracted":
			return "告警仍在触发，停止投递原恢复通知"
		case "target_changed":
			return "原通知目标已变更，停止投递"
		case "recipient_removed":
			return "原收件人不再获准接收，停止投递"
		case "step_timeout":
			return "工作流节点已超时，停止重试"
		case "policy_changed":
			return "当前通知策略已不再选中此渠道，停止投递"
		case "muted_resolved":
			return "告警在通知静默期间已恢复，停止投递"
		}
		return "已停止重试投递"
	case "notify.delivery_smtp_failed":
		return fmt.Sprintf("SMTP 投递失败（%v）：%v", f.Params["stage"], f.Params["detail"])
	case "notify.delivery_unreachable":
		return "无法连接接收端"
	case "notify.delivery_receiver_http":
		return fmt.Sprintf("接收端返回 HTTP %v", f.Params["upstream_status"])
	case "notify.delivery_receiver_rejected":
		if detail, ok := f.Params["detail"].(string); ok && detail != "" {
			return fmt.Sprintf("接收端拒绝了消息：%s（错误码 %v）", detail, f.Params["upstream_code"])
		}
		return fmt.Sprintf("接收端拒绝了消息（错误码 %v）", f.Params["upstream_code"])
	case "notify.delivery_receiver_invalid":
		return "接收端的 JSON 响应无效，请检查 code 或 errcode 字段"
	case "notify.delivery_im_failed":
		if detail, ok := f.Params["detail"].(string); ok && detail != "" {
			return fmt.Sprintf("IM 机器人发送失败（%v）：%s", f.Params["reason"], detail)
		}
		return fmt.Sprintf("IM 机器人发送失败（%v）", f.Params["reason"])
	case "notify.delivery_im_disabled":
		return "IM 机器人平台未启用"
	case "notify.delivery_im_bindings_unavailable":
		return "无法读取 IM 绑定用户"
	case "notify.delivery_im_no_recipients":
		return "该平台没有可用的 IM 绑定用户"
	case "notify.delivery_im_incident_unavailable":
		return "无法读取 IM 通知的事件"
	default:
		return "通知投递失败"
	}
}

type Service struct {
	pool             *pgxpool.Pool
	box              *secrets.Box
	queue            *jobs.Queue
	cfg              config.Config
	log              *slog.Logger
	loc              *time.Location
	client           *http.Client
	bot              Bot // nil until UseBot
	pageReader       func(context.Context, pgx.Tx, int64, int, int64) (title, path string, err error)
	workflowDeadline func(context.Context, pgx.Tx, int64, int64) (*time.Time, error)
	pageAcks         sync.Map // confirmed sends awaiting a committed delivery outcome

	emailMu    sync.Mutex
	emailLocks map[string]*emailLock

	// retryAt overrides the queue's default backoff; tests use it to avoid waiting.
	retryAt func(attempt int) time.Time
}

type emailLock struct {
	mu   sync.Mutex
	refs int
}

func (s *Service) lockEmailRecipient(recipient string) func() {
	key := strings.ToLower(recipient)
	s.emailMu.Lock()
	if s.emailLocks == nil {
		s.emailLocks = map[string]*emailLock{}
	}
	lock := s.emailLocks[key]
	if lock == nil {
		lock = &emailLock{}
		s.emailLocks[key] = lock
	}
	lock.refs++
	s.emailMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.emailMu.Lock()
		lock.refs--
		if lock.refs == 0 && s.emailLocks[key] == lock {
			delete(s.emailLocks, key)
		}
		s.emailMu.Unlock()
	}
}

// New registers the send job, so it must run before the queue starts.
func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, queue *jobs.Queue, cfg config.Config, log *slog.Logger) *Service {
	loc, err := time.LoadLocation(cfg.Server.Timezone)
	if err != nil {
		loc = time.UTC
	}
	s := &Service{pool: pool, box: box, queue: queue, cfg: cfg, log: log, loc: loc, client: httpapi.NewSafeClient(0)}
	jobs.AddWorker[sendArgs](queue, &sendWorker{service: s})
	jobs.AddWorker[reconcileArgs](queue, &reconcileWorker{service: s})
	queue.AddPeriodic(reconcileInterval, reconcileArgs{})
	jobs.AddWorker[emailFlushArgs](queue, &emailFlushWorker{service: s})
	queue.AddPeriodic(time.Minute, emailFlushArgs{})
	jobs.AddWorker[policyTickArgs](queue, &policyTickWorker{service: s})
	queue.AddPeriodic(time.Minute, policyTickArgs{})
	return s
}

// Watch queues the notifications at the start and end of an alert cycle.
func (s *Service) Watch(incidentService *incidents.Service) {
	incidentService.OnChange(s.onChange)
}

// onChange runs inside the incident's transaction: it only writes rows and queues jobs.
func (s *Service) onChange(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	if change.Kind == incidents.ChangeCycleRecoveryRetracted {
		_, err := tx.Exec(ctx, stopDeliverySQL+`cycle_id = $6 AND event = 'resolved'`,
			append(stopArgs("recovery_retracted"), change.Cycle.ID)...)
		return err
	}
	if change.Quiet || s.cfg.Notifications.Mode == config.NotifyConclusionsOnly {
		return nil
	}
	id := change.Incident.ID
	switch change.Kind {
	case incidents.ChangeCycleTriggered:
		return s.markTriggered(ctx, tx, change)
	case incidents.ChangeCycleOpened:
		runbook, err := incidents.Runbook(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("read runbook: %w", err)
		}
		change.Incident.RunbookURL = runbook
	case incidents.ChangeCycleSettled:
		// The incident title can change when the alert fires again during the cycle.
		err := tx.QueryRow(ctx, `SELECT COALESCE((
			SELECT message #>> '{incident,title}' FROM notify_deliveries
			WHERE incident_id = $1 AND event = 'created' AND cycle_id = $2
			ORDER BY id LIMIT 1), $3::text)`, id, change.Cycle.ID, change.Incident.Title).Scan(&change.Incident.Title)
		if err != nil {
			return fmt.Errorf("读取告警原始标题：%w", err)
		}
	default:
		return nil
	}
	_, err := s.enqueue(ctx, tx, &id, change.Incident.Labels, buildMessage(change, s.loc, s.cfg.Server.PublicURL), 0)
	return err
}

// enqueue records one delivery per selected channel, or per address for an email channel.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, incidentID *int64, labels map[string]string, msg Message, targetChannel int64) ([]int64, error) {
	var cycleID *int64
	if msg.Incident != nil && msg.Incident.Activity != nil {
		cycleID = &msg.Incident.Activity.ID
	}
	targets, err := s.destinations(ctx, tx, labels, targetChannel, msg.Event)
	if err != nil {
		return nil, err
	}
	return s.enqueueTargets(ctx, tx, incidentID, cycleID, msg, targets)
}

func (s *Service) enqueueTargets(ctx context.Context, tx pgx.Tx, incidentID, cycleID *int64, msg Message, targets []destination) ([]int64, error) {
	snapshot, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	withCard := []int64{}
	if msg.Event == "resolved" {
		var notified []int64
		targets, notified, err = recoveryDestinations(ctx, tx, cycleID, targets)
		if err != nil {
			return nil, err
		}
		failure := &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "muted_resolved"}}
		if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'failed', error = $3, error_info = $4
			WHERE cycle_id = $1 AND event IN `+firingEvents+` AND status = 'muted'
			AND NOT (channel_id = ANY(COALESCE($2::bigint[], '{}')))`, cycleID, notified, failure.Error(), failure); err != nil {
			return nil, fmt.Errorf("关闭已恢复告警的静默投递：%w", err)
		}
		if len(targets) == 0 {
			return []int64{}, nil
		}
		rows, err := tx.Query(ctx, `SELECT c.id, c.target_hint, card.chat
			FROM notify_channels c JOIN (
				SELECT DISTINCT platform, CASE WHEN chat_id = '' THEN '@bound' ELSE chat_id END AS chat
				FROM imbot_cards WHERE cycle_id = $1 AND NOT final AND platform <> $2
					AND message_ref NOT LIKE 'pending:%' AND message_ref NOT LIKE 'text:%'
			) card ON card.platform = split_part(c.target_hint, '/', 3)
			WHERE c.enabled AND c.kind = $3`, cycleID, kindWeCom, kindIMBot)
		if err != nil {
			return nil, fmt.Errorf("读取可编辑的告警卡片：%w", err)
		}
		var channelID int64
		var target, chat string
		_, err = pgx.ForEachRow(rows, []any{&channelID, &target, &chat}, func() error {
			if u, err := url.Parse(target); err == nil && strings.TrimPrefix(u.Path, "/") == chat {
				withCard = append(withCard, channelID)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("读取可编辑的告警卡片：%w", err)
		}
	}
	intervals, now := alertpolicy.ActiveIntervals(), time.Now()
	ids := []int64{}
	for _, target := range targets {
		if msg.Event == "resolved" && slices.Contains(withCard, target.ID) {
			continue
		}
		status := "pending"
		if msg.Incident != nil {
			if muted, _ := intervals.Mutes(target.Hit, now); muted {
				status = "muted"
			}
		}
		recipients := []string{""}
		threadKey := ""
		if target.Kind == kindEmail {
			if cycleID != nil {
				threadKey = fmt.Sprintf("cycle:%d", *cycleID)
			}
			if msg.Event == "resolved" {
				recipients = []string{target.RecoveryRecipient}
			} else if c, err := s.openCredentials(target.Sealed); err == nil && c.Email != nil && len(c.Email.Recipients) > 0 {
				recipients = c.Email.Recipients
			}
		}
		bindings := target.RecoveryBindings
		if target.Kind == kindIMBot && msg.Event != "resolved" {
			bindings, err = boundBindingIDs(ctx, tx, target.ID)
			if err != nil {
				return nil, err
			}
		}
		for _, recipient := range recipients {
			var id int64
			err := tx.QueryRow(ctx, `INSERT INTO notify_deliveries
				(channel_id, event, incident_id, title, message, recipient, thread_key, cycle_id, policy, status, target_revision, bound_binding_ids)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
				target.ID, msg.Event, incidentID, msg.Title, snapshot, recipient, threadKey, cycleID, target.Policy, status, target.TargetRevision, bindings).Scan(&id)
			if err != nil {
				return nil, fmt.Errorf("记录通知投递：%w", err)
			}
			if status == "pending" {
				if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
					return nil, fmt.Errorf("将通知投递 %d 入队：%w", id, err)
				}
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Outgoing is a workflow notification, with the actor and origin recorded in its audit detail.
type Outgoing struct {
	ChannelID     int64
	WorkflowRunID int64
	Title, Text   string
	Actor         string
	Origin        string
}

// SendTo records a workflow message and queues a send to one enabled channel in tx. A nonpositive
// channel id or an unavailable target returns no ids. Title and Text are capped at 200 and 4000
// runes respectively; the supplied actor and origin are used for the audit row.
func (s *Service) SendTo(ctx context.Context, tx pgx.Tx, out Outgoing) ([]int64, error) {
	if out.ChannelID <= 0 {
		return []int64{}, nil
	}
	out.Title, out.Text = cutRunes(out.Title, 200), cutRunes(out.Text, 4000)
	msg := Message{Event: "workflow", Title: out.Title, Text: out.Text, Color: "blue"}
	ids, err := s.enqueue(ctx, tx, nil, nil, msg, out.ChannelID)
	if err != nil {
		return nil, err
	}
	if out.WorkflowRunID > 0 && len(ids) != 0 {
		if _, err := tx.Exec(ctx, `UPDATE notify_deliveries SET workflow_run_id = $2 WHERE id = ANY($1::bigint[])`, ids, out.WorkflowRunID); err != nil {
			return nil, fmt.Errorf("record notification owner: %w", err)
		}
	}
	for _, id := range ids {
		if err := auth.AuditDetailIn(ctx, tx, out.Actor, "notify.delivery.queue", fmt.Sprintf("notify_delivery:%d", id),
			map[string]any{"event": "workflow", "channel_id": out.ChannelID, "origin": out.Origin}); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func cutRunes(text string, limit int) string {
	count := 0
	for index := range text {
		if count == limit {
			return text[:index]
		}
		count++
	}
	return text
}

type sendArgs struct {
	DeliveryID int64 `json:"delivery_id"`
}

func (sendArgs) Kind() string { return "notify_send" }

type sendWorker struct {
	service *Service
}

func (w *sendWorker) NextRetry(job *jobs.Job[sendArgs]) time.Time {
	if w.service.retryAt == nil {
		return time.Time{} // use the queue's default backoff
	}
	return w.service.retryAt(job.Attempt)
}

// Work sends one delivery. Only definite failures are returned for automatic
// retries. A manual retry starts a fresh job without resetting the history.
func (w *sendWorker) Work(ctx context.Context, job *jobs.Job[sendArgs]) error {
	s, id := w.service, job.Args.DeliveryID
	var kind, status, event, recipient, threadKey string
	var channelID int64
	var incidentID *int64
	var createdAt time.Time
	var sealed, message []byte
	var claimed bool
	err := s.pool.QueryRow(ctx, `SELECT c.kind, c.credentials, d.message, d.status, d.channel_id,
			d.event, d.recipient, d.thread_key, d.created_at, d.incident_id, d.claimed_at IS NOT NULL
		FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id WHERE d.id = $1`, id).
		Scan(&kind, &sealed, &message, &status, &channelID, &event, &recipient, &threadKey, &createdAt, &incidentID, &claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the channel was deleted, and its deliveries with it
	}
	if err != nil {
		return fmt.Errorf("load delivery: %w", err)
	}
	if claimed {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return s.recoverClaim(ctx, tx, id)
		})
		if err == nil {
			s.pageAcks.Delete(id)
		}
		return err
	}
	if event == pagePublished {
		return s.sendPageDelivery(ctx, s.pool.Begin, id, job.Attempt >= job.MaxAttempts)
	}
	if !waitingForSend(status) {
		return nil // a duplicate or stale job must not send again
	}
	if event == "updated" && incidentID != nil {
		suppressed, err := incidents.AlertsSuppressed(ctx, s.pool, *incidentID)
		if err != nil {
			return fmt.Errorf("read reminder suppression: %w", err)
		}
		if suppressed {
			_, err := s.pool.Exec(ctx, `UPDATE notify_deliveries SET status = 'skipped', error = '', error_info = NULL
				WHERE id = $1 AND status IN ('pending', 'retrying') AND claimed_at IS NULL`, id)
			return err
		}
	}

	var claim sendClaim
	var mailHeaders mailMessage
	var msg Message
	var sendErr error
	var stopRetry bool
	last := job.Attempt >= job.MaxAttempts
	isTrackedEmail := kind == kindEmail && event != "test" && recipient != ""
	if isTrackedEmail {
		unlockRecipient := s.lockEmailRecipient(recipient)
		defer unlockRecipient()

		if threadKey != "" {
			c, credentialsErr := s.openCredentials(sealed)
			var from *mail.Address
			if credentialsErr == nil && c.Email != nil {
				from, _ = mail.ParseAddress(c.Email.From)
			}
			switch {
			case from == nil:
				sendErr = &DeliveryFailure{Code: "notify.delivery_credentials_lost"}
			case json.Unmarshal(message, &msg) != nil || msg.Incident == nil || msg.Incident.Activity == nil:
				sendErr = &DeliveryFailure{Code: "notify.delivery_message_invalid"}
			default:
				domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
				digest := sha256.Sum256([]byte(recipient))
				rootID := fmt.Sprintf("<picus.%d.%d.%x@%s>", channelID, msg.Incident.Activity.ID, digest[:6], domain)
				lang := c.Email.Language
				if lang == "" {
					lang = s.cfg.Server.ReportLanguage
				}
				subject, _, _ := renderEmail(msg, lang, s.loc)
				// Commit a new thread before SMTP. Serialize its creation against trigger writers so
				// a trigger is either in the first email snapshot or can mark the visible thread.
				_, err := s.pool.Exec(ctx, `INSERT INTO notify_email_threads
					(channel_id, recipient, thread_key, incident_id, cycle_id, message_id, subject, target_revision)
					SELECT $1, $2, $3, c.incident_id, c.id, $6, $7, d.target_revision FROM incident_alert_cycles c
					JOIN notify_deliveries d ON d.id = $8
					WHERE c.incident_id = $4 AND c.id = $5 AND NOT EXISTS (SELECT 1 FROM notify_email_threads
						WHERE channel_id = $1 AND recipient = $2 AND thread_key = $3)
					FOR KEY SHARE OF c ON CONFLICT (channel_id, recipient, thread_key) DO NOTHING`,
					channelID, recipient, threadKey, msg.Incident.ID, msg.Incident.Activity.ID, rootID, subject, id)
				if err != nil {
					return fmt.Errorf("create email thread: %w", err)
				}
			}
		}

		// Short prepare transaction: lock/validate delivery, build message snapshot, enforce cap, then release DB before SMTP.
		done, err := func() (bool, error) {
			tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
			if err != nil {
				return false, err
			}
			defer func() {
				rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
				defer cancel()
				_ = tx.Rollback(rollbackCtx)
			}()
			// One lock per mailbox across all channels, including the digest scheduler. The next
			// statement sees the sent outcome of any worker that held the lock before us.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+emailRecipientLockKey+`)`, recipient); err != nil {
				return false, fmt.Errorf("lock email recipient: %w", err)
			}
			claim, err = s.claimDelivery(ctx, tx, id)
			if err != nil {
				return false, fmt.Errorf("claim email delivery: %w", err)
			}
			if claim.at.IsZero() {
				return true, tx.Commit(ctx)
			}

			if sendErr == nil && threadKey != "" {
				var sent int
				var superseded bool
				err := tx.QueryRow(ctx, `SELECT message_id, subject, sent, COALESCE(last_sent_at >= $4, false)
					FROM notify_email_threads WHERE channel_id = $1 AND recipient = $2 AND thread_key = $3 FOR UPDATE`,
					channelID, recipient, threadKey, createdAt).Scan(&mailHeaders.MessageID, &mailHeaders.Subject, &sent, &superseded)
				if errors.Is(err, pgx.ErrNoRows) {
					sendErr = &DeliveryFailure{Code: "notify.delivery_message_invalid"}
				} else if err != nil {
					return false, fmt.Errorf("lock email thread: %w", err)
				} else {
					inc, err := incidents.CardIncident(ctx, tx, msg.Incident.ID, msg.Incident.Activity.ID)
					if err != nil {
						return false, fmt.Errorf("refresh email alert cycle: %w", err)
					}
					if event == "updated" && (superseded || inc.Activity.Status == "resolved") {
						sendErr = &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "email_update_superseded"}}
						stopRetry, last = true, true
					} else {
						msg.Incident.Activity, msg.Incident.RunbookURL = inc.Activity, redactText(incidents.SafeLink(inc.RunbookURL))
						msg.Incident.RelatedFault, msg.GroupID = inc.RelatedFault, inc.GroupID
						if msg.Incident.RelatedFault != nil {
							faultCopy := *msg.Incident.RelatedFault
							faultCopy.Title = redactText(faultCopy.Title)
							msg.Incident.RelatedFault = &faultCopy
						}
						message, err = json.Marshal(msg)
						if err != nil {
							return false, err
						}
						if event != "created" && event != "reopened" {
							if sent > 0 {
								mailHeaders.InReplyTo = mailHeaders.MessageID
								mailHeaders.References = []string{mailHeaders.MessageID}
							}
							at := strings.LastIndexByte(mailHeaders.MessageID, '@')
							mailHeaders.MessageID = fmt.Sprintf("%s.%s%s", mailHeaders.MessageID[:at], claim.key, mailHeaders.MessageID[at:])
						}
					}
				}
			}
			// A digest is the way out of the cap; a workflow message is something a person asked for, and its
			// step waits for it to be sent or fail.
			if sendErr == nil && event != "digest" && event != "workflow" {
				var used int
				if err := tx.QueryRow(ctx, emailRecipientUsage, recipient, id).Scan(&used); err != nil {
					return false, fmt.Errorf("count emails to recipient: %w", err)
				}
				if used >= s.cfg.Notifications.Email.PerRecipientHourly {
					// The provisional claim has never left this transaction.
					if _, err := tx.Exec(ctx, `WITH held AS (
						UPDATE notify_deliveries SET status = 'held', error = '', error_info = NULL, email_reserved_until = NULL, claimed_at = NULL
						WHERE id = $1 RETURNING id, attempts
					) DELETE FROM notify_delivery_attempts a USING held h WHERE a.delivery_id = h.id AND a.number = h.attempts + 1`, id); err != nil {
						return false, fmt.Errorf("hold email delivery: %w", err)
					}
					return true, tx.Commit(ctx)
				}
				// Release the database before SMTP without allowing a digest or a
				// second worker to spend this slot. Outlive the 30s SMTP deadline
				// and 5s outcome write, but expire even after a process crash.
				if _, err := tx.Exec(ctx, `UPDATE notify_deliveries
					SET email_reserved_until = clock_timestamp() + interval '1 minute' WHERE id = $1`, id); err != nil {
					return false, fmt.Errorf("reserve email slot: %w", err)
				}
			}
			if sendErr != nil {
				recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
				defer cancel()
				if err := s.record(recordCtx, tx, id, claim, sendErr, last); err != nil {
					return false, err
				}
				if err := tx.Commit(recordCtx); err != nil {
					return false, fmt.Errorf("commit email delivery failure: %w", err)
				}
				if stopRetry {
					return true, nil
				}
				return true, sendErr
			}
			if err := tx.Commit(ctx); err != nil {
				return false, fmt.Errorf("commit email delivery prepare: %w", err)
			}
			return false, nil
		}()
		if done || err != nil {
			return err
		}
	} else {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var err error
			claim, err = s.claimDelivery(ctx, tx, id)
			return err
		}); err != nil || claim.at.IsZero() {
			return err
		}
	}

	sendErr = s.dispatch(ctx, id, kind, &claim, message, recipient, mailHeaders)
	var stopped *DeliveryFailure
	if IsUnconfirmed(sendErr) || errors.As(sendErr, &stopped) && stopped.Code == "notify.delivery_abandoned" {
		stopRetry, last = true, true
	}

	err = s.recordAfterSend(ctx, id, claim, sendErr, func(recordCtx context.Context) error {
		if !isTrackedEmail {
			return s.record(recordCtx, nil, id, claim, sendErr, last)
		}
		return pgx.BeginTxFunc(recordCtx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(recordCtx, `SELECT pg_advisory_xact_lock(`+emailRecipientLockKey+`)`, recipient); err != nil {
				return fmt.Errorf("lock email recipient outcome: %w", err)
			}
			return s.record(recordCtx, tx, id, claim, sendErr, last)
		})
	})
	if err != nil {
		return err
	}
	if stopRetry {
		return nil
	}
	return sendErr
}

// dispatch opens the stored credentials and sends the stored message.
func (s *Service) dispatch(ctx context.Context, deliveryID int64, kind string, claim *sendClaim, message []byte, recipient string, m mailMessage) error {
	c, err := s.openCredentials(claim.sealed)
	if err != nil {
		return &DeliveryFailure{Code: "notify.delivery_credentials_lost"}
	}
	var msg Message
	if err := json.Unmarshal(message, &msg); err != nil {
		return &DeliveryFailure{Code: "notify.delivery_message_invalid"}
	}
	switch kind {
	case kindIMBot:
		return s.viaBot(ctx, deliveryID, claim.key, c.URL, msg)
	case kindEmail:
		if c.Email == nil || (recipient == "" && msg.Event != "test") {
			return &DeliveryFailure{Code: "notify.delivery_credentials_lost"}
		}
		lang := c.Email.Language
		if lang == "" {
			lang = s.cfg.Server.ReportLanguage
		}
		subject, text, html := renderEmail(msg, lang, s.loc)
		if m.Subject == "" {
			m.Subject = subject
		}
		m.Text, m.HTML, m.DeliveryKey = text, html, claim.key
		if msg.Event == "test" {
			var firstErr error
			var accepted bool
			for index, to := range c.Email.Recipients {
				// A test fans out serially. A channel edit while SMTP is slow must
				// stop any recipients whose individual send has not started.
				if index > 0 {
					var allowed bool
					err := s.pool.QueryRow(ctx, `SELECT c.enabled AND c.target_revision = d.target_revision AND d.retry_blocked_reason = ''
						FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id WHERE d.id = $1`, deliveryID).Scan(&allowed)
					if err != nil || !allowed {
						if accepted || IsUnconfirmed(firstErr) {
							return &DeliveryFailure{Code: "notify.delivery_unknown"}
						}
						return &DeliveryFailure{Code: "notify.delivery_abandoned", Params: map[string]any{"reason": "target_changed"}}
					}
				}
				if err := sendEmail(ctx, *c.Email, c.Secret, to, m); err == nil {
					accepted = true
				} else if firstErr == nil || IsUnconfirmed(err) {
					firstErr = err
				}
			}
			if accepted && firstErr != nil {
				return &DeliveryFailure{Code: "notify.delivery_unknown"}
			}
			return firstErr
		}
		return sendEmail(ctx, *c.Email, c.Secret, recipient, m)
	default:
		return send(ctx, s.client, kind, c, msg, claim)
	}
}

// IsUnconfirmed identifies a loss of acknowledgement, including an IM
// platform response that couldn't be interpreted after sending.
func IsUnconfirmed(err error) bool {
	var f *DeliveryFailure
	if !errors.As(err, &f) {
		return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	}
	return f.Unconfirmed || f.Code == "notify.delivery_unknown" || f.Code == "notify.delivery_receiver_invalid"
}

// record commits one matching receipt, the delivery and its email thread
// together. Unknown outcomes wait for an operator instead of replaying a POST.
func (s *Service) record(ctx context.Context, tx pgx.Tx, deliveryID int64, claim sendClaim, sendErr error, last bool) error {
	status, reason, blocked := "sent", "", ""
	outcome, code := "sent", ""
	var errorInfo any
	if sendErr != nil {
		status = "retrying"
		if last {
			status = "failed"
		}
		var failure *DeliveryFailure
		if !errors.As(sendErr, &failure) {
			failure = &DeliveryFailure{Code: "notify.delivery_failed"}
		}
		outcome, code = "failed", failure.Code
		if IsUnconfirmed(sendErr) {
			if tx == nil {
				return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
					return s.record(ctx, tx, deliveryID, claim, sendErr, last)
				})
			}
			status, outcome = "skipped", "unknown"
			if failure.Code != "notify.delivery_unknown" {
				failure = &DeliveryFailure{Code: "notify.delivery_unknown"}
			}
		} else if failure.Code == "notify.delivery_abandoned" {
			blocked, _ = failure.Params["reason"].(string)
			status = "failed"
		}
		reason, errorInfo = failure.Error(), failure
	}
	exec := s.pool.Exec
	if tx != nil {
		exec = tx.Exec
	}
	tag, err := exec(ctx, `WITH receipt AS (
		UPDATE notify_delivery_attempts SET outcome = $7, error_code = NULLIF($8::text, ''),
			http_status = COALESCE(http_status, NULLIF($9::int, 0)), finished_at = COALESCE(finished_at, clock_timestamp())
		WHERE delivery_id = $1 AND number = (SELECT attempts + 1 FROM notify_deliveries
			WHERE id = $1 AND claimed_at = $5 FOR UPDATE)
			AND (outcome = 'sending' OR (outcome = 'sent' AND $7 = 'sent'))
		RETURNING delivery_id, finished_at
	), thread AS (
		UPDATE notify_email_threads t SET sent = t.sent + 1, last_sent_at = GREATEST(t.last_sent_at, r.finished_at),
			pending_since = CASE WHEN t.pending_since > r.finished_at THEN t.pending_since END
		FROM receipt r JOIN notify_deliveries d ON d.id = r.delivery_id
		WHERE $2::text = 'sent' AND d.thread_key <> '' AND t.channel_id = d.channel_id
			AND t.recipient = d.recipient AND t.thread_key = d.thread_key
	)
	UPDATE notify_deliveries
		SET attempts = attempts + 1, claimed_at = NULL, email_reserved_until = NULL,
		    error = $3, error_info = CASE WHEN $7 = 'unknown' AND retry_blocked_reason <> '' THEN COALESCE(error_info, $4::jsonb) ELSE $4::jsonb END,
		    retry_blocked_reason = CASE WHEN $2::text = 'sent' THEN '' WHEN retry_blocked_reason = '' THEN $6 ELSE retry_blocked_reason END,
		    status = CASE WHEN retry_blocked_reason <> '' AND $2::text NOT IN ('sent', 'skipped') THEN 'failed' ELSE $2::text END,
		    sent_at = CASE WHEN $2::text = 'sent' THEN receipt.finished_at ELSE sent_at END
		FROM receipt WHERE id = receipt.delivery_id AND claimed_at = $5`,
		deliveryID, status, reason, errorInfo, claim.at, blocked, outcome, code, claim.httpStatus)
	if err != nil {
		return fmt.Errorf("record delivery outcome: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("delivery no longer belongs to this attempt")
	}
	if outcome == "unknown" {
		return auth.AuditDetailIn(ctx, tx, "system", "notify.delivery.unknown", fmt.Sprintf("notify_delivery:%d", deliveryID),
			map[string]any{"started_at": claim.at, "error_code": code, "duplicate_risk": true})
	}
	return nil
}

// Keep the entire write within the queue's shutdown grace. A lock can consume
// the primary deadline, so an accepted send reserves a separate receipt window.
func (s *Service) recordAfterSend(ctx context.Context, id int64, claim sendClaim, sendErr error, write func(context.Context) error) error {
	base := context.WithoutCancel(ctx)
	deadline := time.Now().Add(recordTimeout)
	primary := deadline
	if sendErr == nil {
		primary = deadline.Add(-receiptReserve)
	}
	recordCtx, cancel := context.WithDeadline(base, primary)
	defer cancel()
	err := write(recordCtx)
	if err != nil && sendErr == nil && s.pool != nil {
		receiptCtx, stop := context.WithDeadline(base, deadline)
		defer stop()
		s.saveReceipt(receiptCtx, id, claim)
	}
	return err
}

// If the database itself is down the durable claim remains.
func (s *Service) saveReceipt(ctx context.Context, id int64, claim sendClaim) {
	_, err := s.pool.Exec(ctx, `UPDATE notify_delivery_attempts SET outcome = 'sent',
		finished_at = clock_timestamp(), http_status = NULLIF($3::int, 0)
		WHERE delivery_id = $1 AND started_at = $2 AND outcome = 'sending'`, id, claim.at, claim.httpStatus)
	if err != nil {
		s.log.Warn("could not save notification receipt", "delivery_id", id, "error", err)
	}
}

// The lease outlives the worker's 60s timeout and the independent 5s write.
// Even after a restart, a stored receipt can finish bookkeeping without I/O.
func (s *Service) recoverClaim(ctx context.Context, tx pgx.Tx, id int64) error {
	var claim sendClaim
	var expired bool
	var blocked, outcome string
	err := tx.QueryRow(ctx, `SELECT d.claimed_at, d.retry_blocked_reason, COALESCE(a.outcome, ''),
		d.claimed_at < clock_timestamp() - interval '70 seconds'
		FROM notify_deliveries d LEFT JOIN notify_delivery_attempts a ON a.delivery_id = d.id AND a.number = d.attempts + 1
		WHERE d.id = $1 AND d.claimed_at IS NOT NULL AND (d.status IN ('pending','retrying')
			OR (d.status = 'skipped' AND d.error_info->>'code' = 'notify.delivery_unknown'))
		FOR UPDATE OF d`, id).Scan(&claim.at, &blocked, &outcome, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ack, cached := s.pageAcks.Load(id)
	if outcome == "sent" || cached && ack.(time.Time).Equal(claim.at) {
		return s.record(ctx, tx, id, claim, nil, true)
	}
	if !expired {
		return nil
	}
	if outcome == "" {
		// A worker still on the previous version may have claimed after migration.
		if _, err := tx.Exec(ctx, `INSERT INTO notify_delivery_attempts (delivery_id, number, started_at)
			SELECT id, attempts + 1, claimed_at FROM notify_deliveries WHERE id = $1`, id); err != nil {
			return err
		}
	}
	unknown := &DeliveryFailure{Code: "notify.delivery_unknown"}
	if blocked != "" {
		unknown.Params = map[string]any{"reason": blocked}
	}
	return s.record(ctx, tx, id, claim, unknown, true)
}

// sendTest sends a test message to one channel right away and returns the delivery that records it.
func (s *Service) sendTest(ctx context.Context, channelID int64, actor string) (int64, error) {
	msg := testMessage()
	snapshot, err := json.Marshal(msg)
	if err != nil {
		return 0, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var kind string
	var revision, deliveryID int64
	err = tx.QueryRow(ctx, `SELECT kind, target_revision FROM notify_channels WHERE id = $1 FOR SHARE`,
		channelID).Scan(&kind, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNotFound
	}
	if err != nil {
		return 0, err
	}
	var bindings []int64
	if kind == kindIMBot {
		bindings, err = boundBindingIDs(ctx, tx, channelID)
		if err != nil {
			return 0, err
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message, target_revision, bound_binding_ids)
		VALUES ($1, 'test', $2, $3, $4, $5) RETURNING id`, channelID, msg.Title, snapshot, revision, bindings).Scan(&deliveryID)
	if err != nil {
		return 0, fmt.Errorf("record test delivery: %w", err)
	}
	claim, err := s.claimDelivery(ctx, tx, deliveryID)
	if err != nil {
		return 0, err
	}
	if err := auth.AuditIn(ctx, tx, actor, "notify.channel.test", fmt.Sprintf("notify_channel:%d", channelID)); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	if claim.at.IsZero() {
		return deliveryID, nil
	}
	sendCtx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	sendErr := s.dispatch(sendCtx, deliveryID, kind, &claim, snapshot, "", mailMessage{})
	return deliveryID, s.recordAfterSend(ctx, deliveryID, claim, sendErr, func(recordCtx context.Context) error {
		return s.record(recordCtx, nil, deliveryID, claim, sendErr, true)
	})
}

// retry keeps the logical key and history, and rechecks current authorization.
func (s *Service) retry(ctx context.Context, deliveryID int64, actor string, confirmedAttempts *int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	target, err := s.lockTarget(ctx, tx, deliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if target.status != "failed" && !target.unknown || target.busy {
		return errNotFailed
	}
	if target.reason == "" {
		tag, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'pending', error = '', error_info = NULL
			WHERE id = $1 AND ($2::timestamptz IS NULL OR statement_timestamp() < $2)`, deliveryID, target.deadline)
		if err != nil {
			return fmt.Errorf("reset delivery: %w", err)
		}
		if tag.RowsAffected() == 0 {
			target.reason = "step_timeout"
		}
	}
	if target.reason != "" {
		if err := stopDeliveries(ctx, tx, []int64{deliveryID}, target.reason, actor); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return errRetryForbidden
	}
	var risk bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notify_delivery_attempts WHERE delivery_id = $1 AND outcome = 'unknown')`,
		deliveryID).Scan(&risk); err != nil {
		return err
	}
	risk = risk || target.unknown
	detail := map[string]any{"delivery_key": target.key, "previous_attempts": target.attempts, "duplicate_risk": risk}
	// lockTarget holds the delivery row until commit. A confirmation from an
	// older view cannot cover a subsequent attempt, even if that attempt failed.
	if risk {
		if confirmedAttempts == nil || *confirmedAttempts != target.attempts {
			return errRetryConfirmationRequired
		}
		detail["confirmed_attempts"] = *confirmedAttempts
	}
	if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: deliveryID}, &jobs.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
		return fmt.Errorf("queue delivery %d: %w", deliveryID, err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "notify.delivery.retry", fmt.Sprintf("notify_delivery:%d", deliveryID), detail); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CheckCredentials logs once, loudly, when channels exist whose credentials the current master key
// cannot open. It never stops the server: the rest of the system works, and the channels can be repaired in the console.
func (s *Service) CheckCredentials(ctx context.Context) {
	rows, err := s.pool.Query(ctx, `SELECT credentials FROM notify_channels`)
	if err != nil {
		s.log.Error("check notify channel credentials", "error", err)
		return
	}
	sealed, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		s.log.Error("check notify channel credentials", "error", err)
		return
	}
	broken := 0
	for _, blob := range sealed {
		if _, err := s.openCredentials(blob); err != nil {
			broken++
		}
	}
	if broken > 0 {
		s.log.Error("通知渠道的凭据无法解密，这些渠道现在发不出通知",
			"channels", broken,
			"reason", "security.master_key 与保存凭据时使用的不一致（或密钥文件丢失）",
			"action", "恢复原来的 security.master_key，或在 设置 > 通知渠道 里重新填写这些渠道的地址")
	}
}

type reconcileArgs struct{}

func (reconcileArgs) Kind() string { return "notify_reconcile" }

type reconcileWorker struct {
	service *Service
}

func (w *reconcileWorker) Work(ctx context.Context, _ *jobs.Job[reconcileArgs]) error {
	n, err := w.service.reconcile(ctx)
	if n > 0 {
		w.service.log.Warn("reconciled orphaned notification deliveries", "count", n)
	}
	return err
}

// Reconcile lost jobs and claims left behind by a process exit. A cancelled
// in-flight delivery may still have an accepted receipt awaiting application.
func (s *Service) reconcile(ctx context.Context) (int64, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Lock deliveries before reading jobs. Under READ COMMITTED, the next statement sees any retry
	// committed while this SELECT waited, and retry/record cannot change the locked deliveries.
	rows, err := tx.Query(ctx,
		`SELECT id, claimed_at IS NOT NULL FROM notify_deliveries
		 WHERE (status IN ('pending', 'retrying') OR
		    (claimed_at IS NOT NULL AND status = 'skipped' AND error_info->>'code' = 'notify.delivery_unknown'))
		 AND created_at < $1
		 AND (claimed_at IS NULL OR claimed_at < $1) ORDER BY id FOR UPDATE`, time.Now().Add(-reconcileGrace))
	if err != nil {
		return 0, fmt.Errorf("list waiting deliveries: %w", err)
	}
	waiting, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID      int64
		Claimed bool
	}])
	if err != nil || len(waiting) == 0 {
		return 0, err
	}
	unfinished, err := s.queue.UnfinishedArgs(ctx, tx, sendArgs{}.Kind())
	if err != nil {
		return 0, err
	}
	queued := map[int64]bool{}
	for _, raw := range unfinished {
		var args sendArgs
		if err := json.Unmarshal(raw, &args); err == nil {
			queued[args.DeliveryID] = true
		}
	}
	var lost []int64
	var recovered int64
	for _, d := range waiting {
		if d.Claimed {
			if err := s.recoverClaim(ctx, tx, d.ID); err != nil {
				return 0, err
			}
			recovered++
		} else if !queued[d.ID] {
			lost = append(lost, d.ID)
		}
	}
	failure := &DeliveryFailure{Code: "notify.delivery_lost"}
	tag, err := tx.Exec(ctx,
		`UPDATE notify_deliveries SET status = 'failed', error = $2, error_info = $3
		  WHERE id = ANY($1) AND claimed_at IS NULL AND status IN ('pending', 'retrying')`, lost, failure.Error(), failure)
	if err != nil {
		return 0, fmt.Errorf("fail lost deliveries: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected() + recovered, nil
}
