// Package notify sends incident notifications to DingTalk, Feishu, WeCom and generic webhooks.
// A notification is queued in the same transaction as the incident change that caused it and sent
// by a background job, so it is neither lost nor sent for a change that rolled back.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/secrets"
)

const (
	secretPurpose = "notify.channel"
	maxAttempts   = 6
)

var (
	errNotFound  = errors.New("not found")
	errNameTaken = errors.New("channel name taken")
	errNotFailed = errors.New("delivery is not failed")
)

type Service struct {
	pool   *pgxpool.Pool
	auth   *auth.Service
	box    *secrets.Box
	queue  *jobs.Queue
	cfg    config.Config
	log    *slog.Logger
	loc    *time.Location
	client *http.Client

	// retryAt overrides River's default backoff; tests use it to avoid waiting.
	retryAt func(attempt int) time.Time
}

// New registers the send job, so it must run before the queue starts.
func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, queue *jobs.Queue, cfg config.Config, log *slog.Logger) *Service {
	loc, err := time.LoadLocation(cfg.SiteTimezone)
	if err != nil {
		loc = time.UTC
	}
	s := &Service{pool: pool, auth: authService, box: box, queue: queue, cfg: cfg, log: log, loc: loc, client: &http.Client{}}
	jobs.AddWorker(queue, river.Worker[sendArgs](&sendWorker{service: s}))
	return s
}

// Watch notifies every enabled channel when an incident opens, reopens or resolves.
func (s *Service) Watch(incidentService *incidents.Service) {
	incidentService.OnChange(s.onChange)
}

// onChange runs inside the incident's transaction: it only writes rows and queues jobs.
func (s *Service) onChange(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	id := change.Incident.ID
	return s.enqueue(ctx, tx, &id, buildMessage(change, s.loc, s.cfg.PublicURL))
}

// enqueue records msg for every enabled channel and queues one send job each, in tx.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, incidentID *int64, msg Message) error {
	snapshot, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx,
		`INSERT INTO notify_deliveries (channel_id, event, incident_id, title, message)
		 SELECT id, $1, $2, $3, $4 FROM notify_channels WHERE enabled ORDER BY id
		 RETURNING id`, msg.Event, incidentID, msg.Title, snapshot)
	if err != nil {
		return fmt.Errorf("record deliveries: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("record deliveries: %w", err)
	}
	for _, id := range ids {
		if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: id}, &river.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
			return fmt.Errorf("queue delivery %d: %w", id, err)
		}
	}
	return nil
}

type sendArgs struct {
	DeliveryID int64 `json:"delivery_id"`
}

func (sendArgs) Kind() string { return "notify_send" }

type sendWorker struct {
	river.WorkerDefaults[sendArgs]
	service *Service
}

func (w *sendWorker) NextRetry(job *river.Job[sendArgs]) time.Time {
	if w.service.retryAt == nil {
		return time.Time{} // River's default backoff
	}
	return w.service.retryAt(job.Attempt)
}

// Work sends one delivery. A failure is recorded and returned so River retries it, until the last
// attempt marks the delivery failed. The attempt budget comes from River, not from the delivery's
// own counter, because a manual retry starts a fresh job on a delivery that already has attempts.
func (w *sendWorker) Work(ctx context.Context, job *river.Job[sendArgs]) error {
	s := w.service
	var kind string
	var sealed, message []byte
	err := s.pool.QueryRow(ctx,
		`SELECT c.kind, c.credentials, d.message
		   FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id WHERE d.id = $1`, job.Args.DeliveryID,
	).Scan(&kind, &sealed, &message)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the channel was deleted, and its deliveries with it
	}
	if err != nil {
		return fmt.Errorf("load delivery: %w", err)
	}
	sendErr := s.dispatch(ctx, kind, sealed, message)
	if err := s.record(ctx, job.Args.DeliveryID, sendErr, job.Attempt >= job.MaxAttempts); err != nil {
		return err
	}
	return sendErr
}

// dispatch opens the stored credentials and sends the stored message.
func (s *Service) dispatch(ctx context.Context, kind string, sealed, message []byte) error {
	plain, err := s.box.Open(secretPurpose, sealed)
	if err != nil {
		return errors.New("渠道凭据无法解密，请重新填写地址")
	}
	var c credentials
	var msg Message
	if err := json.Unmarshal(plain, &c); err != nil {
		return errors.New("渠道凭据已损坏，请重新填写地址")
	}
	if err := json.Unmarshal(message, &msg); err != nil {
		return errors.New("消息内容已损坏")
	}
	return send(ctx, s.client, kind, c, msg)
}

// record stores the outcome of one attempt.
func (s *Service) record(ctx context.Context, deliveryID int64, sendErr error, last bool) error {
	status, reason := "sent", ""
	switch {
	case sendErr != nil && last:
		status, reason = "failed", sendErr.Error()
	case sendErr != nil:
		status, reason = "retrying", sendErr.Error()
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE notify_deliveries
		    SET attempts = attempts + 1, status = $2::text, error = $3,
		        sent_at = CASE WHEN $2::text = 'sent' THEN now() ELSE sent_at END
		  WHERE id = $1`, deliveryID, status, reason)
	if err != nil {
		return fmt.Errorf("record delivery outcome: %w", err)
	}
	return nil
}

// sendTest sends a test message to one channel right away and returns the delivery that records it.
func (s *Service) sendTest(ctx context.Context, channelID int64) (int64, error) {
	msg := testMessage()
	snapshot, err := json.Marshal(msg)
	if err != nil {
		return 0, err
	}
	var kind string
	var sealed []byte
	var deliveryID int64
	err = s.pool.QueryRow(ctx,
		`WITH created AS (
		     INSERT INTO notify_deliveries (channel_id, event, title, message)
		     SELECT id, 'test', $2, $3 FROM notify_channels WHERE id = $1
		     RETURNING id)
		 SELECT c.kind, c.credentials, created.id FROM created, notify_channels c WHERE c.id = $1`,
		channelID, msg.Title, snapshot).Scan(&kind, &sealed, &deliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("record test delivery: %w", err)
	}
	return deliveryID, s.record(ctx, deliveryID, s.dispatch(ctx, kind, sealed, snapshot), true)
}

// retry puts a failed delivery back in the queue.
func (s *Service) retry(ctx context.Context, deliveryID int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = 'pending' WHERE id = $1 AND status = 'failed'`, deliveryID)
	if err != nil {
		return fmt.Errorf("reset delivery: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notify_deliveries WHERE id = $1)`, deliveryID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errNotFound
		}
		return errNotFailed
	}
	if err := s.queue.InsertTx(ctx, tx, sendArgs{DeliveryID: deliveryID}, &river.InsertOpts{MaxAttempts: maxAttempts}); err != nil {
		return fmt.Errorf("queue delivery %d: %w", deliveryID, err)
	}
	return tx.Commit(ctx)
}
